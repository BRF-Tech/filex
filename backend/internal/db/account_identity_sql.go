package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/brf-tech/filex/backend/internal/identity"
	"github.com/brf-tech/filex/backend/internal/model"
)

// The permanent identities people sign in with (user_identities) and the
// addresses accounts are changing to (email_changes), migration 00164, written
// once for every engine (OIDCIdentitySQL).

// ── identities ──────────────────────────────────────────────────────────────

const identityColumns = `user_id, provider, tenant_id, subject, login_address`

func scanIdentity(r interface{ Scan(...any) error }) (*model.UserIdentity, error) {
	var i model.UserIdentity
	if err := r.Scan(&i.UserID, &i.Provider, &i.TenantID, &i.Subject, &i.LoginAddress); err != nil {
		return nil, err
	}
	return &i, nil
}

// GetUserIdentity implements Store. An identity is compared exactly, whatever
// the engine's collation does with accents, case or trailing spaces.
func (o *OIDCIdentitySQL) GetUserIdentity(ctx context.Context, provider string, tenantID int64, subject string) (*model.UserIdentity, error) {
	i, err := scanIdentity(Conn(ctx, o.Pool).QueryRowContext(ctx, o.q(
		`SELECT `+identityColumns+` FROM user_identities WHERE provider=? AND tenant_id=? AND subject=?`), provider, tenantID, subject))
	if errors.Is(err, sql.ErrNoRows) || (i != nil && i.Subject != subject) {
		return nil, nil
	}
	return i, err
}

// ListUserIdentities implements Store.
func (o *OIDCIdentitySQL) ListUserIdentities(ctx context.Context, userID int64) ([]*model.UserIdentity, error) {
	return o.identities(ctx, `WHERE user_id=? ORDER BY provider`, userID)
}

