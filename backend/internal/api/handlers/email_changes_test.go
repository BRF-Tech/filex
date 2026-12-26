package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/mailer"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// An account's address changes only once its owner is known (EmailChanges),
// asked of the whole router with real sessions and a mail server that keeps
// what it is sent.

type changeFix struct {
	base  string
	admin *http.Client
	store db.Store
	sink  *smtpSink // nil: no mail server
}

func newChangeFix(t *testing.T, mail bool) changeFix {
	t.Helper()
	f := changeFix{}
	if mail {
		f.sink = newSMTPSink(t)
	}
	t.Cleanup(func() { auth.SetAddressOwnerNotice(nil) })
	srv, client, store := testutil.NewTestServerWith(t, nil, func(d *api.Deps) {
		if mail {
			d.Mailer = f.sink.mailer(t, d.Store)
		} else {
			d.Mailer = mailer.New(d.Store)
		}
	})
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	f.base, f.admin, f.store = srv.URL, client, store
	return f
}

func (f changeFix) account(t *testing.T, email, locale string) *model.User {
	t.Helper()
	hash, err := authlocal.HashPassword(personPassword)
	require.NoError(t, err)
	u, err := f.store.CreateUser(context.Background(), email, hash, model.RoleUser, locale, "UTC")
	require.NoError(t, err)
	return u
}

// in is a browser signed in to the account with this address.
func (f changeFix) in(t *testing.T, email string) *http.Client {
	t.Helper()
	c := browser(f.base)
	loginIn(t, f.base, c, "", email, personPassword)
	return c
}

func (f changeFix) call(t *testing.T, c *http.Client, method, path string, body any) (int, map[string]any) {
	t.Helper()
	status, raw := doReq(t, c, method, f.base+path, body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return status, out
}

// ask is the person's own save of another address.
func (f changeFix) ask(t *testing.T, c *http.Client, email string) (int, map[string]any) {
	t.Helper()
	return f.call(t, c, http.MethodPatch, "/api/auth/profile", map[string]any{"email": email, "current_password": personPassword})
}

func (f changeFix) confirm(t *testing.T, c *http.Client, token string) (int, map[string]any) {
	t.Helper()
	return f.call(t, c, http.MethodPost, "/api/auth/profile/email/confirm", map[string]any{"token": token})
}

func (f changeFix) address(t *testing.T, id int64) string {
	t.Helper()
	u, err := f.store.GetUser(context.Background(), id)
	require.NoError(t, err)
	return u.Email
}

func (f changeFix) waiting(t *testing.T, id int64) *model.EmailChange {
	t.Helper()
	c, err := f.store.GetEmailChange(context.Background(), id)
	require.NoError(t, err)
	return c
}

// mailTo is every message an address got, headers and text, oldest first.
func (f changeFix) mailTo(t *testing.T, address string) (out []struct {
	head map[string]string
	text string
}) {
	t.Helper()
	f.sink.mu.Lock()
	msgs := append([]string{}, f.sink.msgs...)
	f.sink.mu.Unlock()
	for _, m := range msgs {
		h, text := mailParts(t, m)
		if strings.Contains(h["To"], address) {
			out = append(out, struct {
				head map[string]string
				text string
			}{h, text})
		}
	}
	return out
}

var confirmLink = regexp.MustCompile(`/drive/confirm-email#confirm=([0-9]+\.[0-9a-f]+\.[A-Za-z0-9_-]+)`)

// link is the token of the last link an address got.
func (f changeFix) link(t *testing.T, address string) string {
	t.Helper()
	got := f.mailTo(t, address)
	require.NotEmpty(t, got, "no mail to %s", address)
	m := confirmLink.FindStringSubmatch(got[len(got)-1].text)
	require.NotNil(t, m, "the mail carries the link: %s", got[len(got)-1].text)
	return m[1]
}

func TestEmailChange_TheAddressIsWrittenWhenItsLinkIsConfirmed(t *testing.T) {
	f := newChangeFix(t, true)
	bob := f.account(t, "bob@example.test", "tr")
	c := f.in(t, "bob@example.test")

	status, out := f.ask(t, c, "bobby@example.test")
	require.Equal(t, http.StatusOK, status, out)
	change, _ := out["email_change"].(map[string]any)
	assert.Equal(t, "bobby@example.test", change["email"])
	assert.Equal(t, true, change["mailed"])
	assert.NotContains(t, change, "nonce")
	assert.Equal(t, "bob@example.test", f.address(t, bob.ID), "the account keeps its address")
	loginIn(t, f.base, browser(f.base), "", "bob@example.test", personPassword)

	// Each of the two addresses reads the account's language.
	link := f.mailTo(t, "bobby@example.test")
	require.Len(t, link, 1)
	assert.Equal(t, "tr", link[0].head["Content-Language"])
	assert.Equal(t, "E-posta adresinizi doğrulayın", link[0].head["Subject"])
	old := f.mailTo(t, "bob@example.test")
	require.Len(t, old, 1, "the address it has is told")
	assert.Equal(t, "filex hesabınızın e-posta adresi", old[0].head["Subject"])
	assert.NotContains(t, old[0].text, "bobby@", "not what the new one is")
	assert.NotContains(t, old[0].text, "#confirm=")

	// The link is nowhere in the database.
	token := f.link(t, "bobby@example.test")
	mac := token[strings.LastIndex(token, ".")+1:]
	assert.NotContains(t, f.waiting(t, bob.ID).Nonce, mac)

	// Reading the page spends nothing: a mail scanner opens links too.
	status, _ = doReq(t, browser(f.base), http.MethodGet, f.base+"/api/auth/profile/email/confirm", nil)
	assert.NotEqual(t, http.StatusOK, status)

	status, out = f.confirm(t, c, token)
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, "bobby@example.test", f.address(t, bob.ID))
	assert.Nil(t, f.waiting(t, bob.ID))
	assert.Len(t, f.mailTo(t, "bob@example.test"), 2, "and is told that it changed")
	loginIn(t, f.base, browser(f.base), "", "bobby@example.test", personPassword)

	status, out = f.confirm(t, c, token)
	assert.Equal(t, http.StatusBadRequest, status, "the link is spent")
	assert.Equal(t, "verify_invalid", out["reason"])
}

