package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/importer"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/secretbox"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/webdav"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Imports is "bring my files from another cloud" (package importer has the
// design; imports_run.go is what a run does):
//
//	GET    /api/files/imports                         → {enabled, can_store, sources, imports}
//	POST   /api/files/imports/connect {url}           → 201 {sign_in, url, login_url}
//	POST   /api/files/imports/connect/{key}           → {pending} or {source}
//	POST   /api/files/imports/sources {url, login, password} → 201 {source}
//	GET    /api/files/imports/sources/{id}/folders?in=       → {in, folders, files, bytes}
//	POST   /api/files/imports/sources/{id}/disconnect → {source}
//	POST   /api/files/imports {source_id, source_folder, dest, conflict, keep} → 201 {import, op}
//	GET    /api/files/imports/{id}                    → {import}
//	POST   /api/files/imports/{id}/run                → {import}
//	GET    /api/files/imports/{id}/problems?state=&after=    → {problems, next}
//	DELETE /api/files/imports/{id}                    → 204
//
// A source and an import are one person's: anybody else's is answered like
// one that does not exist. An app token has no person (RequirePersonalCaller)
// and a caller confined to a folder is refused: the credential reaches a
// whole account elsewhere, which a key made for one folder must not list.
// A run is cancelled the way every operation is (/api/files/ops/{id}/cancel).
type Imports struct {
	ops      *aiOps
	queue    *ops.Service
	box      *secretbox.Box
	switches *importer.Switches
	// MultiTenant: a run works in its person's tenant.
	MultiTenant bool

	mu      sync.Mutex
	signIns map[string]*importSignIn

	// How often one person has filex ask another server: signing in, and
	// looking through its folders. Every one of these is a request to an
	// address of their choosing.
	signInsAsked, foldersAsked *ipLimiter

	startMu sync.Mutex // one start at a time: "is one running" and the new row
	spentMu sync.Mutex // one change of a source's spent credentials at a time
}

// importSignIn is a sign-in somebody has begun. It is kept in memory: it
// lives as long as Nextcloud's own (20 minutes), and one lost to a restart is
// begun again.
type importSignIn struct {
	userID int64
	flow   *importer.SignIn
	until  time.Time

	mu     sync.Mutex // the server hands the password out once
	source int64      // what came of it
}

const (
	importSignInLife = 20 * time.Minute
	// importSignInsEach is how many one person has open; the oldest goes.
	importSignInsEach = 5
	// importSecretLife: a credential nothing has used for this long is let go.
	// A run uses one when it begins and when it ends.
	importSecretLife = 30 * 24 * time.Hour
	// importSpentEach is how many replaced credentials wait for one run.
	importSpentEach = 8
	importProblems  = 200
	// The limits' windows (Imports.signInsAsked).
	importSignInsWithin = 10 * time.Minute
	importFoldersWithin = time.Minute
)

// NewImports builds the surface. box seals the credentials: without
// FILEX_SECRET_KEY no source is connected.
func NewImports(store db.Store, resolver func(int64) (storage.Driver, error), queue *ops.Service, box *secretbox.Box, sw *importer.Switches) *Imports {
	core := newAIOps(store, resolver, nil, "")
	core.origin = writehook.OriginImport
	return &Imports{ops: core, queue: queue, box: box, switches: sw, signIns: map[string]*importSignIn{},
		signInsAsked: newIPLimiter(20, importSignInsWithin), foldersAsked: newIPLimiter(120, importFoldersWithin)}
}

// AttachACL wires the permission resolver.
func (h *Imports) AttachACL(r *acl.Resolver) { h.ops.acl = r }

// AttachE2EPolicy wires who may encrypt (e2e_policy_gate.go).
func (h *Imports) AttachE2EPolicy(s *e2epolicy.Service) { h.ops.e2e = s }

// AttachThumbs wires the thumbnail pipeline.
func (h *Imports) AttachThumbs(p *thumb.Pipeline) { h.ops.thumbs = p }

// AttachSearchIndex wires the search index.
func (h *Imports) AttachSearchIndex(idx *search.Index) { h.ops.attachSearchIndex(idx) }

// importSourceView is a source as the surface answers it. The credential is
// never in it, only whether there is one.
type importSourceView struct {
	*model.ImportSource
	Connected bool `json:"connected"`
}

func viewImportSource(s *model.ImportSource) importSourceView {
	return importSourceView{ImportSource: s, Connected: s.Secret != ""}
}

// importView is an import as the surface answers it.
type importView struct {
	*model.ImportJob
	// Dest is the destination as the explorer spells it, "" when its storage
	// is gone.
	Dest string `json:"dest"`
	// Running: a run is waiting for its turn or under way.
	Running bool `json:"running"`
	// Message is why the last run stopped, in the reader's language.
	Message string `json:"message,omitempty"`
}

