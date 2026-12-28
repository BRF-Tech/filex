package handlers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"path"
	"strings"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// ── Who may hear about a folder, and may still ──────────────────────────
//
// A subscribe and a watch are decided here, and every one that stands is
// decided again while its socket is open: every wsMembersRecheckEvery, and at
// once for the people sent `access.changed`.
//
// ⚠ The account, its token and its tenant are read from their rows each time,
// never taken from the socket's context: that is the moment the socket opened,
// and in it a demoted administrator is one, a storage that went to another
// tenant is still here, and a deleted token stands.
//
// The cost is held down in three ways, because a busy install has thousands of
// open tabs:
//
//   - ONE goroutine asks for the whole process, one account at a time, so the
//     database never sees a burst, however many sockets there are;
//   - the sockets of one account (and one token) are asked about together: the
//     account, its tenant and the storages are read once for all of them;
//   - permissions are read once per storage, not per folder (acl.Set answers
//     every path of the storage from memory).
//
// So a round costs a handful of reads per account and storage in use, and
// another tab or another watched folder costs none.

// wsMembersRecheckEvery (nanoseconds) is the upper bound on how long an open
// socket goes on hearing about a folder that was taken away in a way nobody
// announced. The co-editing relay asks as often (coeditTouchEvery). Atomic so a
// test can shorten it.
var wsMembersRecheckEvery atomic.Int64

func init() { wsMembersRecheckEvery.Store(int64(15 * time.Second)) }

// keepMembers starts the process's one asker, unless it runs. It ends by
// itself once no socket is open. Call it after Hub.Connect.
func (h *WS) keepMembers() {
	h.membersMu.Lock()
	defer h.membersMu.Unlock()
	if h.membersKept || h.Store == nil {
		return
	}
	h.membersKept = true
	go h.holdMembers()
}

func (h *WS) holdMembers() {
	t := time.NewTicker(time.Duration(wsMembersRecheckEvery.Load()))
	defer t.Stop()
	for {
		select {
		case <-t.C:
			h.recheckMembers(false)
		case <-h.Hub.AccessNews():
			h.recheckMembers(true)
		}
		h.membersMu.Lock()
		if h.Hub.Connected() == 0 {
			h.membersKept = false
			h.membersMu.Unlock()
			return
		}
		h.membersMu.Unlock()
	}
}

// memberKey is whose question it is: the sockets with one key get the same
// answers.
type memberKey struct{ user, token int64 }

// recheckMembers asks once about everybody (told: about those sent
// `access.changed`) and tells the hub.
func (h *WS) recheckMembers(told bool) {
	byKey := map[memberKey][]realtime.Member{}
	for _, m := range h.Hub.Members(told) {
		k := memberKey{m.Client.UserID, m.Client.TokenID}
		byKey[k] = append(byKey[k], m)
	}
	for k, members := range byKey {
		if !told {
			// A round over many accounts takes a while, and somebody's folder
			// may be taken away during it: they do not wait for its end.
			select {
			case <-h.Hub.AccessNews():
				h.recheckMembers(true)
			default:
			}
		}
		h.recheckAccount(k, members)
	}
}

func (h *WS) recheckAccount(k memberKey, members []realtime.Member) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ask := h.askAs(ctx, k.user, k.token)
	for _, m := range members {
		verdicts := make([]realtime.Verdict, 0, len(m.Memberships))
		for _, ms := range m.Memberships {
			storageID, dir, reason := ask.folder(m.Client, ms.Path)
			if reason == "" && realtime.RoomKey(storageID, dir) != realtime.RoomKey(ms.StorageID, ms.Dir) {
				// The name is another storage's now.
				reason = "not_found"
			}
			verdicts = append(verdicts, realtime.Verdict{Membership: ms, Reason: reason})
		}
		// ⚠ A read that failed is not a verdict (holdAccount's rule): the
		// memberships stay as they are and the next round asks again.
		// Otherwise one hiccup of the database would silence every open
		// explorer at once.
		if ask.err != nil {
			slog.Debug("realtime: could not ask whether open sockets may still listen",
				slog.Int64("user_id", k.user), slog.String("cause", ask.err.Error()))
			return
		}
		h.Hub.Judge(m.Client, verdicts)
	}
}

// folderAsker answers which folder a path is and whether one account may hear
// about it, as things are now. What it read once it keeps, so it is made for
// one round (or one message) and thrown away.
type folderAsker struct {
	h        *WS
	ctx      context.Context
	refused  string // the account or its token fell: the answer to everything
	err      error  // the first read that failed; every answer after it is a refusal
	storages []*model.Storage
	listed   bool
	sets     map[int64]*acl.Set
}

// askAs reads the account and, when the connection came with one, its token.
func (h *WS) askAs(ctx context.Context, userID, tokenID int64) *folderAsker {
	a := &folderAsker{h: h, sets: map[int64]*acl.Set{}}
	store := &notingStore{Store: h.Store}
	u, err := store.GetUser(ctx, userID)
	switch {
	case store.err != nil:
		return a.failed(store.err)
	case err != nil || u == nil || auth.AccountBlock(ctx, store, u) != "":
		a.refused = "forbidden"
		return a
	}
	ctx = auth.WithUser(ctx, u)
	if tokenID != 0 {
		tok, err := h.Store.GetAPITokenByID(ctx, tokenID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return a.failed(err)
		}
		if err != nil || tok == nil || tok.UserID != u.ID || !tok.HasScope(auth.VerbRead) ||
			(tok.ExpiresAt != nil && !tok.ExpiresAt.After(time.Now())) {
			a.refused = "forbidden"
			return a
		}
		ctx = auth.WithToken(ctx, tok)
	}
	// Gated on the mode because ScopeForUser fails closed: see Handle.
	if h.MultiTenant {
		ctx = tenant.WithScope(ctx, auth.ScopeForUser(ctx, store, u))
	}
	if store.err != nil {
		return a.failed(store.err)
	}
	a.ctx = ctx
	return a
}

