// Package handlers — account_rules.go
//
// What an account's e-mail, username and password may be, and how a refusal
// is said. Used by the self-service profile and password change (auth_self.go)
// and by an administrator adding or editing a user (users.go), so the forms
// refuse the same things in the same words.
//
// ⚠⚠ Why this file exists (release-candidate sweep, 2026-09-21):
//
//   - the profile form saved "bu-bir-eposta-degil" as an e-mail address and
//     answered "Profil kaydedildi"; logging in with an e-mail then failed with
//     401, because the account no longer had one;
//   - changing to another account's address answered 200 with the success
//     message and changed nothing: UpdateUserEmail's unique-constraint error
//     was thrown away (`_ = h.Store.UpdateUserEmail(...)`);
//   - a username with "ş" in it came back as raw English —
//     `invalid username: 'ş' is not allowed (use a-z, 0-9, dot, dash,
//     underscore)` — in the Turkish panel.
//
// A refusal is `{"error": <code>, "message": <sentence in the reader's
// language>, "field": "email"|"username"}`: the code for code, the sentence
// for the person (extractError prefers `message`), the field so a form can
// put the sentence under the box it is about.
package handlers

import (
	"context"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"

	"github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/identity"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/tenantdomain"
)

// accountProblem is one refused account field: its sentence is a
// `server.account.*` key of the server catalogue (srvtext), said in the
// reader's language when it is written — never an inline en/tr pair, which
// sent a third language (a language pack's) the English half.
type accountProblem struct {
	status int
	code   string
	field  string
	key    string
	vars   srvtext.Vars
	// count, when set, picks the plural form of key (srvtext.Plural).
	count *int
}

func (p *accountProblem) message(lang string) string {
	if p.count != nil {
		return srvtext.Plural(lang, p.key, *p.count, p.vars)
	}
	return srvtext.Text(lang, p.key, p.vars)
}

func (p *accountProblem) write(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, p.status, map[string]string{"error": p.code, "message": p.message(langOf(r)), "field": p.field})
}

// validEmailAddress is a bare address a mailbox can have: net/mail parses it
// and the parse IS the whole input (no "Name <addr>", no spaces). A dotless
// domain is allowed — `admin@local` is the address filex creates its first
// administrator with.
func validEmailAddress(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n<>") {
		return false
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s {
		return false
	}
	at := strings.LastIndexByte(s, '@')
	return at > 0 && at < len(s)-1
}

// emailProblem checks an e-mail address about to be written to account
// `self` (0 = a new account). The address is expected normalised (trimmed,
// lower-case).
//
// ⚠⚠ Every door that opens an account for somebody, or changes an account's
// address, asks HERE: the admin API (a key and the MCP tool call the same
// handler), an invitation, a folder invitation that makes an account, the
// profile, and the check a form makes while it is typed. It is the one place
// the tenant's allowed email domains are enforced (GitHub #193), so a door
// added later is bound by them on the day it is written - and one that skips
// it is not. Accounts a directory opens (SSO, LDAP, PAM, a proxy's header) and
// the operator's command line do not ask: there, the directory or the operator
// decides.
func emailProblem(ctx context.Context, store db.Store, email string, self int64) *accountProblem {
	if p := emailFormatProblem(email); p != nil {
		return p
	}
	// ⚠ In any spelling: another case, spaces around it, another Unicode form
	// of the same letters (identity.NormalizeAddress). The unique index knows
	// only one of them.
	holder, err := store.AddressHolder(ctx, email)
	if err != nil {
		// ⚠ Closed: an address that could not be looked up is not a free one.
		slog.Warn("accounts: could not look up whether an address is taken", slog.String("err", err.Error()))
		return &accountProblem{status: http.StatusServiceUnavailable, code: "email_unread", field: "email",
			key: "server.account.email_unread"}
	}
	found := holder != 0
	if found && holder == self {
		return nil // the address the account holds: no change, whatever the list says now
	}
	// Before "taken": an address at a domain the tenant does not accept is
	// refused for that, and says nothing about another tenant's accounts.
	if p := emailDomainProblem(ctx, store, email); p != nil {
		return p
	}
	if found {
		return emailTaken(email)
	}
	return nil
}

// emailDomainProblem refuses an address outside the email domains the
// caller's tenant accepts (model.Provider.AllowedEmailDomains,
// docs/TENANT-ADMIN.md "Allowed email domains").
//
// It binds whoever is confined to a tenant - its administrators, full or
// delegated, and everybody changing their own address, or an administrator
// would open an account at an accepted domain and have it changed to another.
// The platform operator is not bound (emailDomainWarning tells them), and a
// single-tenant install has no such list.
func emailDomainProblem(ctx context.Context, store db.Store, email string) *accountProblem {
	scope, confined := confinedScope(ctx)
	if !confined {
		return nil
	}
	p, err := store.GetProvider(ctx, scope.ProviderID)
	if err != nil || p == nil {
		// ⚠ Closed: a rule that could not be read is not a rule that passes.
		return &accountProblem{status: http.StatusServiceUnavailable, code: "email_domains_unread", field: "email",
			key: "server.account.email_domains_unread"}
	}
	if tenantdomain.EmailAllowed(p.AllowedEmailDomains, email) {
		return nil
	}
	return &accountProblem{status: http.StatusBadRequest, code: "email_domain_not_allowed", field: "email",
		key: "server.account.email_domain_not_allowed", vars: emailDomainVars(p, email)}
}

