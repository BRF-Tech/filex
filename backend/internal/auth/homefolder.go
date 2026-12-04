package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
)

// ── The account's own folder (task #400, the New accounts setting) ─────────
//
// With the setting's "own folder" on, every account filex opens by itself
// gets a folder of its own: <storage>/<parent>/<uid>, given to it as Owner
// (Viewer on a viewer account, the ceiling every grant of a viewer has).
//
//   - The folder is named after the account's uid (Store.EnsureUserUID), never
//     after its username or address: both can change, a username given up can
//     be taken by another account, and two tenants can hold the same address.
//   - The person's link to it is the catalogue's node id, kept in
//     user_node_meta under HomeFolderMetaKey (the value is the id of the grant
//     made for it). A rename or a move through filex keeps the node id, and
//     the next sign-in moves the grant to the folder's new path (keepHomeFolder);
//     nothing looks the folder up by name.
//   - Made once. The account is marked as owed a folder when it is opened
//     (users.home_folder_due); the mark goes once the folder is made, so a
//     second sign-in makes no second one, and a folder already at the path
//     (an earlier attempt that got that far) is used as it is.
//   - Made for an account that can sign in: one a sign-up keeps switched off
//     (waiting for an administrator, or for its address to be confirmed) gets
//     it at its first sign-in, so a sign-up nobody approves leaves no folder
//     on the storage.
//   - A folder that cannot be made (the storage unreachable, the catalogue
//     unwritable) never fails the sign-in: logged, audited
//     (AuditActionHomeFolderFailed), and tried again at a later sign-in
//     (RecordSignIn), at most once per homeFolderRetry.
//   - A rename or a move made outside filex (on the disk, then synced) is a
//     new folder to the catalogue: the link is lost, and the grant stays on
//     the old path; filex makes no second folder for the account.
//   - Deleting the account leaves the folder where it is: its files are the
//     organisation's, an administrator decides (docs/RBAC.md). The link goes
//     with the account, so the folder is then read by its stored name.
//   - Shown by a name people read, never by the uid: "My folder" to its owner
//     (capabilities home_folder) and the owner's name to whoever else it
//     appears to (HomeFoldersSeenBy, capabilities home_folders). Display only.

// HomeFolderMetaKey is the user_node_meta key of the account's own folder.
const HomeFolderMetaKey = "home_folder"

// Audit actions of the own folder.
const (
	AuditActionHomeFolder       = "auth.home_folder"
	AuditActionHomeFolderFailed = "auth.home_folder_failed"
)

// HomeFolderMaker makes the folder at rel of a storage, on the storage and in
// the catalogue, and answers its node id; a folder already there is used as
// it is. An error when either cannot be done.
type HomeFolderMaker func(ctx context.Context, storageID int64, rel string) (int64, error)

// homeFolderMakers holds the maker of each database: the server registers
// the file manager's for its own (handlers.Manager.EnsureFolder). Keyed by
// the innermost store (db.Innermost): the providers and the handlers hold
// different wrappings of the same one, and a test server's account is never
// given a folder by another test server's file manager.
var homeFolderMakers sync.Map

// RegisterHomeFolderMaker sets the maker of store's database and returns a
// function that puts the previous one back.
func RegisterHomeFolderMaker(store db.Store, m HomeFolderMaker) func() {
	key, ok := storeKey(store)
	if !ok {
		return func() {}
	}
	prev, had := homeFolderMakers.Load(key)
	homeFolderMakers.Store(key, m)
	return func() {
		if had {
			homeFolderMakers.Store(key, prev)
			return
		}
		homeFolderMakers.Delete(key)
	}
}

func homeFolderMaker(store db.Store) HomeFolderMaker {
	key, ok := storeKey(store)
	if !ok {
		return nil
	}
	if v, ok := homeFolderMakers.Load(key); ok {
		if m, ok := v.(HomeFolderMaker); ok {
			return m
		}
	}
	return nil
}

// storeKey is the innermost store, when it can key a map (a pointer can; a
// struct holding a map or a slice would panic).
func storeKey(store db.Store) (any, bool) {
	in := db.Innermost(store)
	if in == nil || !reflect.TypeOf(in).Comparable() {
		return nil, false
	}
	return in, true
}