// ⚠⚠ Mallory writes Alice's address on their own account; the link reaches
// Alice, who opens it. Whether she is signed in to nothing, to an account of
// her own, or holds a key of one: Mallory's account does not get her address.
func TestEmailChange_TheLinkInSomebodyElsesHandsChangesNothing(t *testing.T) {
	f := newChangeFix(t, true)
	mallory := f.account(t, "mallory@example.test", "en")
	other := f.account(t, "alice.work@example.test", "en")
	m := f.in(t, "mallory@example.test")
	status, out := f.ask(t, m, "alice@example.test")
	require.Equal(t, http.StatusOK, status, out)
	token := f.link(t, "alice@example.test")
	untouched := func(after string) {
		t.Helper()
		assert.Equal(t, "mallory@example.test", f.address(t, mallory.ID), after)
		assert.Equal(t, "alice.work@example.test", f.address(t, other.ID), after)
	}

	nobody := browser(f.base)
	status, _ = f.confirm(t, nobody, token)
	assert.Equal(t, http.StatusUnauthorized, status, "signed out")
	assert.Equal(t, "", signedInAs(t, nobody, f.base), "the link signs nobody in")
	untouched("signed out")

	status, out = f.confirm(t, f.in(t, "alice.work@example.test"), token)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "other_account", out["reason"])
	untouched("signed in to her own account")

	key := issueToken(t, f.store, mallory.ID, fullScopes, nil)
	status, raw := callWithToken(t, http.MethodPost, f.base+"/api/auth/profile/email/confirm", key, `{"token":`+strconvQuote(token)+`}`)
	assert.Equal(t, http.StatusForbidden, status, raw)
	untouched("an API key of the account")
	assert.NotContains(t, f.mailTo(t, "alice@example.test")[0].text, "mallory@", "the mail does not say whose account it is")
}

