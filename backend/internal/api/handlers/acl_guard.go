package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// aclAllowName reports whether the request's user has at least `need` on rel
// within the storage named storageName. A nil resolver (ACL unwired, e.g.
// tests) allows; any resolution error denies. Shared by the file-mutation /
// read handlers that resolve a storage by adapter name.
func aclAllowName(ctx context.Context, resolver *acl.Resolver, store db.Store, storageName, rel string, need acl.Level) bool {
	return newACLByName(ctx, resolver, store).allow(storageName, rel, need)
}

// aclByName is aclAllowName for many rows at once: each storage's permission
// set is read the first time a row of it is asked about, and kept. A listing
// judged row by row (the trash) paid three queries a row without it.
type aclByName struct {
	ctx      context.Context
	resolver *acl.Resolver
	store    db.Store
	sets     map[string]*acl.Set // nil: the storage or its set could not be read
}

func newACLByName(ctx context.Context, resolver *acl.Resolver, store db.Store) *aclByName {
	return &aclByName{ctx: ctx, resolver: resolver, store: store, sets: map[string]*acl.Set{}}
}

// allow is aclAllowName's answer: a nil resolver allows, any resolution error
// denies.
func (a *aclByName) allow(storageName, rel string, need acl.Level) bool {
	if a.resolver == nil {
		return true
	}
	set := a.set(storageName)
	return set != nil && set.Effective(rel) >= need
}

// allowTrashed is allow for an item in the trash that came from orig and is
// at `at` (acl.Set.ForTrashed: the grants it took into the trash count at
// orig, the ones given at orig since do not).
func (a *aclByName) allowTrashed(storageName, orig, at string, need acl.Level) bool {
	if a.resolver == nil {
		return true
	}
	set := a.set(storageName).ForTrashed(orig, at)
	return set != nil && set.Effective(orig) >= need
}

// set is the caller's set on a storage, loaded once; nil when it cannot be.
func (a *aclByName) set(storageName string) *acl.Set {
	set, known := a.sets[storageName]
	if !known {
		if st, err := a.store.GetStorageByName(a.ctx, storageName); err == nil && st != nil {
			if s, err := a.resolver.LoadSet(a.ctx, auth.UserFrom(a.ctx), st); err == nil {
				set = s
			}
		}
		a.sets[storageName] = set
	}
	return set
}

// aclAllowID is aclAllowName keyed by storage id.
func aclAllowID(ctx context.Context, resolver *acl.Resolver, store db.Store, storageID int64, rel string, need acl.Level) bool {
	if resolver == nil {
		return true
	}
	st, err := store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		return false
	}
	set, err := resolver.LoadSet(ctx, auth.UserFrom(ctx), st)
	if err != nil || set == nil {
		return false
	}
	return set.Effective(rel) >= need
}

// aclAllowForPlugin is aclAllowID for an app-plugin job submit BY THE CALLER
// of this request: the lock cap is waived when the file is locked by pluginID
// itself — the app that froze the document is the one that must still write
// into it (the signature), so its own jobs are judged on the level the caller
// would have without the lock.
func aclAllowForPlugin(ctx context.Context, resolver *acl.Resolver, store db.Store, storageID int64, rel string, need acl.Level, pluginID int64) bool {
	return aclAllowForPluginAs(ctx, resolver, store, auth.UserFrom(ctx), storageID, rel, need, pluginID)
}

// aclAllowForPluginAs is the same question asked about a NAMED person rather
// than about whoever is holding this request.
//
// ⚠⚠ It exists because the two doors that queue an app-plugin job disagree
// about who the actor is. The authenticated submit runs as the person on the
// keyboard, so reading the context is right. A public page's submit
// (PublicAPI.enqueueAsCreator) is pressed by an ANONYMOUS visitor and queued
// as the link's CREATOR — the worker reads the creator's storage with the
// creator's grants — so asking the context there would have judged the job by
// the rights of a person who has none, i.e. refused everything, and copying
// this body with the creator substituted would have been the second
// implementation this repo forbids. One body, two entry points: whatever the
// lock waiver or the level arithmetic grows into, both doors grow with it.
//
// ⚠ user == nil is NOT "unknown, allow": acl.Set.Effective answers LevelNone
// for a nil user, so a link whose creator was deleted stops queueing jobs.
// That is the intended answer — the account whose ACL the job would run under
// no longer exists.
func aclAllowForPluginAs(ctx context.Context, resolver *acl.Resolver, store db.Store, user *model.User, storageID int64, rel string, need acl.Level, pluginID int64) bool {
	if resolver == nil {
		return true
	}
	st, err := store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		return false
	}
	set, err := resolver.LoadSet(ctx, user, st)
	if err != nil || set == nil {
		return false
	}
	if set.Effective(rel) >= need {
		return true
	}
	if l := set.Lock(rel); l != nil && l.PluginID == pluginID {
		return set.EffectiveIgnoringLocks(rel) >= need
	}
	return false
}