func (h *Imports) view(r *http.Request, j *model.ImportJob, src *model.ImportSource) importView {
	v := importView{ImportJob: j, Running: importActive(j.Status)}
	if st, err := h.ops.store.GetStorage(r.Context(), j.StorageID); err == nil && st != nil &&
		db.StampStands(r.Context(), h.ops.store, j.TenantID, j.StorageID) {
		v.Dest = joinAdapterPath(st.Name, j.DestPath)
	}
	if j.ErrorCode != "" {
		var params apierr.Params
		if j.ErrorCode == ops.HeldCode {
			params = apierr.Params{"count": strconv.Itoa(ops.MaxUncleanStops)}
		} else if src != nil {
			params = importer.Host(src.URL)
		}
		v.Message = apierr.Text(langOf(r), j.ErrorCode, params)
	}
	return v
}

func importActive(status string) bool {
	return status == ops.StatusPending || status == ops.StatusRunning || status == ops.StatusCancelling
}

// Offered: the explorer shows the import to this caller - a person, on the
// whole of what they can see, with a write among what their key may do.
func (h *Imports) Offered(ctx context.Context) bool {
	tok := auth.TokenFrom(ctx)
	if auth.UserFrom(ctx) == nil || tok.IsApp() || !h.switches.Enabled() {
		return false
	}
	_, confined := callerRoot(ctx)
	return !confined
}

// person is the caller, with the surface open to them; nil once refused.
func (h *Imports) person(w http.ResponseWriter, r *http.Request) *model.User {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeError(w, r, http.StatusUnauthorized, "unauthorized", nil)
		return nil
	}
	if _, confined := callerRoot(r.Context()); confined {
		refuseOutsideRoot(w, r)
		return nil
	}
	return u
}

// personMayImport is person for whatever talks to a source: also asks that imports are on.
func (h *Imports) personMayImport(w http.ResponseWriter, r *http.Request) *model.User {
	u := h.person(w, r)
	if u != nil && !h.switches.Enabled() {
		writeError(w, r, http.StatusForbidden, "import_disabled", nil)
		return nil
	}
	return u
}

// writeImportRefusal answers why a source could not be reached or signed in
// to. ⚠ Never 401 or 502: the first signs a client out of filex, the second
// is replaced by a proxy's own page.
func writeImportRefusal(w http.ResponseWriter, r *http.Request, address string, err error) {
	ref := importer.Classify(err)
	if ref == nil {
		if r.Context().Err() != nil {
			return
		}
		writeInternal(w, r, "import", err)
		return
	}
	params := apierr.Params{}
	maps.Copy(params, importer.Host(address))
	maps.Copy(params, ref.Params)
	status := http.StatusUnprocessableEntity
	switch ref.Code {
	case importer.CodeBadAddress, importer.CodePlainHTTP, importer.CodePrivate:
		status = http.StatusBadRequest
	case importer.CodeFlowGone:
		status = http.StatusGone
	}
	if ref.Err != nil {
		slog.Info("import: a source was refused", slog.String("code", ref.Code), slog.String("why", errKind(ref.Err)))
	}
	writeError(w, r, status, ref.Code, params)
}

// List serves GET /api/files/imports.
func (h *Imports) List(w http.ResponseWriter, r *http.Request) {
	u := h.person(w, r)
	if u == nil {
		return
	}
	sources, err := h.ops.store.ListImportSources(r.Context(), u.ID)
	if err != nil {
		writeInternal(w, r, "list import sources", err)
		return
	}
	jobs, err := h.ops.store.ListImportJobs(r.Context(), u.ID)
	if err != nil {
		writeInternal(w, r, "list imports", err)
		return
	}
	byID := map[int64]*model.ImportSource{}
	outSources := make([]importSourceView, 0, len(sources))
	for _, s := range sources {
		byID[s.ID] = s
		outSources = append(outSources, viewImportSource(s))
	}
	outJobs := make([]importView, 0, len(jobs))
	for _, j := range jobs {
		h.settleStatus(r.Context(), j)
		outJobs = append(outJobs, h.view(r, j, byID[j.SourceID]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":   h.switches.Enabled(),
		"can_store": h.box.Enabled(),
		"sources":   outSources,
		"imports":   outJobs,
	})
}

// settleStatus reads the operation behind an import that says it is running:
// a server that stopped between the operation's last write and the import's
// left it saying so.
func (h *Imports) settleStatus(ctx context.Context, j *model.ImportJob) {
	if !importActive(j.Status) || h.queue == nil {
		return
	}
	op, err := h.queue.Get(ctx, j.OpID)
	switch {
	case err == nil && importActive(op.Status):
		j.Status = op.Status
		// The import's own counts go on with the files it comes to; how many
		// there are is known, and in the operation, before the first of them.
		j.Counts.Found = max(j.Counts.Found, int64(op.Total))
	case err == nil:
		_ = h.ops.store.EndImportRun(ctx, j.OpID, op.Status, op.ErrorCode)
		j.Status, j.ErrorCode = op.Status, op.ErrorCode
	case errors.Is(err, sql.ErrNoRows):
		_ = h.ops.store.EndImportRun(ctx, j.OpID, ops.StatusCancelled, "")
		j.Status = ops.StatusCancelled
	}
}

// importDecoder reads a request's JSON body, bounded. Each handler decodes it where
// it can be seen: confine_keys_test.go reads the keys off the Decode call.
func importDecoder(w http.ResponseWriter, r *http.Request) *json.Decoder {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
}

// mayStore asks that a credential can be sealed.
func (h *Imports) mayStore(w http.ResponseWriter, r *http.Request) bool {
	if h.box.Enabled() {
		return true
	}
	writeError(w, r, http.StatusConflict, "import_no_secret_key", nil)
	return false
}

// mayAsk counts one more request to the other server against the person's
// limit l, and answers 429 when they are at it.
func (h *Imports) mayAsk(w http.ResponseWriter, r *http.Request, l *ipLimiter, within time.Duration, userID int64) bool {
	if l.allowN("u"+strconv.FormatInt(userID, 10), 1) {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(within.Seconds())))
	writeError(w, r, http.StatusTooManyRequests, "import_rate_limited", nil)
	return false
}