// Everything that ends a request ends its link.
func TestEmailChange_WhatEndsALink(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, f changeFix, c *http.Client, u *model.User)
	}{
		{"another address", func(t *testing.T, f changeFix, c *http.Client, _ *model.User) {
			status, out := f.ask(t, c, "second@example.test")
			require.Equal(t, http.StatusOK, status, out)
		}},
		{"the same address again", func(t *testing.T, f changeFix, c *http.Client, _ *model.User) {
			status, out := f.call(t, c, http.MethodPost, "/api/auth/profile/email/verify", nil)
			require.Equal(t, http.StatusOK, status, out)
		}},
		{"taking it back", func(t *testing.T, f changeFix, c *http.Client, _ *model.User) {
			status, out := f.call(t, c, http.MethodDelete, "/api/auth/profile/email", nil)
			require.Equal(t, http.StatusOK, status, out)
		}},
		{"an administrator's no", func(t *testing.T, f changeFix, _ *http.Client, u *model.User) {
			status, out := f.call(t, f.admin, http.MethodPatch, "/api/admin/users/"+idStr(u.ID), map[string]any{"decline_email": true})
			require.Equal(t, http.StatusOK, status, out)
		}},
		{"an administrator's address", func(t *testing.T, f changeFix, _ *http.Client, u *model.User) {
			require.NoError(t, f.store.UpdateUserEmail(ctx, u.ID, "written@example.test"))
		}},
		{"a new password", func(t *testing.T, f changeFix, c *http.Client, _ *model.User) {
			status, out := f.call(t, c, http.MethodPost, "/api/auth/password",
				map[string]any{"current_password": personPassword, "new_password": "An0ther-Pa55-word!"})
			require.Equal(t, http.StatusOK, status, out)
		}},
		{"switching the account off", func(t *testing.T, f changeFix, _ *http.Client, u *model.User) {
			require.NoError(t, f.store.SetUserEnabled(ctx, u.ID, false))
			require.NoError(t, f.store.SetUserEnabled(ctx, u.ID, true))
		}},
		{"a day", func(t *testing.T, f changeFix, _ *http.Client, u *model.User) {
			w := f.waiting(t, u.ID)
			require.NotNil(t, w)
			require.NotNil(t, w.ExpiresAt)
			assert.WithinDuration(t, time.Now().Add(auth.EmailChangeTTL), *w.ExpiresAt, time.Minute)
			past := time.Now().Add(-time.Minute)
			w.ExpiresAt = &past
			require.NoError(t, f.store.PutEmailChange(ctx, *w))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChangeFix(t, true)
			u := f.account(t, "bob@example.test", "en")
			c := f.in(t, "bob@example.test")
			status, out := f.ask(t, c, "first@example.test")
			require.Equal(t, http.StatusOK, status, out)
			token := f.link(t, "first@example.test")

			tc.end(t, f, c, u)
			// Asked of the account's session while it stands, else of a new one.
			if signedInAs(t, c, f.base) == "" {
				pw := personPassword
				if tc.name == "a new password" {
					pw = "An0ther-Pa55-word!"
				}
				c = browser(f.base)
				loginIn(t, f.base, c, "", "bob@example.test", pw)
			}
			status, out = f.confirm(t, c, token)
			assert.Equal(t, http.StatusBadRequest, status, out)
			assert.Equal(t, "verify_invalid", out["reason"])
			assert.NotEqual(t, "first@example.test", f.address(t, u.ID))
		})
	}
}