// aclLockWithin returns the app-plugin lock that forbids moving, renaming or
// deleting rel (a lock on rel itself or on anything under it), or nil. It
// binds administrators too — a document under signature stays put for
// everyone — so it is checked even when the resolver would grant owner.
func aclLockWithin(ctx context.Context, resolver *acl.Resolver, store db.Store, storageID int64, rel string) *model.AppPluginLock {
	if resolver == nil {
		return nil
	}
	st, err := store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		return nil
	}
	set, err := resolver.LoadSet(ctx, auth.UserFrom(ctx), st)
	if err != nil || set == nil {
		return nil
	}
	return set.LockWithin(rel)
}

// lockedAnswer writes the 423 a locked source gets: who holds the lock and
// why, so the client can say more than "forbidden".
//
// ⚠ The sentence is the server's (lockedMessage), in the reader's language:
// the explorer, the admin panel, WebDAV's and the CLI's reader all print the
// same "e-Signature locked this file until 2026-10-03 14:00: signatures are
// being collected". It used to be the English "locked by app sign: <path>",
// which the explorer replaced with its own words and the admin panel with
// the app's bare id (0.54 audit A3). The fields stay for a program.
func lockedAnswer(w http.ResponseWriter, r *http.Request, l *model.AppPluginLock, rel string) {
	body := map[string]any{"error": "locked", "message": lockedMessage(r, l), "plugin": l.PluginName, "path": l.Rel}
	// The refusal is read by a person too (the toast says who is holding the
	// file), so it carries the app's label beside its name — see lockView.
	if label := lockAppLabel(l.PluginName); len(label) > 0 {
		body["plugin_label"] = label
	}
	plain, text := lockReasonOf(l)
	if plain != "" {
		body["reason"] = plain
	}
	if len(text) > 0 {
		body["reason_text"] = text
	}
	if l.Until != nil {
		body["until"] = l.Until
	}
	writeJSON(w, http.StatusLocked, body)
}

// lockedMessage is a lock said in the reader's language: the app's label
// (its manifest name when it has none, "An app" when not even that), the
// app's own reason in the reader's language when it gave one, and the end of
// the lock on the reader's clock.
func lockedMessage(r *http.Request, l *model.AppPluginLock) string {
	lang := langOf(r)
	app := lockAppLabel(l.PluginName).Get(lang)
	if app == "" {
		app = l.PluginName
	}
	if app == "" {
		app = srvtext.Text(lang, "server.applock.some_app", nil)
	}
	plain, words := lockReasonOf(l)
	reason := words.Get(lang)
	if reason == "" {
		reason = plain
	}
	vars := srvtext.Vars{"app": app}
	key := "server.applock.held"
	if reason != "" {
		key += "_reason"
		vars["reason"] = reason
	}
	if l.Until != nil {
		key += "_until"
		vars["date"] = readerClock(r, *l.Until)
	}
	return srvtext.Text(lang, key, vars)
}

// readerClock is a moment as the reader's clock shows it: in the account's
// time zone when it chose one, else UTC and saying so. Numbers only
// (2026-10-03 14:00), which read the same in every language.
func readerClock(r *http.Request, t time.Time) string {
	if u := auth.UserFrom(r.Context()); u != nil && u.Timezone != "" {
		if loc, err := time.LoadLocation(u.Timezone); err == nil {
			return t.In(loc).Format("2006-01-02 15:04")
		}
	}
	return t.UTC().Format("2006-01-02 15:04") + " UTC"
}