// Connect serves POST /api/files/imports/connect: the sign-in at the person's
// own server begins, and they are told where to go.
func (h *Imports) Connect(w http.ResponseWriter, r *http.Request) {
	u := h.personMayImport(w, r)
	if u == nil || !h.mayStore(w, r) {
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := importDecoder(w, r).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	rules := h.switches.Rules()
	base, err := importer.NormalizeAddress(req.URL, rules)
	if err != nil {
		writeImportRefusal(w, r, req.URL, err)
		return
	}
	if !h.mayAsk(w, r, h.signInsAsked, importSignInsWithin, u.ID) {
		return
	}
	flow, err := importer.StartSignIn(r.Context(), base, rules)
	if err != nil {
		writeImportRefusal(w, r, base, err)
		return
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		writeInternal(w, r, "import sign-in", err)
		return
	}
	key := base64.RawURLEncoding.EncodeToString(raw[:])
	h.keepSignIn(key, &importSignIn{userID: u.ID, flow: flow, until: time.Now().Add(importSignInLife)})
	writeJSON(w, http.StatusCreated, map[string]any{"sign_in": key, "url": base, "login_url": flow.LoginURL})
}

func (h *Imports) keepSignIn(key string, in *importSignIn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var mine []string
	for k, s := range h.signIns {
		switch {
		case time.Now().After(s.until):
			delete(h.signIns, k)
		case s.userID == in.userID:
			mine = append(mine, k)
		}
	}
	sort.Slice(mine, func(a, b int) bool { return h.signIns[mine[a]].until.Before(h.signIns[mine[b]].until) })
	for len(mine) >= importSignInsEach {
		delete(h.signIns, mine[0])
		mine = mine[1:]
	}
	h.signIns[key] = in
}

func (h *Imports) signIn(key string, userID int64) *importSignIn {
	h.mu.Lock()
	defer h.mu.Unlock()
	in := h.signIns[key]
	if in == nil || in.userID != userID || time.Now().After(in.until) {
		return nil
	}
	return in
}

// Poll serves POST /api/files/imports/connect/{key}: whether the person has
// allowed filex at their server yet.
func (h *Imports) Poll(w http.ResponseWriter, r *http.Request) {
	u := h.personMayImport(w, r)
	if u == nil {
		return
	}
	in := h.signIn(chi.URLParam(r, "key"), u.ID)
	if in == nil {
		writeError(w, r, http.StatusGone, importer.CodeFlowGone, nil)
		return
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.source == 0 {
		if !h.mayAsk(w, r, h.foldersAsked, importFoldersWithin, u.ID) {
			return
		}
		// ⚠ Not on the request's own context: the server hands the password
		// out once, and a browser that lets go while it does would lose it.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 45*time.Second)
		defer cancel()
		acct, err := in.flow.Poll(ctx, h.switches.Rules())
		if err != nil {
			writeImportRefusal(w, r, in.flow.URL, err)
			return
		}
		if acct == nil {
			writeJSON(w, http.StatusOK, map[string]any{"pending": true})
			return
		}
		src, err := h.keepAccount(ctx, u.ID, acct)
		if err != nil {
			writeInternal(w, r, "keep an import source", err)
			return
		}
		in.source = src.ID
	}
	src, err := h.ops.store.GetImportSource(r.Context(), in.source)
	if err != nil {
		writeError(w, r, http.StatusGone, importer.CodeFlowGone, nil)
		return
	}
	auth.SetAuditAction(r.Context(), "import_source.connect", "import_source")
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(src.ID, 10), src.URL)
	writeJSON(w, http.StatusOK, map[string]any{"pending": false, "source": viewImportSource(src)})
}

// ConnectPassword serves POST /api/files/imports/sources: an app password the
// person made themselves, for a server the sign-in cannot reach them at.
func (h *Imports) ConnectPassword(w http.ResponseWriter, r *http.Request) {
	u := h.personMayImport(w, r)
	if u == nil || !h.mayStore(w, r) {
		return
	}
	var req struct {
		URL      string `json:"url"`
		Login    string `json:"login"`
		Password string `json:"password"`
	}
	if err := importDecoder(w, r).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	req.Login = strings.TrimSpace(req.Login)
	if req.Login == "" || req.Password == "" || strings.Contains(req.Login, ":") {
		writeError(w, r, http.StatusUnprocessableEntity, importer.CodeLoginRefused, importer.Host(req.URL))
		return
	}
	rules := h.switches.Rules()
	base, err := importer.NormalizeAddress(req.URL, rules)
	if err != nil {
		writeImportRefusal(w, r, req.URL, err)
		return
	}
	if !h.mayAsk(w, r, h.signInsAsked, importSignInsWithin, u.ID) {
		return
	}
	acct, err := importer.SignInWithPassword(r.Context(), base, req.Login, req.Password, rules)
	if err != nil {
		writeImportRefusal(w, r, base, err)
		return
	}
	src, err := h.keepAccount(r.Context(), u.ID, acct)
	if err != nil {
		writeInternal(w, r, "keep an import source", err)
		return
	}
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(src.ID, 10), src.URL)
	writeJSON(w, http.StatusCreated, map[string]any{"source": viewImportSource(src)})
}