// A link is for one account and one address, and a sign-up's is no address
// change's.
func TestEmailChange_AForgedLinkIsNothing(t *testing.T) {
	f := newChangeFix(t, true)
	bob, eve := f.account(t, "bob@example.test", "en"), f.account(t, "eve@example.test", "en")
	b, e := f.in(t, "bob@example.test"), f.in(t, "eve@example.test")
	_, _ = f.ask(t, b, "bobby@example.test")
	_, _ = f.ask(t, e, "evelyn@example.test")
	mine, theirs := f.link(t, "bobby@example.test"), f.link(t, "evelyn@example.test")
	p := strings.Split(mine, ".")
	q := strings.Split(theirs, ".")
	signup, err := auth.SignupToken(context.Background(), f.store, bob, time.Now())
	require.NoError(t, err)
	for name, token := range map[string]string{
		"empty": "", "cut": p[0] + "." + p[1], "changed": mine + "x", "another account's number": q[0] + "." + p[1] + "." + p[2],
		"another request": p[0] + "." + p[1] + "." + q[2], "a sign-up's": signup,
	} {
		status, out := f.confirm(t, b, token)
		assert.Equal(t, http.StatusBadRequest, status, "%s: %v", name, out)
	}
	assert.Equal(t, "bob@example.test", f.address(t, bob.ID))
	assert.Equal(t, "eve@example.test", f.address(t, eve.ID))
}

// Two people wait for one free address: the first to confirm has it, and the
// other is told in words.
func TestEmailChange_TheFirstToConfirmHasTheAddress(t *testing.T) {
	f := newChangeFix(t, true)
	bob, eve := f.account(t, "bob@example.test", "en"), f.account(t, "eve@example.test", "en")
	b, e := f.in(t, "bob@example.test"), f.in(t, "eve@example.test")
	status, _ := f.ask(t, b, "info@example.test")
	require.Equal(t, http.StatusOK, status)
	first := f.link(t, "info@example.test")
	status, out := f.ask(t, e, "info@example.test")
	require.Equal(t, http.StatusOK, status, out, "an address somebody only asked for is not taken, and nobody is told")
	second := f.link(t, "info@example.test")

	status, _ = f.confirm(t, e, second)
	require.Equal(t, http.StatusOK, status)
	status, out = f.confirm(t, b, first)
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "email_taken", out["error"])
	assert.Equal(t, "info@example.test already belongs to another account.", out["message"])
	assert.Equal(t, "info@example.test", f.address(t, eve.ID))
	assert.Equal(t, "bob@example.test", f.address(t, bob.ID))
	assert.Nil(t, f.waiting(t, bob.ID), "the request is over")
}

// An address another account has is taken in every spelling, and is told only
// to somebody who proved the account is theirs.
func TestEmailChange_ATakenAddressIsTakenInAnySpelling(t *testing.T) {
	f := newChangeFix(t, true)
	alice := f.account(t, "alice@example.test", "en")
	f.account(t, "bob@example.test", "en")
	b := f.in(t, "bob@example.test")
	for _, typed := range []string{"alice@example.test", " ALICE@Example.Test ", "ａlice@example.test"} {
		status, out := f.ask(t, b, typed)
		assert.Equal(t, http.StatusConflict, status, "%q: %v", typed, out)
		assert.Equal(t, "email_taken", out["error"], typed)
	}
	// One an earlier version stored the way it was typed.
	require.NoError(t, f.store.UpdateUserEmail(context.Background(), alice.ID, "Alice@Example.test"))
	status, out := f.ask(t, b, "alice@example.test")
	assert.Equal(t, http.StatusConflict, status, out)

	status, out = f.call(t, b, http.MethodPatch, "/api/auth/profile", map[string]any{"email": "alice@example.test"})
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "password_required", out["error"], "without the password it is not told")
	assert.Zero(t, f.sink.count(), "nobody was mailed")
}