func (a *folderAsker) failed(err error) *folderAsker {
	a.err = err
	a.refused = "forbidden"
	return a
}

// folder resolves the requested folder, applies the connection's confinement
// and the token's own, and checks RBAC ≥viewer. A non-empty reason
// ("not_found" / "forbidden") means refused.
//
// ⚠ One function on purpose, for a room (subscribe), a recursive watch and
// every later look at either: two copies of this check would drift the way the
// ticketed and cookie doors once did (see the tenant note in Handle).
func (a *folderAsker) folder(client *realtime.Client, rawPath string) (storageID int64, cleanDir, reason string) {
	if a.refused != "" {
		return 0, "", a.refused
	}
	// Confined (embedded) clients may spell a folder two ways. The webcomponent
	// itself is confine-AWARE — the backend returns storage-absolute dirnames
	// under X-Filex-Root, so it subscribes with the ABSOLUTE path
	// ("s3-test://projeler/5"): use it as-is so the room matches what mutation
	// handlers emit. Hand-rolled integrators may instead send a confine-RELATIVE
	// path ("s3-test://" for their root): only a path that does NOT already fall
	// inside the confine gets ConfineRel prepended. (v0.1.78 prepended
	// unconditionally, which shoved absolute subscribes into a doubled
	// "projeler/5/projeler/5" room — presence looked fine between embedded
	// viewers, but real changes never arrived and native viewers were invisible.)
	// Frames still echo the client's own path (Hub stamps c.path).
	resolvePath := rawPath
	if client.Confined && client.ConfineRel != "" {
		if pathHasDotDot(rawPath) {
			return 0, "", "forbidden"
		}
		_, rel := splitAdapterPath(rawPath)
		rel = strings.Trim(path.Clean("/"+rel), "/")
		if rel != client.ConfineRel && !strings.HasPrefix(rel, client.ConfineRel+"/") {
			resolvePath = client.ConfineAdapter + "://" + path.Join(client.ConfineRel, rel)
		}
	}

	st, rel := a.storage(resolvePath)
	if st == nil || pathHasDotDot(rel) {
		return 0, "", "not_found"
	}
	cleanDir = normalizeDBPath(rel)
	// Confinement: a confined (embedded) client may only listen within its
	// ticket's root — a hard boundary on top of RBAC — and a token only within
	// the folder it is held to NOW, which may be narrower than the one the
	// connection opened with.
	if !client.AllowsPath(st.Name, strings.Trim(cleanDir, "/")) {
		return 0, "", "forbidden"
	}
	if root, ok := confine.RootFromToken(a.ctx); ok && !root.Within(st.Name, strings.Trim(cleanDir, "/")) {
		return 0, "", "forbidden"
	}
	// RBAC: viewing a folder's live feed requires ≥viewer on it. A nil resolver
	// (ACL unwired, e.g. tests) allows. This is the security boundary — a user
	// can only listen to folders they may read.
	if a.h.ACL != nil {
		set := a.set(st)
		if set == nil || set.Effective(rel) < acl.LevelViewer {
			return 0, "", "forbidden"
		}
	}
	return st.ID, cleanDir, ""
}

// storage finds the storage "<adapter>://<dir>" is on (a bare dir is on the
// first one). It does NOT require the folder to be indexed: an empty or
// uncached folder still has a room.
func (a *folderAsker) storage(rawPath string) (st *model.Storage, rel string) {
	adapter, rel := splitAdapterPath(rawPath)
	if !a.listed {
		a.listed = true
		list, err := a.h.Store.ListEnabledStorages(a.ctx)
		if err != nil {
			a.failed(err)
			return nil, rel
		}
		a.storages = list
	}
	for _, s := range a.storages {
		if adapter == "" || s.Name == adapter {
			return s, rel
		}
	}
	return nil, rel
}

// set is the account's permissions on one storage, read once; nil when they
// could not be.
func (a *folderAsker) set(st *model.Storage) *acl.Set {
	set, known := a.sets[st.ID]
	if !known {
		s, err := a.h.ACL.LoadSet(a.ctx, auth.UserFrom(a.ctx), st)
		if err != nil {
			a.failed(err)
			return nil
		}
		set = s
		a.sets[st.ID] = s
	}
	return set
}

// notingStore notes a failed read that the account gates and the tenant scope
// answer with a guess (a tenant that cannot be read is no block, and is a scope
// that sees nothing). A row that is not there is an answer, not a failure. It
// reads a tenant once: the gate and the scope both ask for it.
type notingStore struct {
	db.Store
	err       error
	providers map[int64]*model.Provider
}

func (s *notingStore) note(err error) {
	if err != nil && s.err == nil && !errors.Is(err, sql.ErrNoRows) {
		s.err = err
	}
}

func (s *notingStore) GetUser(ctx context.Context, id int64) (*model.User, error) {
	u, err := s.Store.GetUser(ctx, id)
	s.note(err)
	return u, err
}

func (s *notingStore) GetProvider(ctx context.Context, id int64) (*model.Provider, error) {
	if p := s.providers[id]; p != nil {
		return p, nil
	}
	p, err := s.Store.GetProvider(ctx, id)
	s.note(err)
	if err == nil && p != nil {
		if s.providers == nil {
			s.providers = map[int64]*model.Provider{}
		}
		s.providers[id] = p
	}
	return p, err
}

func (s *notingStore) ListProviderStorageIDs(ctx context.Context, id int64) ([]int64, error) {
	ids, err := s.Store.ListProviderStorageIDs(ctx, id)
	s.note(err)
	return ids, err
}