func importSecretAAD(id int64) string { return "import_sources.secret:" + strconv.FormatInt(id, 10) }

// keepAccount writes a signed-in account as a source, its credential sealed.
func (h *Imports) keepAccount(ctx context.Context, userID int64, a *importer.Account) (*model.ImportSource, error) {
	store := h.ops.store
	// The credential a renewed connection replaces, when filex had it made.
	var old *model.ImportSource
	if rows, err := store.ListImportSources(ctx, userID); err == nil {
		for _, s := range rows {
			if s.Provider == model.ProviderNextcloud && s.URL == a.URL && s.Account == a.Account && s.Minted && s.Secret != "" {
				old = s
			}
		}
	}
	src, err := store.SaveImportSource(ctx, &model.ImportSource{
		UserID: userID, Provider: model.ProviderNextcloud, URL: a.URL, Login: a.Login, Account: a.Account, Minted: a.Minted,
	})
	if err != nil {
		return nil, err
	}
	sealed, err := h.box.SealFor(a.Secret, importSecretAAD(src.ID))
	if err != nil {
		return nil, err
	}
	if err := store.SetImportSecret(ctx, src.ID, sealed); err != nil {
		return nil, err
	}
	if old != nil {
		h.replaced(ctx, old, a.Secret)
	}
	return store.GetImportSource(ctx, src.ID)
}

// importSpent is a credential filex had made and no longer signs in with.
type importSpent struct {
	Login  string `json:"login"`
	Secret string `json:"secret"`
}

func importSpentAAD(id int64) string { return "import_sources.spent:" + strconv.FormatInt(id, 10) }

func (h *Imports) spentOf(src *model.ImportSource) []importSpent {
	if src.Spent == "" {
		return nil
	}
	var out []importSpent
	raw, err := h.box.OpenFor(src.Spent, importSpentAAD(src.ID))
	if err == nil {
		err = json.Unmarshal([]byte(raw), &out)
	}
	if err != nil {
		slog.Warn("import: read the credentials to take back", slog.Int64("source", src.ID), slog.String("why", errKind(err)))
	}
	return out
}

// replaced lets go of old's credential, which now is another one in its
// source's place. ⚠ Not while a run still reads with it: it is written down,
// and taken back when the run has ended.
func (h *Imports) replaced(ctx context.Context, old *model.ImportSource, now string) {
	secret, err := h.secretOf(old)
	if err != nil || secret == now {
		return
	}
	if over, err := h.keepSpent(ctx, old.ID, importSpent{Login: old.Login, Secret: secret}); err != nil {
		slog.Warn("import: keep a credential to take back", slog.Int64("source", old.ID), slog.String("err", err.Error()))
	} else if over != nil {
		h.revokeAs(ctx, old, *over)
	}
	h.revokeSpent(ctx, old.ID)
}