func TestEmailChange_NeedsTheAccountsPassword(t *testing.T) {
	f := newChangeFix(t, true)
	bob := f.account(t, "bob@example.test", "tr")
	b := f.in(t, "bob@example.test")
	for given, want := range map[string]string{"": "password_required", "not it": "password_wrong"} {
		status, out := f.call(t, b, http.MethodPatch, "/api/auth/profile",
			map[string]any{"email": "bobby@example.test", "current_password": given, "display_name": "Bobby"})
		assert.Equal(t, http.StatusForbidden, status)
		assert.Equal(t, want, out["error"])
		assert.Equal(t, want, out["reason"])
		// ⚠ An app from before 0.75 has no box for current_password and says
		// nothing of a refusal that names one; without a field it says it.
		if given == "" {
			assert.NotContains(t, out, "field")
		} else {
			assert.Equal(t, "current_password", out["field"], "only somebody who was asked sends one")
		}
		assert.NotEmpty(t, out["message"])
	}
	assert.Nil(t, f.waiting(t, bob.ID))
	u, err := f.store.GetUser(context.Background(), bob.ID)
	require.NoError(t, err)
	assert.NotEqual(t, "Bobby", u.DisplayName, "a refused save writes nothing")

	// The rest of the profile needs none, with the address it has sent along.
	status, out := f.call(t, b, http.MethodPatch, "/api/auth/profile", map[string]any{"email": "bob@example.test", "display_name": "Bobby"})
	assert.Equal(t, http.StatusOK, status, out)

	// An account that signs in elsewhere has none: its person's session, not
	// a key.
	sso, err := f.store.CreateUser(context.Background(), "sso@example.test", "", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	key := issueToken(t, f.store, sso.ID, fullScopes, nil)
	status, raw := callWithToken(t, http.MethodPatch, f.base+"/api/auth/profile", key, `{"email":"new@example.test"}`)
	assert.Equal(t, http.StatusForbidden, status, raw)
	assert.Contains(t, raw, "session_required")
	assert.Nil(t, f.waiting(t, sso.ID))
	require.NoError(t, f.store.UpdateUserLocale(context.Background(), sso.ID, "tr", "UTC"))
	status, raw = callWithToken(t, http.MethodPost, f.base+"/api/auth/profile/email/verify", key, "")
	assert.Equal(t, http.StatusForbidden, status)
	assert.Contains(t, raw, "tarayıcınızda", "said in the reader's language, with the way on")
}

// Whoever sits at somebody's session does not guess their password there: the
// guesses are counted for the account, at both doors that ask for it, and past
// the limit the right one is not told from a wrong one.
func TestEmailChange_PasswordGuessesAreLimited(t *testing.T) {
	f := newChangeFix(t, true)
	bob := f.account(t, "bob@example.test", "en")
	f.account(t, "eve@example.test", "en")
	b := f.in(t, "bob@example.test")
	address := func(password string) int {
		status, _ := f.call(t, b, http.MethodPatch, "/api/auth/profile", map[string]any{"email": "bobby@example.test", "current_password": password})
		return status
	}
	change := func(c *http.Client, password string) (int, map[string]any) {
		return f.call(t, c, http.MethodPost, "/api/auth/password", map[string]any{"current_password": password, "new_password": "An0ther-Pa55-word!"})
	}
	assert.Equal(t, http.StatusForbidden, address(""), "not a guess")
	for i := 0; i < 5; i++ {
		assert.Equal(t, http.StatusForbidden, address("guess"))
		status, _ := change(b, "guess")
		assert.Equal(t, http.StatusUnauthorized, status)
	}
	assert.Equal(t, http.StatusTooManyRequests, address(personPassword))
	status, out := change(b, personPassword)
	assert.Equal(t, http.StatusTooManyRequests, status)
	assert.Equal(t, "rate_limited", out["reason"])
	assert.Nil(t, f.waiting(t, bob.ID))
	f.in(t, "bob@example.test") // the password is what it was
	status, out = change(f.in(t, "eve@example.test"), personPassword)
	assert.Equal(t, http.StatusOK, status, "%v: one account's limit is not another's", out)
}

func TestEmailChange_RequestsAreLimited(t *testing.T) {
	f := newChangeFix(t, true)
	f.account(t, "bob@example.test", "en")
	f.account(t, "eve@example.test", "en")
	b := f.in(t, "bob@example.test")
	for i := 0; i < 5; i++ {
		status, out := f.ask(t, b, "n"+idStr(int64(i))+"@example.test")
		require.Equal(t, http.StatusOK, status, out)
	}
	status, out := f.ask(t, b, "late@example.test")
	assert.Equal(t, http.StatusTooManyRequests, status)
	assert.Equal(t, "rate_limited", out["error"])
	status, _ = f.call(t, b, http.MethodPost, "/api/auth/profile/email/verify", nil)
	assert.Equal(t, http.StatusTooManyRequests, status, "the same limit for asking again")
	assert.Empty(t, f.mailTo(t, "late@example.test"))
	status, _ = f.ask(t, f.in(t, "eve@example.test"), "evelyn@example.test")
	assert.Equal(t, http.StatusOK, status, "one account's limit is not another's")
}

// Without a mail server an administrator decides; what they write themselves
// is written.
func TestEmailChange_WithoutMailAnAdministratorDecides(t *testing.T) {
	f := newChangeFix(t, false)
	bob := f.account(t, "bob@example.test", "en")
	b := f.in(t, "bob@example.test")
	status, out := f.ask(t, b, "bobby@example.test")
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, false, out["email_change"].(map[string]any)["mailed"])
	assert.Equal(t, "bob@example.test", f.address(t, bob.ID))
	assert.Nil(t, f.waiting(t, bob.ID).ExpiresAt, "a request to a person does not run out")

	user := "/api/admin/users/" + idStr(bob.ID)
	status, raw := doReq(t, f.admin, http.MethodGet, f.base+"/api/admin/users", nil)
	require.Equal(t, http.StatusOK, status)
	var list []struct {
		ID     int64              `json:"id"`
		Change *model.EmailChange `json:"email_change"`
	}
	require.NoError(t, json.Unmarshal(raw, &list))
	found := false
	for _, u := range list {
		if u.ID == bob.ID {
			found = u.Change != nil && u.Change.Email == "bobby@example.test"
		} else {
			assert.Nil(t, u.Change)
		}
	}
	assert.True(t, found, "the Users page shows the request")

	// Nobody but an administrator, and only the address they read.
	status, _ = f.call(t, b, http.MethodPatch, user, map[string]any{"confirm_email": "bobby@example.test"})
	assert.Equal(t, http.StatusForbidden, status)
	status, out = f.call(t, f.admin, http.MethodPatch, user, map[string]any{"confirm_email": "somebody@example.test"})
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "email_changed", out["reason"])
	status, out = f.call(t, f.admin, http.MethodPatch, user, map[string]any{"confirm_email": "bobby@example.test"})
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, "bobby@example.test", f.address(t, bob.ID))
	assert.Nil(t, f.waiting(t, bob.ID))

	status, _ = f.ask(t, b, "again@example.test")
	require.Equal(t, http.StatusOK, status)
	status, _ = f.call(t, f.admin, http.MethodPatch, user, map[string]any{"decline_email": true})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "bobby@example.test", f.address(t, bob.ID))
	assert.Nil(t, f.waiting(t, bob.ID))

	// The administrator's own address, from their own page.
	status, out = f.call(t, f.admin, http.MethodPatch, "/api/auth/profile", map[string]any{"email": "root@example.test", "current_password": "TestAdminPass!1"})
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, "root@example.test", out["email"])
	assert.Nil(t, out["email_change"])

	status, out = f.call(t, b, http.MethodPost, "/api/auth/profile/email/verify", nil)
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "nothing_to_confirm", out["reason"])
}