func (o *OIDCIdentitySQL) identities(ctx context.Context, where string, arg any) ([]*model.UserIdentity, error) {
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx, o.q(`SELECT `+identityColumns+` FROM user_identities `+where), arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.UserIdentity
	for rows.Next() {
		i, err := scanIdentity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// BindUserIdentity implements Store. Only an INSERT: the unique indexes hold
// both rules (one account for an identity, one identity of a provider for an
// account), so of two requests at once exactly one binds, and the other reads
// what it wrote.
func (o *OIDCIdentitySQL) BindUserIdentity(ctx context.Context, i model.UserIdentity) (bool, error) {
	if i.UserID == 0 || i.Provider == "" || i.Subject == "" {
		return false, errors.New("db: an identity needs an account, a provider and a subject")
	}
	_, err := Conn(ctx, o.Pool).ExecContext(ctx, o.q(
		`INSERT INTO user_identities (`+identityColumns+`) VALUES (?, ?, ?, ?, ?)`),
		i.UserID, i.Provider, i.TenantID, i.Subject, i.LoginAddress)
	if err == nil {
		return true, nil
	}
	rows, lerr := o.ListUserIdentities(ctx, i.UserID)
	if lerr != nil {
		return false, errors.Join(err, lerr)
	}
	for _, r := range rows {
		if r.Provider == i.Provider {
			return r.Subject == i.Subject, nil
		}
	}
	holder, gerr := o.GetUserIdentity(ctx, i.Provider, i.TenantID, i.Subject)
	if gerr != nil || holder == nil {
		return false, errors.Join(err, gerr)
	}
	return false, nil
}

// RebindUserIdentity implements Store.
func (o *OIDCIdentitySQL) RebindUserIdentity(ctx context.Context, i model.UserIdentity, from string) (bool, error) {
	if i.UserID == 0 || i.Provider == "" || i.Subject == "" || from == "" {
		return false, errors.New("db: an identity needs an account, a provider and a subject")
	}
	if _, err := Conn(ctx, o.Pool).ExecContext(ctx, o.q(
		`UPDATE user_identities SET subject=?, login_address=? WHERE user_id=? AND provider=? AND tenant_id=? AND subject=?`),
		i.Subject, i.LoginAddress, i.UserID, i.Provider, i.TenantID, from); err != nil {
		return false, err
	}
	// Read back rather than counted: MySQL counts only the rows an UPDATE
	// changed.
	cur, err := o.GetUserIdentity(ctx, i.Provider, i.TenantID, i.Subject)
	return cur != nil && cur.UserID == i.UserID, err
}

// ClearUserIdentities implements Store.
func (o *OIDCIdentitySQL) ClearUserIdentities(ctx context.Context, userID int64) (bool, error) {
	res, err := Conn(ctx, o.Pool).ExecContext(ctx, o.q(`DELETE FROM user_identities WHERE user_id=?`), userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MoveUserIdentities implements Store.
func (o *OIDCIdentitySQL) MoveUserIdentities(ctx context.Context, userID, tenantID int64) error {
	rows, err := o.ListUserIdentities(ctx, userID)
	if err != nil {
		return err
	}
	for _, i := range rows {
		if !i.PerTenant() || i.TenantID == tenantID {
			continue
		}
		there, err := o.GetUserIdentity(ctx, i.Provider, tenantID, i.Subject)
		if err != nil {
			return err
		}
		q, args := `UPDATE user_identities SET tenant_id=? WHERE user_id=? AND provider=?`, []any{tenantID, userID, i.Provider}
		if there != nil {
			q, args = `DELETE FROM user_identities WHERE user_id=? AND provider=?`, args[1:]
		}
		if _, err := Conn(ctx, o.Pool).ExecContext(ctx, o.q(q), args...); err != nil {
			return err
		}
	}
	return nil
}

// ── an address an account is changing to ────────────────────────────────────

const emailChangeColumns = `user_id, email, nonce, mailed, created_at, expires_at`

func scanEmailChange(r interface{ Scan(...any) error }) (*model.EmailChange, error) {
	var c model.EmailChange
	var created, expires int64
	if err := r.Scan(&c.UserID, &c.Email, &c.Nonce, &c.Mailed, &created, &expires); err != nil {
		return nil, err
	}
	c.CreatedAt = time.Unix(created, 0).UTC()
	if expires > 0 {
		t := time.Unix(expires, 0).UTC()
		c.ExpiresAt = &t
	}
	return &c, nil
}

// GetEmailChange implements Store.
func (o *OIDCIdentitySQL) GetEmailChange(ctx context.Context, userID int64) (*model.EmailChange, error) {
	c, err := scanEmailChange(Conn(ctx, o.Pool).QueryRowContext(ctx, o.q(
		`SELECT `+emailChangeColumns+` FROM email_changes WHERE user_id=?`), userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

// ListEmailChanges implements Store.
func (o *OIDCIdentitySQL) ListEmailChanges(ctx context.Context) ([]*model.EmailChange, error) {
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx, `SELECT `+emailChangeColumns+` FROM email_changes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.EmailChange
	for rows.Next() {
		c, err := scanEmailChange(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// PutEmailChange implements Store: it replaces the account's earlier request.
func (o *OIDCIdentitySQL) PutEmailChange(ctx context.Context, c model.EmailChange) error {
	if c.UserID == 0 || c.Email == "" || c.Nonce == "" {
		return errors.New("db: an address change needs an account, an address and a nonce")
	}
	if err := o.DropEmailChange(ctx, c.UserID); err != nil {
		return err
	}
	var expires int64
	if c.ExpiresAt != nil {
		expires = c.ExpiresAt.Unix()
	}
	_, err := Conn(ctx, o.Pool).ExecContext(ctx, o.q(
		`INSERT INTO email_changes (`+emailChangeColumns+`) VALUES (?, ?, ?, ?, ?, ?)`),
		c.UserID, c.Email, c.Nonce, c.Mailed, c.CreatedAt.Unix(), expires)
	return err
}

// DropEmailChange implements Store.
func (o *OIDCIdentitySQL) DropEmailChange(ctx context.Context, userID int64) error {
	_, err := Conn(ctx, o.Pool).ExecContext(ctx, o.q(`DELETE FROM email_changes WHERE user_id=?`), userID)
	return err
}

// ApplyEmailChange implements Store. The request is part of the statement
// that writes the address, so a link that was cancelled or replaced a moment
// ago writes nothing; the unique index on the address decides between two
// accounts that asked for one address.
func (o *OIDCIdentitySQL) ApplyEmailChange(ctx context.Context, c model.EmailChange) (bool, error) {
	if c.Email == "" || c.Nonce == "" {
		return false, nil
	}
	if _, err := Conn(ctx, o.Pool).ExecContext(ctx, o.q(
		`UPDATE users SET email=?, email_unconfirmed=FALSE, updated_at=CURRENT_TIMESTAMP
		  WHERE id=? AND EXISTS (SELECT 1 FROM email_changes c WHERE c.user_id=? AND c.nonce=? AND c.email=?)`),
		c.Email, c.UserID, c.UserID, c.Nonce, c.Email); err != nil {
		return false, err
	}
	// Read back rather than counted: MySQL counts only the rows an UPDATE
	// changed, and confirming the address an account has may change none.
	cur, err := o.GetEmailChange(ctx, c.UserID)
	if err != nil {
		return false, err
	}
	if cur == nil || cur.Nonce != c.Nonce {
		return false, nil
	}
	return true, o.DropEmailChange(ctx, c.UserID)
}

// AddressHolder implements Store. The addresses are compared as people read
// them (identity.NormalizeAddress), which no engine's index does: the exact
// one is asked first, and only when nobody has it are all of them looked at.
// It is asked when an address is given out, not at a sign-in.
func (o *OIDCIdentitySQL) AddressHolder(ctx context.Context, email string) (int64, error) {
	want := identity.NormalizeAddress(email)
	if want == "" {
		return 0, nil
	}
	var id int64
	err := Conn(ctx, o.Pool).QueryRowContext(ctx, o.q(`SELECT id FROM users WHERE email=?`), want).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx, `SELECT id, email FROM users`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var have string
		if err := rows.Scan(&id, &have); err != nil {
			return 0, fmt.Errorf("db: read an address: %w", err)
		}
		if identity.NormalizeAddress(have) == want {
			return id, nil
		}
	}
	return 0, rows.Err()
}