// keepSpent writes one down. over is one there is no more room for: the run
// under way began with the first of them.
func (h *Imports) keepSpent(ctx context.Context, id int64, one importSpent) (over *importSpent, err error) {
	h.spentMu.Lock()
	defer h.spentMu.Unlock()
	src, err := h.ops.store.GetImportSource(ctx, id)
	if err != nil {
		return nil, err
	}
	list := append(h.spentOf(src), one)
	if len(list) > importSpentEach {
		over = &importSpent{Login: list[1].Login, Secret: list[1].Secret}
		list = append(list[:1], list[2:]...)
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	sealed, err := h.box.SealFor(string(raw), importSpentAAD(id))
	if err != nil {
		return nil, err
	}
	return over, h.ops.store.SetImportSpent(ctx, id, sealed)
}

// revokeSpent takes the source's replaced credentials back, unless a run may
// still be reading with one: then whoever ends it asks again.
func (h *Imports) revokeSpent(ctx context.Context, id int64) {
	ctx = context.WithoutCancel(ctx)
	h.spentMu.Lock()
	src, err := h.ops.store.GetImportSource(ctx, id)
	if err != nil || src.Spent == "" || h.sourceBusy(ctx, src) {
		h.spentMu.Unlock()
		return
	}
	err = h.ops.store.SetImportSpent(ctx, id, "")
	h.spentMu.Unlock()
	if err != nil {
		slog.Warn("import: delete replaced credentials", slog.Int64("source", id), slog.String("err", err.Error()))
		return
	}
	for _, one := range h.spentOf(src) {
		h.revokeAs(ctx, src, one)
	}
}

// secretOf unseals a source's credential, a refusal when there is none left.
func (h *Imports) secretOf(src *model.ImportSource) (string, error) {
	signedOut := func(err error) error { return &importer.Refusal{Code: "import_signed_out", Err: err} }
	if src.Secret == "" {
		return "", signedOut(nil)
	}
	secret, err := h.box.OpenFor(src.Secret, importSecretAAD(src.ID))
	if err != nil {
		return "", signedOut(err) // another FILEX_SECRET_KEY: signing in again is what helps
	}
	return secret, nil
}

// open opens the files of a source.
func (h *Imports) open(ctx context.Context, src *model.ImportSource) (importer.Source, error) {
	secret, err := h.secretOf(src)
	if err != nil {
		return nil, err
	}
	return importer.Open(ctx, src, secret, h.switches.Rules())
}

// revoke takes back, at its server, a credential made for filex.
func (h *Imports) revoke(ctx context.Context, src *model.ImportSource) {
	if !src.Minted {
		return // the person's own: theirs to delete
	}
	if secret, err := h.secretOf(src); err == nil {
		h.revokeAs(ctx, src, importSpent{Login: src.Login, Secret: secret})
	}
}

// revokeAs takes back one credential filex had made at src's server.
func (h *Imports) revokeAs(ctx context.Context, src *model.ImportSource, one importSpent) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	at := *src
	at.Login, at.Minted = one.Login, true
	if err := importer.Revoke(ctx, &at, one.Secret, h.switches.Rules()); err != nil {
		slog.Info("import: an app password was not taken back at its server", slog.Int64("source", src.ID), slog.String("why", errKind(err)))
	}
}

// forget deletes a source's credential here, and at its server when it was
// made for filex. Here first: a server that does not answer keeps nothing.
func (h *Imports) forget(ctx context.Context, src *model.ImportSource) {
	if err := h.ops.store.SetImportSecret(context.WithoutCancel(ctx), src.ID, ""); err != nil {
		slog.Warn("import: delete a credential", slog.Int64("source", src.ID), slog.String("err", err.Error()))
		return
	}
	h.revoke(ctx, src)
	h.revokeSpent(ctx, src.ID)
}

// AccountGoes reads the app passwords filex had made for userID, before the
// account and everything it owns is deleted. The answered func takes them back
// at their servers: called once the account is gone, it does not wait.
func (h *Imports) AccountGoes(ctx context.Context, userID int64) (gone func()) {
	if h == nil {
		return func() {}
	}
	rows, err := h.ops.store.ListImportSources(ctx, userID)
	if err != nil {
		slog.Warn("import: the connections of an account being deleted", slog.Int64("user", userID), slog.String("err", err.Error()))
	}
	ctx = context.WithoutCancel(ctx)
	return func() {
		for _, src := range rows {
			if src.Minted && src.Secret != "" {
				go h.revoke(ctx, src)
			}
			for _, one := range h.spentOf(src) {
				go h.revokeAs(ctx, src, one)
			}
		}
	}
}

// Sweep implements ops.Importer: credentials nothing has used for a month go,
// and the replaced ones a server that stopped had no time to take back.
func (h *Imports) Sweep(ctx context.Context) {
	if rows, err := h.ops.store.SpentImportSources(ctx); err != nil {
		slog.Warn("import: look for replaced credentials", slog.String("err", err.Error()))
	} else {
		for _, src := range rows {
			h.revokeSpent(ctx, src.ID)
		}
	}
	rows, err := h.ops.store.StaleImportSources(ctx, time.Now().Add(-importSecretLife))
	if err != nil {
		slog.Warn("import: look for unused credentials", slog.String("err", err.Error()))
		return
	}
	for _, src := range rows {
		if !h.sourceBusy(ctx, src) {
			h.forget(ctx, src)
		}
	}
}