// An account an earlier version let write its address: its person confirms it
// from their own page, and the mailbox alone does not.
func TestEmailChange_AnAddressAnEarlierVersionWroteIsConfirmedByItsPerson(t *testing.T) {
	f := newChangeFix(t, true)
	bob := f.account(t, "bob@example.test", "en")
	dbtest.OwnAddress(t, f.store, bob.ID, "bobby@example.test")
	f.account(t, "eve@example.test", "en")
	b := f.in(t, "bobby@example.test")
	status, out := f.call(t, b, http.MethodPost, "/api/auth/profile/email/verify", nil)
	require.Equal(t, http.StatusOK, status, out)
	token := f.link(t, "bobby@example.test")
	status, _ = f.confirm(t, f.in(t, "eve@example.test"), token)
	assert.Equal(t, http.StatusForbidden, status)
	u, err := f.store.GetUser(context.Background(), bob.ID)
	require.NoError(t, err)
	assert.True(t, u.EmailUnconfirmed)

	status, out = f.confirm(t, b, token)
	require.Equal(t, http.StatusOK, status, out)
	u, err = f.store.GetUser(context.Background(), bob.ID)
	require.NoError(t, err)
	assert.False(t, u.EmailUnconfirmed)
	assert.Equal(t, "bobby@example.test", u.Email)
	assert.Len(t, f.mailTo(t, "bobby@example.test"), 1, "nothing changed, so nothing to tell")
}