// homeKey is one account of one database: user ids start again at 1 in
// every test database.
type homeKey struct {
	store any
	user  int64
}

// homeFolderRetry is how long a failed attempt waits before the next sign-in
// tries again: the header proxy signs in on every request, and a storage that
// is down would otherwise be asked, and audited, for each one.
const homeFolderRetry = 5 * time.Minute

// homeFolderUpkeepEvery is how often a sign-in looks after the own folder
// (HomeFolderUpkeep): every request is a sign-in for the header proxy.
const homeFolderUpkeepEvery = time.Minute

var (
	homeFolderTried   sync.Map // homeKey → time of the last failed attempt
	homeFolderChecked sync.Map // homeKey → time of the last upkeep
)

func recently(m *sync.Map, store db.Store, userID int64, within time.Duration) bool {
	key, ok := storeKey(store)
	if !ok {
		return false
	}
	v, ok := m.Load(homeKey{key, userID})
	if !ok {
		return false
	}
	at, _ := v.(time.Time)
	return time.Since(at) < within
}

func mark(m *sync.Map, store db.Store, userID int64) {
	if key, ok := storeKey(store); ok {
		m.Store(homeKey{key, userID}, time.Now())
	}
}

func unmark(m *sync.Map, store db.Store, userID int64) {
	if key, ok := storeKey(store); ok {
		m.Delete(homeKey{key, userID})
	}
}

// HomeFolderUpkeep is a sign-in's part (RecordSignIn): the own folder made
// when an earlier attempt could not, and its grant kept where the folder is.
// At most once a minute per account.
func HomeFolderUpkeep(ctx context.Context, store db.Store, u *model.User) {
	if store == nil || u == nil || recently(&homeFolderChecked, store, u.ID, homeFolderUpkeepEvery) {
		return
	}
	mark(&homeFolderChecked, store, u.ID)
	MakeHomeFolder(ctx, store, "sign-in", u)
	keepHomeFolder(ctx, store, u)
}