// sourceBusy: one of the source's imports is waiting or under way.
func (h *Imports) sourceBusy(ctx context.Context, src *model.ImportSource) bool {
	jobs, err := h.ops.store.ListImportJobs(ctx, src.UserID)
	if err != nil {
		return true
	}
	for _, j := range jobs {
		if j.SourceID == src.ID {
			h.settleStatus(ctx, j)
			if importActive(j.Status) {
				return true
			}
		}
	}
	return false
}

// ownSource reads the caller's source, or answers 404: somebody else's is
// answered like one that does not exist.
func (h *Imports) ownSource(w http.ResponseWriter, r *http.Request, id, userID int64) *model.ImportSource {
	src, err := h.ops.store.GetImportSource(r.Context(), id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeInternal(w, r, "read an import source", err)
		return nil
	}
	if err != nil || src.UserID != userID {
		writeError(w, r, http.StatusNotFound, "import_source_not_found", nil)
		return nil
	}
	return src
}

func importID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id
}

// ownImport reads the caller's import {id}, or answers 404.
func (h *Imports) ownImport(w http.ResponseWriter, r *http.Request, userID int64) *model.ImportJob {
	j, err := h.ops.store.GetImportJob(r.Context(), importID(r))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeInternal(w, r, "read an import", err)
		return nil
	}
	if err != nil || j.UserID != userID {
		writeError(w, r, http.StatusNotFound, "import_not_found", nil)
		return nil
	}
	h.settleStatus(r.Context(), j)
	return j
}

// cleanImportFolder reads a folder of the source as sent: slashes only, no
// step up.
func cleanImportFolder(p string) string { return strings.Trim(path.Clean("/"+p), "/") }

// Folders serves GET /api/files/imports/sources/{id}/folders: the folders in
// one folder of the source, for the picker.
func (h *Imports) Folders(w http.ResponseWriter, r *http.Request) {
	u := h.personMayImport(w, r)
	if u == nil {
		return
	}
	src := h.ownSource(w, r, importID(r), u.ID)
	if src == nil || !h.mayAsk(w, r, h.foldersAsked, importFoldersWithin, u.ID) {
		return
	}
	in := cleanImportFolder(r.URL.Query().Get("in"))
	drv, err := h.open(r.Context(), src)
	if err != nil {
		writeImportRefusal(w, r, src.URL, err)
		return
	}
	defer drv.CloseIdle()
	objs, err := drv.List(r.Context(), in)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "import_folder_gone", nil)
		return
	case errors.Is(err, webdav.ErrAnswerTooLarge):
		writeImportRefusal(w, r, src.URL, tooManyEntries())
		return
	case err != nil:
		if importer.Classify(err) == nil && r.Context().Err() == nil {
			slog.Info("import: list a folder", slog.Int64("source", src.ID), slog.String("why", errKind(err)))
			writeError(w, r, http.StatusUnprocessableEntity, "import_folder_unreadable", nil)
			return
		}
		writeImportRefusal(w, r, src.URL, err)
		return
	}
	type folder struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	folders, files, bytes := []folder{}, 0, int64(0)
	for _, o := range objs {
		if o.Kind == storage.KindDirectory {
			folders = append(folders, folder{Name: o.Name, Path: strings.TrimPrefix(in+"/"+o.Name, "/")})
		} else {
			files++
			bytes += o.Size
		}
	}
	sort.Slice(folders, func(a, b int) bool {
		return strings.ToLower(folders[a].Name) < strings.ToLower(folders[b].Name)
	})
	writeJSON(w, http.StatusOK, map[string]any{"in": in, "folders": folders, "files": files, "bytes": bytes})
}

// Disconnect serves POST /api/files/imports/sources/{id}/disconnect: the
// credential is deleted, here and at the server when it was made for filex.
// Allowed while imports are switched off: letting go of a credential always
// is.
func (h *Imports) Disconnect(w http.ResponseWriter, r *http.Request) {
	u := h.person(w, r)
	if u == nil {
		return
	}
	src := h.ownSource(w, r, importID(r), u.ID)
	if src == nil {
		return
	}
	if h.sourceBusy(r.Context(), src) {
		writeError(w, r, http.StatusConflict, "import_running", nil)
		return
	}
	if src.Secret != "" {
		h.forget(r.Context(), src)
	}
	now, err := h.ops.store.GetImportSource(r.Context(), src.ID)
	if err != nil || now.Secret != "" {
		writeInternal(w, r, "disconnect an import source", errors.Join(err, errors.New("the credential is still there")))
		return
	}
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(src.ID, 10), src.URL)
	writeJSON(w, http.StatusOK, map[string]any{"source": viewImportSource(now)})
}