// emailDomainWarning is what the platform operator is told about an address at
// a domain the tenant they picked does not accept: never a refusal (nil when
// there is nothing to say).
func emailDomainWarning(ctx context.Context, store db.Store, tenantID int64, email string) *accountProblem {
	if emailFormatProblem(email) != nil {
		return nil
	}
	p, err := store.GetProvider(ctx, tenantID)
	if err != nil || p == nil || p.IsSupertenant || tenantdomain.EmailAllowed(p.AllowedEmailDomains, email) {
		return nil
	}
	vars := emailDomainVars(p, email)
	vars["tenant"] = p.Name
	if strings.TrimSpace(p.Name) == "" {
		vars["tenant"] = p.Slug
	}
	return &accountProblem{status: http.StatusOK, code: "email_domain_outside", field: "email",
		key: "server.account.email_domain_outside", vars: vars}
}

// emailDomainsSaid is how many accepted domains a sentence names.
const emailDomainsSaid = 10

func emailDomainVars(p *model.Provider, email string) srvtext.Vars {
	accepted := tenantdomain.ReadableDomains(p.AllowedEmailDomains)
	list := strings.Join(accepted, ", ")
	if len(accepted) > emailDomainsSaid {
		list = strings.Join(accepted[:emailDomainsSaid], ", ") + ", …"
	}
	return srvtext.Vars{"domain": email[strings.LastIndexByte(email, '@')+1:], "domains": list}
}

// emailFormatProblem is emailProblem without asking whether the address is
// taken: what anybody may be told about it (account_check.go).
func emailFormatProblem(email string) *accountProblem {
	if email == "" {
		return &accountProblem{status: http.StatusBadRequest, code: "email_required", field: "email",
			key: "server.account.email_required"}
	}
	if !validEmailAddress(email) {
		return &accountProblem{status: http.StatusBadRequest, code: "email_invalid", field: "email",
			key: "server.account.email_invalid", vars: srvtext.Vars{"email": email}}
	}
	return nil
}

func emailTaken(email string) *accountProblem {
	return &accountProblem{status: http.StatusConflict, code: "email_taken", field: "email",
		key: "server.account.email_taken", vars: srvtext.Vars{"email": email}}
}

// usernameProblem checks a (normalised) username about to be written to
// account `self`.
func usernameProblem(ctx context.Context, store db.Store, name string, self int64) *accountProblem {
	if p := identity.Check(name); p != nil {
		return usernameRefusal(p, name)
	}
	if other, err := store.GetUserByUsername(ctx, name); err == nil && other != nil && other.ID != self {
		return usernameTaken(name)
	}
	return nil
}

func usernameTaken(name string) *accountProblem {
	return &accountProblem{status: http.StatusConflict, code: "username_taken", field: "username",
		key: "server.account.username_taken", vars: srvtext.Vars{"name": name}}
}

// usernameRefusal says identity.Check's answer in the reader's language - on
// a save, and while the person types (POST /api/auth/account/check,
// account_check.go): the browser keeps no copy of the rule or its words.
func usernameRefusal(p *identity.Problem, name string) *accountProblem {
	bad := func(key string, vars srvtext.Vars) *accountProblem {
		return &accountProblem{status: http.StatusBadRequest, code: "username_invalid", field: "username",
			key: "server.account." + key, vars: vars}
	}
	counted := func(key string, n int) *accountProblem {
		out := bad(key, nil)
		out.count = &n
		return out
	}
	switch p.Kind {
	case identity.ProblemEmpty:
		return bad("username_empty", nil)
	case identity.ProblemAt:
		return bad("username_at", nil)
	case identity.ProblemShort:
		return counted("username_short", p.Limit)
	case identity.ProblemLong:
		return counted("username_long", p.Limit)
	case identity.ProblemUpper:
		return bad("username_upper", nil)
	case identity.ProblemDigit:
		return bad("username_digit", nil)
	case identity.ProblemChar:
		if p.Char == ' ' {
			return bad("username_space", nil)
		}
		return bad("username_char", srvtext.Vars{"char": string(p.Char)})
	}
	return bad("username_reserved", srvtext.Vars{"name": name})
}

// passwordProblem checks a password chosen for an account against the one
// rule (local.CheckPassword): the person's own change, an administrator adding
// an account and an administrator setting one all ask it here, and all refuse
// in the same words, which name the number.
func passwordProblem(pw string) *accountProblem {
	if local.CheckPassword(pw) == nil {
		return nil
	}
	n := local.MinPasswordLen
	return &accountProblem{status: http.StatusBadRequest, code: "password_too_short", field: "password",
		key: "server.account.password_short", count: &n}
}

// isUniqueViolation recognises the unique-constraint error of every driver
// the store has (SQLite, PostgreSQL, MySQL) — the race the pre-checks above
// cannot close, reported as the same "taken" instead of a 500.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "unique") || strings.Contains(s, "duplicate")
}