// A sign-in refused over an address nobody confirmed mails that address its
// link, once an hour. ⚠⚠ When it is somebody else's, their opening it does not
// give the account their address either.
func TestEmailChange_ARefusedSignInMailsTheAddress(t *testing.T) {
	f := newChangeFix(t, true)
	ctx := context.Background()
	mallory := f.account(t, "mallory@example.test", "en")
	dbtest.OwnAddress(t, f.store, mallory.ID, "alice@example.test")
	refuse := func() {
		t.Helper()
		u, err := f.store.GetUser(ctx, mallory.ID)
		require.NoError(t, err)
		require.Error(t, auth.AccountByAddress(ctx, f.store, u, auth.AddressMatch{Driver: "oidc", Identifier: "alice"}))
	}
	refuse()
	require.Eventually(t, func() bool { return f.sink.count() == 1 }, 10*time.Second, 20*time.Millisecond)
	token := f.link(t, "alice@example.test")

	status, _ := f.confirm(t, browser(f.base), token)
	assert.Equal(t, http.StatusUnauthorized, status)
	refuse()
	refuse()
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, 1, f.sink.count(), "not a mail for every attempt")
	u, err := f.store.GetUser(ctx, mallory.ID)
	require.NoError(t, err)
	assert.True(t, u.EmailUnconfirmed, "Alice's click vouched for Mallory's account")

	// The account's own person opens it.
	status, out := f.confirm(t, f.in(t, "alice@example.test"), token)
	require.Equal(t, http.StatusOK, status, out)
	u, err = f.store.GetUser(ctx, mallory.ID)
	require.NoError(t, err)
	assert.NoError(t, auth.AccountByAddress(ctx, f.store, u, auth.AddressMatch{Driver: "oidc", Identifier: "alice"}))
}

// Another tenant's administrator neither sees nor decides a request.
func TestEmailChange_AnotherTenantsAdministratorHasNoSay(t *testing.T) {
	f := newMTFix(t, true)
	ctx := context.Background()
	c, err := auth.NewEmailChange(f.UserB, "new@bravo.test", false, time.Now())
	require.NoError(t, err)
	require.NoError(t, f.Store.PutEmailChange(ctx, c))
	for _, body := range []map[string]any{{"confirm_email": "new@bravo.test"}, {"decline_email": true}} {
		status, raw := sessionJSON(t, f.AdminA, http.MethodPatch, f.URL+"/api/admin/users/"+idStr(f.UserB), body)
		assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, status, raw)
	}
	left, err := f.Store.GetEmailChange(ctx, f.UserB)
	require.NoError(t, err)
	assert.NotNil(t, left)
	status, raw := sessionJSON(t, f.AdminA, http.MethodGet, f.URL+"/api/admin/users", nil)
	require.Equal(t, http.StatusOK, status)
	assert.NotContains(t, raw, "new@bravo.test")
}