// Create serves POST /api/files/imports: the import begins. The same source
// folder into the same destination again is the same import, run again.
func (h *Imports) Create(w http.ResponseWriter, r *http.Request) {
	u := h.personMayImport(w, r)
	if u == nil {
		return
	}
	var req struct {
		SourceID     int64  `json:"source_id"`
		SourceFolder string `json:"source_folder"`
		Dest         string `json:"dest"`
		Conflict     string `json:"conflict"`
		Keep         bool   `json:"keep"`
	}
	if err := importDecoder(w, r).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	if req.Conflict == "" {
		req.Conflict = model.ImportConflictSkip
	}
	if !model.ValidImportConflict(req.Conflict) {
		writeError(w, r, http.StatusBadRequest, "import_conflict_invalid", nil)
		return
	}
	src := h.ownSource(w, r, req.SourceID, u.ID)
	if src == nil {
		return
	}
	h.start(w, r, u, src, req.Dest, http.StatusCreated, func(ctx context.Context, st *model.Storage, rel string) (*model.ImportJob, error) {
		stamp, err := db.StorageStamp(ctx, h.ops.store, st.ID)
		if err != nil {
			return nil, err
		}
		if err := h.ops.store.SetImportKeep(ctx, src.ID, req.Keep); err != nil {
			return nil, err
		}
		return h.ops.store.SaveImportJob(ctx, &model.ImportJob{
			UserID: u.ID, SourceID: src.ID, SourcePath: cleanImportFolder(req.SourceFolder),
			StorageID: st.ID, DestPath: rel, TenantID: stamp, Conflict: req.Conflict,
		})
	})
}

// RunAgain serves POST /api/files/imports/{id}/run: what is new or changed
// at the source since, and what could not be brought before.
func (h *Imports) RunAgain(w http.ResponseWriter, r *http.Request) {
	u := h.personMayImport(w, r)
	if u == nil {
		return
	}
	j := h.ownImport(w, r, u.ID)
	if j == nil {
		return
	}
	src := h.ownSource(w, r, j.SourceID, u.ID)
	if src == nil {
		return
	}
	dest := h.view(r, j, src).Dest
	if dest == "" {
		writeError(w, r, http.StatusConflict, "import_destination_gone", nil)
		return
	}
	h.start(w, r, u, src, dest, http.StatusOK, func(context.Context, *model.Storage, string) (*model.ImportJob, error) { return j, nil })
}

// start is the one door a run begins at: the source opens, the destination is
// one the person may write to, and nothing of theirs is running.
func (h *Imports) start(w http.ResponseWriter, r *http.Request, u *model.User, src *model.ImportSource, dest string, status int,
	job func(context.Context, *model.Storage, string) (*model.ImportJob, error)) {
	ctx := r.Context()
	if _, err := h.secretOf(src); err != nil {
		writeError(w, r, http.StatusConflict, "import_signed_out", importer.Host(src.URL))
		return
	}
	h.startMu.Lock()
	defer h.startMu.Unlock()
	jobs, err := h.ops.store.ListImportJobs(ctx, u.ID)
	if err != nil {
		writeInternal(w, r, "list imports", err)
		return
	}
	for _, j := range jobs {
		h.settleStatus(ctx, j)
		if importActive(j.Status) {
			writeError(w, r, http.StatusConflict, "import_running", nil)
			return
		}
	}
	st, rel, ok := h.destination(w, r, dest)
	if !ok {
		return
	}
	j, err := job(ctx, st, rel)
	if err != nil {
		writeInternal(w, r, "write an import", err)
		return
	}
	op, err := h.queue.SubmitImport(ctx, importLabel(src), st.ID, rel, func(opID int64) error {
		return h.ops.store.StartImportRun(ctx, j.ID, opID, ops.StatusPending)
	})
	if err != nil {
		writeInternal(w, r, "queue an import", err)
		return
	}
	j, err = h.ops.store.GetImportJob(ctx, j.ID)
	if err != nil {
		writeInternal(w, r, "read an import", err)
		return
	}
	auth.SetAuditTarget(ctx, strconv.FormatInt(j.ID, 10), importLabel(src)+" -> "+joinAdapterPath(st.Name, rel))
	writeJSON(w, status, map[string]any{"import": h.view(r, j, src), "op": op})
}

// importLabel is what the operation's row calls the source: the product, not
// the address or the account.
func importLabel(src *model.ImportSource) string {
	if src.Provider == model.ProviderNextcloud {
		return "Nextcloud"
	}
	return src.Provider
}

