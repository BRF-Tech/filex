package handlers

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/identity"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// POST /api/auth/account/check - "would this e-mail address / username be
// accepted?", asked WHILE a person types (the profile form, an administrator
// adding a user), answered by the same rules and in the same words the save
// refuses with (account_rules.go).
//
// ⚠⚠ Why (0.54 audit B15 + A12): the browser kept its own copy of these rules
// (core lib/accountRules.ts) and its own copy of their sentences, in two
// catalogues (the explorer's and the admin panel's) beside the server's
// `server.account.*`: three copies of every sentence, and the e-mail rule had
// already drifted - the browser let `a,b@x` and `ada.@x` through, the save
// refused them. Now there is one rule and one sentence, the server's.
//
// Request: {"email"?: "...", "username"?: "...", "for"?: "self"|"new",
// "tenant"?: id}. Only
// the fields sent are checked. `for` is whose account the values are meant
// for: the caller's own (the default) - where keeping the address or the
// name the account already holds is no change and never a refusal - or an
// account an administrator is about to create. `tenant` is the tenant an
// account is or would be in, read from the platform operator alone (below).
//
// Answer: 200 {"email"?: {error, message}, "username"?: {error, message}} - a
// field is present only when it would be refused; the code is the save's
// (email_invalid, username_invalid, email_taken…) and the message the
// reader's language. It never writes anything.
//
// And "warnings": {"email"?: {error, message}} when there is something to say
// about a value the save accepts: the platform operator is not bound by a
// tenant's allowed email domains, and is told when the address is at none of
// the ones `tenant` accepts (email_domain_outside) - while adding an account
// there, and before moving one there. Everybody else is in one tenant, whose
// list refuses (emailProblem): a `tenant` they send is not looked at, so
// nobody learns another tenant's list.
//
// Who learns what: the format of a value is no secret, so any signed-in
// account asks. Whether an address or a name is TAKEN is told only to whoever
// the save would tell it to: the caller about their own account when they may
// edit it (perm.AccountEdit, as PATCH /api/auth/profile), and a full
// administrator about a new one.
func (h *AuthSelf) CheckAccount(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var req struct {
		Email    *string `json:"email"`
		Username *string `json:"username"`
		For      string  `json:"for"`
		Tenant   int64   `json:"tenant"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "bad json"})
		return
	}
	forNew := req.For == "new"
	var self int64
	var taken bool
	if forNew {
		taken = auth.CallerMayAdminister(r.Context())
	} else {
		self = u.ID
		taken = h.ACL == nil || callerCan(r.Context(), h.ACL, perm.AccountEdit)
	}
	lang := langOf(r)
	out := map[string]any{}
	if req.Email != nil {
		email := strings.ToLower(strings.TrimSpace(*req.Email))
		if req.Tenant != 0 && operatesTenants(r) {
			if warn := emailDomainWarning(r.Context(), h.Store, req.Tenant, email); warn != nil {
				out["warnings"] = map[string]any{"email": warn.said(lang)}
			}
		}
		// The profile's own rule: an account with no address may keep none,
		// and its own address is no change.
		keep := !forNew && (email == u.Email || (email == "" && u.Email == ""))
		if !keep {
			var p *accountProblem
			if taken {
				p = emailProblem(r.Context(), h.Store, email, self)
			} else {
				p = emailFormatProblem(email)
			}
			if p != nil {
				out["email"] = p.said(lang)
			}
		}
	}
	if req.Username != nil {
		name := identity.Normalize(*req.Username)
		// Keeping the name the account holds is not claiming it (the first
		// administrator holds the reserved "admin", auth_self.go).
		if forNew || name != u.Username {
			var p *accountProblem
			if taken {
				p = usernameProblem(r.Context(), h.Store, name, self)
			} else if ip := identity.Check(name); ip != nil {
				p = usernameRefusal(ip, name)
			}
			if p != nil {
				out["username"] = p.said(lang)
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// operatesTenants reports whether the caller is the platform operator of a
// multi-tenant install: a full administrator in the platform's own tenant.
func operatesTenants(r *http.Request) bool {
	s, ok := tenant.FromContext(r.Context())
	return ok && s != nil && s.IsSupertenant && auth.CallerMayAdminister(r.Context())
}

// said is a problem as the check answers it: its code and its sentence.
func (p *accountProblem) said(lang string) map[string]string {
	return map[string]string{"error": p.code, "message": p.message(lang)}
}