// owesHomeFolder marks a just-opened account as owed its own folder and makes
// it (StartNewAccount, with the setting's folder on).
func owesHomeFolder(ctx context.Context, store db.Store, driver string, u *model.User) {
	if err := store.SetUserHomeFolderDue(ctx, u.ID, true); err != nil {
		slog.Warn(driver+": could not record that the new account is owed its own folder",
			slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
		return
	}
	unmark(&homeFolderTried, store, u.ID)
	MakeHomeFolder(ctx, store, driver, u)
}

// MakeHomeFolder makes the account's own folder when the account is owed one
// and the setting still gives one. Nothing here fails a sign-in.
func MakeHomeFolder(ctx context.Context, store db.Store, driver string, u *model.User) {
	if store == nil || u == nil {
		return
	}
	due, err := store.UserHomeFolderDue(ctx, u.ID)
	if err != nil || !due {
		return
	}
	if AccountBlock(ctx, store, u) != "" {
		slog.Debug(driver+": the account is switched off; its own folder is made at its first sign-in", slog.Int64("user_id", u.ID))
		return
	}
	if recently(&homeFolderTried, store, u.ID, homeFolderRetry) {
		return
	}
	settle := func(why string) {
		slog.Info(driver+": the account is no longer owed its own folder: "+why, slog.Int64("user_id", u.ID))
		_ = store.SetUserHomeFolderDue(ctx, u.ID, false)
	}
	f := ReadStartingAccess(ctx, store).Folder
	if f == nil {
		settle("the New accounts setting gives none now")
		return
	}
	st, err := store.GetStorage(ctx, f.StorageID)
	if err != nil || st == nil {
		homeFolderFailed(ctx, store, driver, u, f.StorageID, f.Parent, errors.New("the storage of the setting's folder does not exist"))
		return
	}
	if !st.RBACEnabled {
		settle("the storage has per-item access control off, every account reaches it already")
		return
	}
	if !storageForAccount(ctx, store, st.ID, u) {
		settle("the storage is not one the account's tenant reaches")
		return
	}
	maker := homeFolderMaker(store)
	if maker == nil {
		// A sign-in outside the server's routes (a protocol's first sign-in):
		// the web sign-in makes it.
		slog.Debug(driver+": no file manager to make the account's own folder with yet", slog.Int64("user_id", u.ID))
		return
	}
	uid, err := store.EnsureUserUID(ctx, u.ID)
	if err != nil {
		homeFolderFailed(ctx, store, driver, u, st.ID, f.Parent, fmt.Errorf("the account's uid: %w", err))
		return
	}
	rel := acl.CleanRel(path.Join(f.Parent, uid))
	nodeID, err := maker(ctx, st.ID, rel)
	if err != nil {
		homeFolderFailed(ctx, store, driver, u, st.ID, rel, err)
		return
	}
	g, err := store.CreateFileGrant(ctx, &model.FileGrant{
		StorageID: st.ID, PathPrefix: rel, IsDir: true, UserID: u.ID, Level: homeFolderLevel(u),
	})
	if err != nil {
		homeFolderFailed(ctx, store, driver, u, st.ID, rel, fmt.Errorf("the grant: %w", err))
		return
	}
	if err := store.SetUserNodeMeta(ctx, u.ID, nodeID, HomeFolderMetaKey, strconv.FormatInt(g.ID, 10)); err != nil {
		homeFolderFailed(ctx, store, driver, u, st.ID, rel, fmt.Errorf("the link to the folder: %w", err))
		return
	}
	if err := store.SetUserHomeFolderDue(ctx, u.ID, false); err != nil {
		slog.Warn(driver+": the account's own folder is made but still marked as owed", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
	}
	unmark(&homeFolderTried, store, u.ID)
	perm.InvalidateFor(ctx, u.ID)
	slog.Info(driver+": made the account's own folder", slog.Int64("user_id", u.ID),
		slog.Int64("storage_id", st.ID), slog.String("path", rel), slog.Int64("node_id", nodeID))
	auditHomeFolder(ctx, store, AuditActionHomeFolder, u, map[string]any{
		"storage_id": st.ID, "storage": st.Name, "path": rel, "node_id": nodeID, "level": g.Level,
	})
}

// homeFolderLevel is Owner, or Viewer for a viewer account.
func homeFolderLevel(u *model.User) string {
	if u.IsViewer() {
		return model.GrantViewer
	}
	return model.GrantOwner
}

func homeFolderFailed(ctx context.Context, store db.Store, driver string, u *model.User, storageID int64, rel string, err error) {
	mark(&homeFolderTried, store, u.ID)
	slog.Warn(driver+": could not make the account's own folder; a later sign-in tries again",
		slog.Int64("user_id", u.ID), slog.Int64("storage_id", storageID), slog.String("path", rel), slog.String("err", err.Error()))
	auditHomeFolder(ctx, store, AuditActionHomeFolderFailed, u, map[string]any{
		"storage_id": storageID, "path": rel, "error": err.Error(),
	})
}

func auditHomeFolder(ctx context.Context, store db.Store, action string, u *model.User, meta map[string]any) {
	if u.ProviderID != nil {
		meta["provider_id"] = *u.ProviderID
	}
	if err := store.InsertAuditEntry(ctx, &model.AuditEntry{
		Action: action, TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10), Metadata: meta,
	}); err != nil {
		slog.Warn("auth: could not audit the account's own folder", slog.String("action", action), slog.String("err", err.Error()))
	}
}

// keepHomeFolder keeps the account's grant on its own folder where the folder
// is: a rename or a move through filex keeps the folder's node id but not the
// path the grant names, so the grant is moved to the folder's path now. A
// grant an administrator removed stays removed.
func keepHomeFolder(ctx context.Context, store db.Store, u *model.User) {
	nodes, err := store.ListNodesByUserMeta(ctx, u.ID, HomeFolderMetaKey, 1)
	if err != nil || len(nodes) == 0 {
		return
	}
	n := nodes[0]
	raw, err := store.GetUserNodeMeta(ctx, u.ID, n.ID, HomeFolderMetaKey)
	if err != nil {
		return
	}
	gid, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || gid <= 0 {
		return
	}
	g, err := store.GetFileGrant(ctx, gid)
	if err != nil || g == nil || g.UserID != u.ID {
		return
	}
	want := acl.CleanRel(n.Path)
	if g.StorageID == n.StorageID && g.PathPrefix == want {
		return
	}
	ng, err := store.CreateFileGrant(ctx, &model.FileGrant{
		StorageID: n.StorageID, PathPrefix: want, IsDir: true, UserID: u.ID, Level: g.Level,
	})
	if err != nil {
		slog.Warn("auth: could not move the grant of the account's own folder to where the folder is now",
			slog.Int64("user_id", u.ID), slog.Int64("node_id", n.ID), slog.String("err", err.Error()))
		return
	}
	if ng.ID != g.ID {
		if err := store.DeleteFileGrant(ctx, g.ID); err != nil {
			slog.Warn("auth: the grant on the own folder's old path could not be removed",
				slog.Int64("user_id", u.ID), slog.Int64("grant_id", g.ID), slog.String("err", err.Error()))
		}
	}
	if err := store.SetUserNodeMeta(ctx, u.ID, n.ID, HomeFolderMetaKey, strconv.FormatInt(ng.ID, 10)); err != nil {
		slog.Warn("auth: could not record the moved grant of the account's own folder", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
	}
	perm.InvalidateFor(ctx, u.ID)
	slog.Info("auth: the account's own folder moved; its grant follows", slog.Int64("user_id", u.ID),
		slog.String("from", g.PathPrefix), slog.String("to", want))
}

// HomeFolderOf is the account's own folder, or nil: the live node its link
// names.
func HomeFolderOf(ctx context.Context, store db.Store, userID int64) *model.Node {
	if store == nil {
		return nil
	}
	nodes, err := store.ListNodesByUserMeta(ctx, userID, HomeFolderMetaKey, 1)
	if err != nil || len(nodes) == 0 {
		return nil
	}
	return nodes[0]
}

// HomeFoldersSeenBy names the other accounts' own folders the caller can
// see: wire path (<storage name>://<path>) -> the owner's name
// (model.PersonLabel), for the explorer to show instead of the uid the folder
// is stored under. The caller's own is not in it (HomeFolderOf).
//
// ⚠ A name is told only for a folder that appears to the caller: a storage
// the caller's store reaches (another tenant's is not found) and a folder the
// caller's access lets them see (acl.Set.CanSee: an administrator, anyone the
// folder or something inside it is shared with). Everybody else learns
// nothing - not that the folder exists, not whose it is. Found by the link
// (user_node_meta), never by a name.
func HomeFoldersSeenBy(ctx context.Context, store db.Store, resolver *acl.Resolver, caller *model.User) map[string]string {
	if store == nil || resolver == nil || caller == nil {
		return nil
	}
	links, err := store.ListUserNodeLinks(ctx, HomeFolderMetaKey)
	if err != nil {
		slog.Warn("auth: own folders could not be listed", slog.String("err", err.Error()))
		return nil
	}
	type access struct {
		st  *model.Storage
		set *acl.Set
	}
	byStorage := map[int64]*access{}
	var seen []db.UserNodeLink
	owners := map[int64]bool{}
	for _, l := range links {
		if l.UserID == caller.ID {
			continue
		}
		a, ok := byStorage[l.StorageID]
		if !ok {
			a = &access{}
			if st, err := store.GetStorage(ctx, l.StorageID); err == nil && st != nil {
				if set, err := resolver.LoadSet(ctx, caller, st); err == nil {
					a.st, a.set = st, set
				}
			}
			byStorage[l.StorageID] = a
		}
		if a.set == nil || !a.set.CanSee(l.Path) {
			continue
		}
		seen = append(seen, l)
		owners[l.UserID] = true
	}
	if len(seen) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(owners))
	for id := range owners {
		ids = append(ids, id)
	}
	names, err := store.GetUserDisplayNames(ctx, ids)
	if err != nil {
		slog.Warn("auth: the owners of own folders could not be named", slog.String("err", err.Error()))
		return nil
	}
	out := make(map[string]string, len(seen))
	for _, l := range seen {
		name := strings.TrimSpace(names[l.UserID])
		if name == "" {
			continue
		}
		out[byStorage[l.StorageID].st.Name+"://"+strings.Trim(l.Path, "/")] = name
	}
	return out
}
