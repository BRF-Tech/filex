package protocolauth_test

// A sign-in the database does not answer is not a wrong password: the
// protocols say so (ErrUnavailable), and it is not counted as an attempt.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/loginguard"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func unanswering(t *testing.T) (*protocolauth.Resolver, *dbtest.BrokenStore) {
	t.Helper()
	bs := &dbtest.BrokenStore{Store: newStore(t)}
	r := mkResolver(bs, false)
	r.Guard = loginguard.New(bs.Store)
	return r, bs
}

func TestASignInTheDatabaseLeftUnansweredIsNoWrongPassword(t *testing.T) {
	r, bs := unanswering(t)
	u := mkUser(t, bs.Store, "ada@example.com", model.RoleUser)
	mkToken(t, bs.Store, u.ID, "t", "plain-token", "read")
	ctx := from("203.0.113.1", "dav")

	for name, c := range map[string]struct {
		broken       []string
		login, asked string
	}{
		"the account, by e-mail": {[]string{"GetUserByEmail"}, "ada@example.com", testPassword},
		"the account, by name":   {[]string{"GetUserByUsername"}, u.Username, testPassword},
		"a wrong password":       {[]string{"GetAPITokenByHash"}, "ada@example.com", "wrong"},
		"the token":              {[]string{"GetAPITokenByHash"}, "ada@example.com", "plain-token"},
		"the token's account":    {[]string{"GetUser"}, "ada@example.com", "plain-token"},
		"somebody unknown":       {[]string{"GetUserByEmail"}, "nobody@example.com", "x"},
	} {
		t.Run(name, func(t *testing.T) {
			bs.BreakAll(c.broken...)
			for range 7 { // one more than the limit, had they been counted
				p, err := r.Any(ctx, c.login, c.asked)
				assert.Nil(t, p)
				assert.ErrorIs(t, err, protocolauth.ErrUnavailable)
				assert.NotErrorIs(t, err, protocolauth.ErrUnauthorized)
			}
			bs.Break(nil)
			_, err := r.Any(ctx, "ada@example.com", testPassword)
			require.NoError(t, err, "the failures locked the account")
			r.Forget()
		})
	}
	_, err := r.Any(ctx, "ada@example.com", "wrong")
	assert.ErrorIs(t, err, protocolauth.ErrUnauthorized)
}

// The caller that goes away is not the database failing: its attempts count.
func TestACallerThatLeavesStillSpentItsAttempt(t *testing.T) {
	r, bs := unanswering(t)
	mkUser(t, bs.Store, "ada@example.com", model.RoleUser)
	ctx, leave := context.WithCancel(from("203.0.113.1", "dav"))
	bs.Break(func(m string, _ int) bool {
		if m == "GetAPITokenByHash" {
			leave()
			return true
		}
		return false
	})
	_, err := r.Any(ctx, "ada@example.com", "wrong")
	assert.ErrorIs(t, err, protocolauth.ErrUnauthorized)
	assert.NotErrorIs(t, err, protocolauth.ErrUnavailable)
}

// choosyStore refuses a name with a NUL or with bytes that are not UTF-8 as an
// error, as PostgreSQL does, and answers every other question.
type choosyStore struct {
	db.Store
	refused int
}

func (s *choosyStore) takes(name string) error {
	if strings.ContainsRune(name, 0) || !utf8.ValidString(name) {
		s.refused++
		return errors.New("invalid byte sequence for encoding")
	}
	return nil
}

func (s *choosyStore) GetUserByEmail(ctx context.Context, email string) (*model.User, error) {
	if err := s.takes(email); err != nil {
		return nil, err
	}
	return s.Store.GetUserByEmail(ctx, email)
}

func (s *choosyStore) GetS3AccessKey(ctx context.Context, id string) (*model.S3AccessKey, error) {
	if err := s.takes(id); err != nil {
		return nil, err
	}
	return s.Store.GetS3AccessKey(ctx, id)
}

