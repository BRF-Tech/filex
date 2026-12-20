package tenantdomain

import (
	"fmt"
	"strings"

	"golang.org/x/net/idna"
)

// The email domains a tenant accepts (GitHub #193, docs/TENANT-ADMIN.md
// "Allowed email domains"; model.Provider.AllowedEmailDomains): how an entry
// is spelled, and whether an address is at one of them. Who the list binds is
// the API's (handlers/account_rules.go emailProblem).

// MaxEmailDomains is how many one tenant may list.
const MaxEmailDomains = 100

// EmailDomainError is an entry that is not an email domain; Value is what was
// written. It is ErrInvalid to errors.Is.
type EmailDomainError struct{ Value string }

func (e *EmailDomainError) Error() string { return fmt.Sprintf("%q is not an email domain", e.Value) }

// Unwrap makes it ErrInvalid.
func (e *EmailDomainError) Unwrap() error { return ErrInvalid }

// ErrTooManyEmailDomains: more than MaxEmailDomains entries.
var ErrTooManyEmailDomains = fmt.Errorf("more than %d email domains", MaxEmailDomains)

// NormalizeEmailDomain spells one entry the way it is stored and compared
// (Normalize): lower case, an internationalised name in its xn-- form. The @
// people write before a domain and the dot a DNS name may end with are
// dropped. A wildcard or a leading dot is refused rather than read as "the
// subdomains too": an entry is one domain, and a subdomain is another.
//
// ⚠ Lower-cased before IDNA does it, the way every email address is before it
// is stored: the capital I with a dot of a Turkish keyboard is an `i` to one
// and an `i` with a combining dot (another name) to the other.
func NormalizeEmailDomain(raw string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimSuffix(strings.TrimPrefix(d, "@"), ".")
	if strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") {
		return "", &EmailDomainError{Value: strings.TrimSpace(raw)}
	}
	out, err := Normalize(d)
	if err != nil {
		return "", &EmailDomainError{Value: strings.TrimSpace(raw)}
	}
	return out, nil
}

// EmailDomains normalises a list: every entry is a domain (the first that is
// not is an *EmailDomainError), a repeat is kept once, the order stays.
func EmailDomains(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, r := range raw {
		d, err := NormalizeEmailDomain(r)
		if err != nil {
			return nil, err
		}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	if len(out) > MaxEmailDomains {
		return nil, ErrTooManyEmailDomains
	}
	return out, nil
}

// EmailAllowed reports whether an address is at one of the domains (each as
// EmailDomains gives it). No domains accept every address. The match is
// exact: mail.acme.com is not acme.com.
func EmailAllowed(domains []string, email string) bool {
	if len(domains) == 0 {
		return true
	}
	d, err := NormalizeEmailDomain(email[strings.LastIndexByte(email, '@')+1:])
	if err != nil {
		return false
	}
	for _, a := range domains {
		if a == d {
			return true
		}
	}
	return false
}

// ReadableDomains are the domains the way people read them: an
// internationalised name in its own letters, when that is the same domain
// back. Never nil.
func ReadableDomains(domains []string) []string {
	out := make([]string, 0, len(domains))
	for _, d := range domains {
		if u, err := idna.Lookup.ToUnicode(d); err == nil {
			if back, berr := NormalizeEmailDomain(u); berr == nil && back == d {
				d = u
			}
		}
		out = append(out, d)
	}
	return out
}
