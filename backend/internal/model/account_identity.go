package model

import "time"

// UserIdentity is the permanent identity a sign-in provider knows an
// account's person by (migration 00164, internal/auth account_identity.go):
// the first sign-in binds it, and every later one finds the account by it,
// whatever address the account has by then.
type UserIdentity struct {
	UserID int64
	// Provider names the sign-in provider ("windows", "pam", "proxy-header",
	// "ldap:<directory>").
	Provider string
	// TenantID is the tenant the sign-in was for, 0 for the platform's own.
	TenantID int64
	// Subject is the identity in the provider's own terms, compared exactly.
	Subject string
	// LoginAddress is the address the provider derives for the person.
	LoginAddress string
}

// Providers whose identities are kept per tenant: one operating-system account
// may have an account in each tenant it signs in to.
const (
	IdentityWindows = "windows"
	IdentityPAM     = "pam"
)

// PerTenant reports whether the identity belongs to the tenant it was signed
// in to (TenantID), and so follows the account when it moves.
func (i *UserIdentity) PerTenant() bool {
	return i.Provider == IdentityWindows || i.Provider == IdentityPAM
}

// EmailChange is the address a person asked for on their own page (migration
// 00164): the account keeps its address until the new one is confirmed.
type EmailChange struct {
	UserID int64 `json:"-"`
	// Email is the address asked for. The account's own address when the
	// person is confirming the one they have (User.EmailUnconfirmed).
	Email string `json:"email"`
	// Nonce names the request in its mailed link.
	Nonce string `json:"-"`
	// Mailed: a link went to the address. False: no mail could be sent, and
	// an administrator decides.
	Mailed    bool      `json:"mailed"`
	CreatedAt time.Time `json:"created_at"`
	// ExpiresAt is when the link stops working; nil for a request that waits
	// for an administrator.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// Expired reports whether the request's link no longer works.
func (c *EmailChange) Expired(now time.Time) bool {
	return c.ExpiresAt != nil && now.After(*c.ExpiresAt)
}