// A name the database cannot hold is an account that does not exist.
func TestANameNoDatabaseHoldsIsNoFailure(t *testing.T) {
	s := &choosyStore{Store: newStore(t)}
	r := mkResolver(s, false)
	// Bytes that are not UTF-8 are replaced before the account is looked up
	// (identity.Normalize), so that lookup is refused for the NUL only.
	for _, name := range []string{"a\x00b@example.com", "\xff\xfe@example.com"} {
		_, err := r.Any(from("203.0.113.1", "dav"), name, "x")
		assert.ErrorIs(t, err, protocolauth.ErrUnauthorized, "%q", name)
	}
	asked := s.refused
	assert.NotZero(t, asked)
	// The id of an S3 key is looked up as it came.
	for _, id := range []string{"FX\x00KEY", "\xff\xfe"} {
		_, _, err := r.AccessKey(from("203.0.113.1", "s3"), id)
		assert.ErrorIs(t, err, protocolauth.ErrUnauthorized, "%q", id)
	}
	assert.Equal(t, asked+2, s.refused)
}

func TestKeysAndExportsTheDatabaseLeftUnanswered(t *testing.T) {
	r, bs := unanswering(t)
	ctx := context.Background()
	bs.BreakAll("GetSSHPublicKey", "GetS3AccessKey", "GetNFSExport")
	_, err := r.PublicKey(ctx, "ada", "fp")
	assert.ErrorIs(t, err, protocolauth.ErrUnavailable)
	_, secret, err := r.AccessKey(ctx, "FXKEY")
	assert.ErrorIs(t, err, protocolauth.ErrUnavailable)
	assert.Empty(t, secret)
	_, export, err := r.Export(ctx, "/x/abc", nil)
	assert.ErrorIs(t, err, protocolauth.ErrUnavailable)
	assert.Nil(t, export)
	bs.Break(nil)
	_, err = r.PublicKey(ctx, "ada", "fp")
	assert.ErrorIs(t, err, protocolauth.ErrUnauthorized)
	_, _, err = r.AccessKey(ctx, "FXKEY")
	assert.ErrorIs(t, err, protocolauth.ErrUnauthorized)
	_, _, err = r.Export(ctx, "/x/abc", nil)
	assert.ErrorIs(t, err, protocolauth.ErrUnauthorized)
}

// A tenant's account is not let in with nothing to see, nor past its
// tenant's suspension, because the tenant could not be read.
func TestATenantTheDatabaseLeftUnansweredLetsNobodyIn(t *testing.T) {
	bs := &dbtest.BrokenStore{Store: newStore(t)}
	ctx := context.Background()
	u := mkUser(t, bs.Store, "ada@example.com", model.RoleUser)
	super, err := bs.Store.GetSupertenant(ctx)
	require.NoError(t, err)
	require.NoError(t, bs.Store.SetUserProvider(ctx, u.ID, super.ID, ""))
	r := mkResolver(bs, true)
	_, err = r.Any(ctx, "ada@example.com", testPassword)
	require.NoError(t, err)
	r.Forget()
	bs.BreakAll("GetProvider")
	p, err := r.Any(ctx, "ada@example.com", testPassword)
	assert.Nil(t, p)
	assert.ErrorIs(t, err, protocolauth.ErrUnavailable)
}

// Whether a rule asks this account for a second factor is a question to the
// database too.
func TestASecondFactorNobodyCouldAskAboutLetsNobodyIn(t *testing.T) {
	r, bs := unanswering(t)
	mkUser(t, bs.Store, "ada@example.com", model.RoleUser)
	ctx := from("203.0.113.1", "dav")
	bs.BreakAll("GetUserPermissionOverrides")
	for range 7 { // the second time from the cache, had the first been let in
		p, err := r.Any(ctx, "ada@example.com", testPassword)
		assert.Nil(t, p)
		assert.ErrorIs(t, err, protocolauth.ErrUnavailable)
	}
	bs.Break(nil)
	_, err := r.Any(ctx, "ada@example.com", testPassword)
	require.NoError(t, err)
}