// destination reads the folder the files go to, as the person is now, and
// makes it: a refusal is said here and not in a list hours later.
func (h *Imports) destination(w http.ResponseWriter, r *http.Request, dest string) (*model.Storage, string, bool) {
	ctx := r.Context()
	if !strings.Contains(dest, "://") {
		writeError(w, r, http.StatusBadRequest, "import_destination_required", nil)
		return nil, "", false
	}
	st, rel, err := h.ops.resolveStorage(ctx, dest)
	if err != nil {
		h.writeDestinationRefusal(w, r, err)
		return nil, "", false
	}
	if st.ReadOnly {
		writeReadOnly(w, r, http.StatusForbidden)
		return nil, "", false
	}
	rel = strings.Trim(rel, "/")
	if rel != "" {
		for _, seg := range strings.Split(rel, "/") {
			if err := leafname.Check(seg); err != nil {
				h.writeDestinationRefusal(w, r, err)
				return nil, "", false
			}
		}
	}
	if err := h.ops.plaintextRefusal(ctx, st, rel); err != nil {
		if errors.Is(err, errE2EPlaintext) {
			writeError(w, r, http.StatusConflict, "import_destination_encrypted", nil)
		} else {
			refuseEncryptionUnknown(w, r, err)
		}
		return nil, "", false
	}
	if err := (uploadCore{ops: h.ops}).ensureFolder(ctx, st, rel); err != nil {
		h.writeDestinationRefusal(w, r, err)
		return nil, "", false
	}
	if err := h.ops.can(ctx, st, path.Join(rel, "import"), perm.FilesCreate); err != nil {
		h.writeDestinationRefusal(w, r, err)
		return nil, "", false
	}
	return st, rel, true
}

func (h *Imports) writeDestinationRefusal(w http.ResponseWriter, r *http.Request, err error) {
	if writeNameRefusal(w, r, err) {
		return
	}
	if errors.Is(err, errAIUnknownStorage) {
		writeError(w, r, http.StatusNotFound, "import_destination_gone", nil)
		return
	}
	switch aiStatus(err) {
	case http.StatusForbidden:
		writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "import_destination_forbidden", nil)
	case http.StatusNotFound:
		writeError(w, r, http.StatusNotFound, "import_destination_gone", nil)
	default:
		writeUploaderRefusal(w, r, err)
	}
}

// Get serves GET /api/files/imports/{id}.
func (h *Imports) Get(w http.ResponseWriter, r *http.Request) {
	u := h.person(w, r)
	if u == nil {
		return
	}
	j := h.ownImport(w, r, u.ID)
	if j == nil {
		return
	}
	src, _ := h.ops.store.GetImportSource(r.Context(), j.SourceID)
	writeJSON(w, http.StatusOK, map[string]any{"import": h.view(r, j, src)})
}

// Problems serves GET /api/files/imports/{id}/problems: what the last run
// could not bring (state=failed) or left alone (state=skipped), a page at a
// time.
func (h *Imports) Problems(w http.ResponseWriter, r *http.Request) {
	u := h.person(w, r)
	if u == nil {
		return
	}
	j := h.ownImport(w, r, u.ID)
	if j == nil {
		return
	}
	state := model.ImportFileFailed
	if r.URL.Query().Get("state") == model.ImportFileSkipped {
		state = model.ImportFileSkipped
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	rows, err := h.ops.store.ListImportFiles(r.Context(), j.ID, j.Run, state, after, importProblems+1)
	if err != nil {
		writeInternal(w, r, "list an import's files", err)
		return
	}
	next := int64(0)
	if len(rows) > importProblems {
		rows = rows[:importProblems]
		next = rows[len(rows)-1].ID
	}
	type problem struct {
		Path     string `json:"path"`
		IsFolder bool   `json:"is_folder"`
		Reason   string `json:"reason"`
		Message  string `json:"message"`
	}
	out := make([]problem, 0, len(rows))
	for _, f := range rows {
		out = append(out, problem{Path: f.SrcPath, IsFolder: f.IsDir, Reason: f.Reason, Message: importReasonText(langOf(r), f.Reason, f.DstPath)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"problems": out, "next": next})
}

// Delete serves DELETE /api/files/imports/{id}: the import leaves the list
// with its records. The files it brought stay, and so does the source.
func (h *Imports) Delete(w http.ResponseWriter, r *http.Request) {
	u := h.person(w, r)
	if u == nil {
		return
	}
	j := h.ownImport(w, r, u.ID)
	if j == nil {
		return
	}
	if importActive(j.Status) {
		writeError(w, r, http.StatusConflict, "import_running", nil)
		return
	}
	if _, err := h.ops.store.DeleteImportJob(r.Context(), j.ID, u.ID); err != nil {
		writeInternal(w, r, "delete an import", err)
		return
	}
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(j.ID, 10), "")
	w.WriteHeader(http.StatusNoContent)
}
