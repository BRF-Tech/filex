package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/authsetup"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/netfs"
	"github.com/brf-tech/filex/backend/internal/plugin"
	"github.com/brf-tech/filex/backend/internal/scanrule"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	syncpkg "github.com/brf-tech/filex/backend/internal/sync"
)

// validateStorageRootPath decodes ConfigJSON and rejects storages that
// would mount at the backend root (empty or "/" prefix/path). A non-root
// sub-folder is required so that filemanager never shadows pre-existing
// files at the bucket / FS root. See storage.ValidateNonRootPath.
func validateStorageRootPath(st *model.Storage) error {
	cfg := map[string]any{}
	if len(st.ConfigJSON) > 0 {
		if err := json.Unmarshal(st.ConfigJSON, &cfg); err != nil {
			return err
		}
	}
	return storage.ValidateNonRootPath(st.Driver, cfg)
}

// validateScanExclusions refuses a storage whose scan exclusions (issue #44)
// do not compile — a bad glob, a `!`, a `..`, or a pattern that would exclude
// everything. Refused here, where the operator can still fix it; a row that
// got past this some other way scans everything (sync.ruleFor).
func validateScanExclusions(st *model.Storage) error {
	cfg := map[string]any{}
	if len(st.ConfigJSON) > 0 {
		if err := json.Unmarshal(st.ConfigJSON, &cfg); err != nil {
			return err
		}
	}
	if _, err := scanrule.FromConfig(cfg); err != nil {
		return err
	}
	// The scan settings with a fixed set of values (catalogue_repair, #383).
	return storage.ValidateScanConfig(cfg)
}

// validateLazySettings refuses lazy catalogue settings that are out of range
// (storage.ValidateLazyConfig), for a storage that is catalogued lazily.
func validateLazySettings(st *model.Storage) error {
	if st.SyncMode != model.SyncModeLazy {
		return nil
	}
	cfg := map[string]any{}
	if len(st.ConfigJSON) > 0 {
		if err := json.Unmarshal(st.ConfigJSON, &cfg); err != nil {
			return err
		}
	}
	return storage.ValidateLazyConfig(cfg)
}

// refuseSecretNeeded answers a save or a test that would send a kept
// credential somewhere new, or somewhere unchecked (storage.SecretMoved,
// storage.KeepSecrets): 400 SECRET_NEEDED naming the field, with the sentence
// in the reader's language. false: err is not that, and nothing was written.
// One answer for the storages, the replication targets, the SMTP settings, the
// identity providers and a tenant's OIDC.
func refuseSecretNeeded(w http.ResponseWriter, r *http.Request, err error) bool {
	var secret *storage.SecretAddressError
	if !errors.As(err, &secret) {
		return false
	}
	key := "server.storage.secret_address_changed"
	switch {
	case secret.CheckOff && (secret.Protection == "" || secret.Protection == storage.SkipTLSVerifyKey):
		key = "server.storage.secret_check_off"
	case secret.CheckOff:
		key = "server.storage.secret_protection_off"
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{
		"error":   "SECRET_NEEDED",
		"field":   secret.Field,
		"message": srvtext.Text(langOf(r), key, srvtext.Vars{"field": secret.Field, "setting": secret.Protection}),
	})
	return true
}

// refuseStorageConfig answers a storage configuration the handler will not
// save: a machine code in `error` and, for the refusals a person can act on,
// the sentence in `message` — in the reader's language, from the server
// catalogue (`server.storage.*`). Anything else (a config that is not JSON)
// keeps the plain `error` it always had.
func refuseStorageConfig(w http.ResponseWriter, r *http.Request, err error) {
	var bad *scanrule.InvalidError
	switch {
	case refuseSecretNeeded(w, r, err):
	case errors.Is(err, storage.ErrRootPathForbidden):
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "ROOT_PATH_FORBIDDEN",
			"message": srvtext.Text(langOf(r), "server.storage.root_path_forbidden", nil),
		})
	case errors.As(err, &bad):
		key := "server.storage.scan_exclude_syntax"
		switch bad.Problem {
		case scanrule.ProblemEverything:
			key = "server.storage.scan_exclude_everything"
		case scanrule.ProblemLimit:
			key = "server.storage.scan_exclude_limit"
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "SCAN_EXCLUDE_INVALID",
			"message": srvtext.Text(langOf(r), key, srvtext.Vars{
				"pattern": bad.Pattern,
				"max":     strconv.Itoa(scanrule.MaxPatterns),
				"length":  strconv.Itoa(scanrule.MaxPatternLength),
			}),
		})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
}

// Storages handles /api/admin/storages.
type Storages struct {
	Store  db.Store
	Worker *syncpkg.Worker
	// Plugins and StorageResolver are set when the plugin subsystem is on.
	// They exist for ONE reason: a storage saved on a plugin driver is probed
	// against its own configuration first (see plugin_gate.go). Nil means the
	// subsystem is off and nothing is probed.
	Plugins         *plugin.Manager
	StorageResolver func(int64) (storage.Driver, error)
	// ForgetStorage drops the cached driver the resolver built for a storage.
	// Set by the server; nil where nothing caches.
	ForgetStorage func(int64)
	// ReplicaLinks is told when a storage's replication link changes (it was
	// linked, relinked, unlinked, or the storage was created linked or
	// deleted), so its initial copy starts or stops. Nil: nothing replicates.
	ReplicaLinks ReplicaLinks
	// DemoMode marks a public playground, where "admin" is whoever read the
	// credentials off the landing page. See denyOnDemo.
	DemoMode bool
	// AuthLive is the running set of sign-in providers: a storage with
	// per-item access control off that a first sign-in opens says through
	// which providers (`open_first_sign_in`, open_first_sign_in.go). Nil: not
	// said.
	AuthLive *authsetup.Live
}

// denyOnDemo refuses new storage backends when this instance is a public demo.
//
// A demo publishes an admin login on purpose, so everything admin-only is
// public here — and adding a storage is the admin power that reaches OUTWARD
// from the server.
//
//   - `local` means "a path on the host". Measured on this project's demo:
//     storages rooted at /data, /etc and /proc/1 were all accepted, which is
//     the database, the configuration and the process environment of the
//     machine. The `/` guard that existed before stopped the laziest version of
//     that and nothing else.
//   - the remote drivers mean "connect from this server to an address I give
//     you", which is a request the visitor cannot otherwise make: loopback,
//     private ranges, a cloud metadata endpoint. Legitimate on any other
//     install — it is how you attach your own bucket — and not something a
//     public playground needs to offer.
//
// A demo ships with the storage it is meant to demonstrate; browsing, sharing,
// uploading and every other surface work unchanged.
//
// ⚠ Plugin drivers are not listed. On a demo the plugin subsystem is off by
// default anyway (config.PluginsDisabled), so a plugin storage can only exist
// where the operator deliberately turned it back on — and then it is their
// own program, deliberately installed.
func (h *Storages) denyOnDemo(driver string) error {
	if !h.DemoMode {
		return nil
	}
	switch driver {
	case "local":
		return errors.New("this is a public demo: a storage on the server's own filesystem cannot be added here")
	case "s3", "sftp", "webdav", "smb", "ftp", "ftps", "b2", "gcs", "azure":
		return errors.New("this is a public demo: connecting the server to another storage backend is disabled here - run your own filex to attach a bucket or a share")
	}
	return nil
}

// NewStorages constructs a Storages handler.
func NewStorages(store db.Store, worker *syncpkg.Worker) *Storages {
	return &Storages{Store: store, Worker: worker}
}

// storageShown is a storage as an admin surface may see it: every credential
// in its configuration masked (storage.MaskSecrets - the same helper the
// replication targets use).
//
// ⚠ Every read of a storage went out with its S3 secret key, its SMB, SFTP,
// WebDAV or FTP password or its private key in clear: the Storages page, a
// tenant administrator's storage settings, an admin API key on /api/ai/admin
// and the admin_storages_* MCP tools all read these handlers. A save that
// sends the mask back keeps the stored value (Update, storage.KeepSecrets).
func storageShown(st *model.Storage) *model.Storage {
	if st == nil {
		return nil
	}
	cp := *st
	cp.ConfigJSON = storage.MaskSecrets(st.Driver, st.ConfigJSON)
	return &cp
}

// List returns all configured storages. Each entry carries a `stats`
// blob with the file count + total byte sum so the admin Storages list
// page can render real "12 files, 4.2 MB" labels instead of static
// placeholders.
//
// Accepts `?role=primary` / `?role=replica` so the Depolar page can
// hide replica targets (operators never write to them directly) and
// the Replikasyon page can list replica candidates separately.
//
// `?stats=none` answers the rows alone - no file counts, last sync run or
// catalogue coverage, each a query per storage. The admin panel's search
// (panel_search.go, task #168) reads this list on every few keystrokes and
// draws none of them.
func (h *Storages) List(w http.ResponseWriter, r *http.Request) {
	roleFilter := r.URL.Query().Get("role")
	bare := r.URL.Query().Get("stats") == "none"
	out, err := h.Store.ListStorages(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// ⚠ last_sync_state / last_sync_error are NOT columns on storages — they
	// are the last sync_runs row for it. The UI has always read them from this
	// endpoint, which never sent them, so the badge fell through to its "Never
	// ran" default no matter how many runs had succeeded (issue #16). They are
	// filled here rather than added to model.Storage because a run is a
	// separate record with its own lifecycle; the storage row only carries when
	// it last finished.
	type storageWithStats struct {
		*model.Storage
		Stats struct {
			FileCount int64 `json:"file_count"`
			TotalSize int64 `json:"total_size_bytes"`
		} `json:"stats"`
		LastSyncState string `json:"last_sync_state,omitempty"`
		LastSyncError string `json:"last_sync_error,omitempty"`
		// Running is whether a scan is walking the storage NOW, from the
		// worker rather than the runs table — what a page following a
		// "Sync now" waits on.
		Running bool `json:"running"`
		// Catalogue is a lazily catalogued storage's state (lazyCatalogue).
		Catalogue *syncpkg.CatalogueCoverage `json:"catalogue,omitempty"`
		// Coverage is set while the stats count only part of the storage —
		// the same object drive usage carries (Worker.CatalogueCoverage), so
		// Home draws an operator's figure and everybody else's the same way.
		Coverage *syncpkg.CatalogueCoverage `json:"coverage,omitempty"`
		// SyncSuggestion is the mode the list offers to switch to with one
		// click, Filesystem a local storage's network filesystem (#351,
		// storages_advice.go).
		SyncSuggestion string      `json:"sync_suggestion,omitempty"`
		Filesystem     *netfs.Info `json:"filesystem,omitempty"`
		// OpenFirstSignIn: per-item access control is off and these
		// providers open an account for anybody at a first sign-in, so
		// every newcomer opens the storage with the access of their role
		// (task #381; open_first_sign_in.go). Absent when that is not so.
		OpenFirstSignIn []openDoor `json:"open_first_sign_in,omitempty"`
	}
	// Not on the bare list (`stats=none`), which skips the stats for the
	// same reason: a caller that asks for names only draws no warning.
	var open map[int64][]openDoor
	if !bare && callerSeesInstance(r) {
		open = openToFirstSignIn(r.Context(), h.Store, h.AuthLive, out)
	}
	enriched := make([]storageWithStats, 0, len(out))
	for _, st := range out {
		role := st.Role
		if role == "" {
			role = "primary"
		}
		if roleFilter != "" && role != roleFilter {
			continue
		}
		row := storageWithStats{Storage: storageShown(st), SyncSuggestion: suggestionOf(st), OpenFirstSignIn: open[st.ID]}
		if bare {
			enriched = append(enriched, row)
			continue
		}
		row.Filesystem = storageFS(st)
		if c, sz, err := h.Store.StorageStats(r.Context(), st.ID); err == nil {
			row.Stats.FileCount = c
			row.Stats.TotalSize = sz
		}
		if run, err := h.Store.GetLastSyncRun(r.Context(), st.ID); err == nil && run != nil {
			row.LastSyncState = run.Status
			row.LastSyncError = run.Error
		}
		row.Catalogue = h.lazyCatalogue(r.Context(), st.ID)
		if h.Worker != nil {
			row.Coverage = h.Worker.CatalogueCoverage(r.Context(), st)
			row.Running = h.Worker.Running(st.ID)
		}
		enriched = append(enriched, row)
	}
	writeJSON(w, http.StatusOK, enriched)
}

// Get returns a single storage by id. The admin Storages list page
// fetches /api/admin/storages/{id} when the user clicks a row to
// open the edit view; without this route chi returned 405.
func (h *Storages) Get(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	if !ownsStorage(w, r, id, "") {
		return
	}
	st, err := h.Store.GetStorage(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	// Mirror List's stats blob so the detail page header can show the
	// same "N files, M bytes" label without a second roundtrip.
	type storageWithStats struct {
		*model.Storage
		Stats struct {
			FileCount int64 `json:"file_count"`
			TotalSize int64 `json:"total_size_bytes"`
		} `json:"stats"`
		// Catalogue, Coverage, SyncSuggestion, Filesystem, OpenFirstSignIn:
		// see List.
		Catalogue       *syncpkg.CatalogueCoverage `json:"catalogue,omitempty"`
		Coverage        *syncpkg.CatalogueCoverage `json:"coverage,omitempty"`
		SyncSuggestion  string                     `json:"sync_suggestion,omitempty"`
		Filesystem      *netfs.Info                `json:"filesystem,omitempty"`
		OpenFirstSignIn []openDoor                 `json:"open_first_sign_in,omitempty"`
		// CanSetPublicAccess: this caller may make the storage public or
		// private (storages_public_access.go). The form shows the switch
		// locked when false; the save is refused either way.
		CanSetPublicAccess bool `json:"can_set_public_access"`
		// CanSetPublicActiveContent: this caller may turn on
		// `public_active_content`, the public storage's pages running on the
		// S3 address (storages_public_access.go, task #506).
		CanSetPublicActiveContent bool `json:"can_set_public_active_content"`
	}
	out := storageWithStats{Storage: storageShown(st), SyncSuggestion: suggestionOf(st), Filesystem: storageFS(st)}
	out.CanSetPublicAccess = publicAccessRefusal(r.Context(), h.Store, st.ID) == ""
	out.CanSetPublicActiveContent = canSetPublicActiveContent(r, out.CanSetPublicAccess)
	if callerSeesInstance(r) {
		out.OpenFirstSignIn = openToFirstSignIn(r.Context(), h.Store, h.AuthLive, []*model.Storage{st})[st.ID]
	}
	if c, sz, err := h.Store.StorageStats(r.Context(), st.ID); err == nil {
		out.Stats.FileCount = c
		out.Stats.TotalSize = sz
	}
	out.Catalogue = h.lazyCatalogue(r.Context(), st.ID)
	if h.Worker != nil {
		out.Coverage = h.Worker.CatalogueCoverage(r.Context(), st)
	}
	writeJSON(w, http.StatusOK, out)
}

// lazyCatalogue is the admin view of a lazily catalogued storage — folders
// catalogued, pending and watched, the watch budget, the filler's state and
// the deletions its guard held back (docs/LAZY-CATALOGUE.md). nil for every
// other storage.
func (h *Storages) lazyCatalogue(ctx context.Context, storageID int64) *syncpkg.CatalogueCoverage {
	if h.Worker == nil {
		return nil
	}
	cov, ok := h.Worker.CatalogueStatus(ctx, storageID)
	if !ok {
		return nil
	}
	return cov
}

// Create adds a new storage.
//
// The platform operator's on a multi-tenant install: a new storage points
// wherever its body says (storages_location.go).
func (h *Storages) Create(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, "a new storage points wherever its configuration says") {
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	var st model.Storage
	if err := json.Unmarshal(raw, &st); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	// ⚠ A storage is ON unless the request says otherwise. The admin panel's
	// "New storage" form never sends `enabled`, and the zero value of the
	// field is false: every storage made from the panel was saved switched
	// off — no scan, "Disabled" in the list, and "Sync now" answering 404
	// "storage not found" for a storage that plainly existed.
	//
	// ⚠⚠ Per-item access control likewise (task #381): a storage that does not
	// say `rbac_enabled` gets model.RBACEnabledFor's default (on), not the
	// field's zero value. Off, a new storage was open to every signed-in
	// account with the access of its role - and, with a sign-in provider that
	// opens an account at the first sign-in, to everybody that provider lets
	// in. `"rbac_enabled": false` said in so many words still makes it off.
	var said struct {
		Enabled     *bool `json:"enabled"`
		RBACEnabled *bool `json:"rbac_enabled"`
	}
	if err := json.Unmarshal(raw, &said); err == nil {
		if said.Enabled == nil {
			st.Enabled = true
		}
		st.RBACEnabled = model.RBACEnabledFor(said.RBACEnabled)
	}
	if st.Name == "" || st.Driver == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and driver required"})
		return
	}
	if err := model.ValidatePublicAccess(st.PublicAccess); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// Born public: the same decision as turning it public later
	// (storages_public_access.go).
	if st.PublicAccess != model.PublicAccessPrivate && refusePublicAccessChange(w, r, h.Store, 0) {
		return
	}
	// Its pages on the S3 address: only on a public storage, and turned on by
	// the install's operator alone (storages_public_access.go, task #506).
	if err := checkProtocolVersions(&st); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := settlePublicActiveContent(&st); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if refusePublicActiveContent(w, r, false, publicActiveContentOn(&st)) {
		return
	}
	// A mask with nothing stored behind it is not a password.
	st.ConfigJSON, _ = storage.KeepSecrets(st.Driver, st.ConfigJSON, "", nil)
	if err := validateStorageRootPath(&st); err != nil {
		refuseStorageConfig(w, r, err)
		return
	}
	if err := validateScanExclusions(&st); err != nil {
		refuseStorageConfig(w, r, err)
		return
	}
	if err := h.denyOnDemo(st.Driver); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	// Nobody chose: the driver's default (#351) - live watching (`lazy`) for
	// a local storage, so a file written next to filex shows up when its
	// folder is opened; poll for the rest.
	if st.SyncMode == "" {
		st.SyncMode = model.DefaultSyncModeFor(st.Driver)
	}
	// `lazy` is for local storages only (docs/LAZY-CATALOGUE.md); refused here
	// with the reason, rather than stored and quietly polled.
	if err := model.ValidateSyncModeFor(st.SyncMode, st.Driver); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := validateLazySettings(&st); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if st.SyncIntervalS == 0 {
		st.SyncIntervalS = model.DefaultSyncIntervalS
	}
	if err := h.checkReplicaTarget(r.Context(), &st); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if st.ReplicaTargetID != nil && !requireSupertenant(w, r, "replication fans every tenant's writes at a shared sink") {
		return
	}
	// ⚠⚠ A storage on a PLUGIN is verified against this exact configuration
	// before the row exists. The plugin passed its own selftest at install,
	// which proves the code works; this proves it works with the credentials,
	// the bucket and the path somebody just typed. Finding out here costs one
	// error message — finding out later costs a user who uploads a file into
	// a storage that cannot hold it and blames filex for losing it.
	if msg, ok := verifyPluginStorage(r.Context(), h.Plugins, h.StorageResolver, &st); !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	created, err := h.Store.CreateStorage(r.Context(), &st)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if h.Worker != nil && created.Enabled {
		// Use a detached context — the initial sync run kicks off
		// asynchronously and outlives this request. r.Context() is
		// cancelled the moment the HTTP response is flushed, which
		// would otherwise abort the in-flight worker.
		_ = h.Worker.AddStorage(context.Background(), created)
	}
	// Created already linked to a replication target: what it holds is
	// copied there (the resolver wraps it on first use).
	if created.ReplicaTargetID != nil && h.ReplicaLinks != nil {
		h.ReplicaLinks.StorageLinkChanged(r.Context(), created.ID)
	}
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(created.ID, 10), created.Name)
	if created.PublicAccess != model.PublicAccessPrivate {
		auditPublicAccess(r.Context(), created, model.PublicAccessPrivate)
	}
	if publicActiveContentOn(created) {
		auditPublicActiveContent(r.Context(), created, false)
	}
	auditProtocolVersions(r.Context(), false, created)
	writeJSON(w, http.StatusOK, h.savedAnswer(r.Context(), created))
}

// Update modifies a storage row.
func (h *Storages) Update(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	if !ownsStorage(w, r, id, "") {
		return
	}
	cur, err := h.Store.GetStorage(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	// What the running process holds now, to tell what the save changes.
	// ConfigJSON is copied: decoding reuses a RawMessage's backing array.
	before := *cur
	before.ConfigJSON = append(json.RawMessage(nil), cur.ConfigJSON...)
	// The link too: decoding a body into cur writes a new target id INTO the
	// int64 the old one points at, and a relink from one target to another
	// would then read as no change at all.
	if cur.ReplicaTargetID != nil {
		was := *cur.ReplicaTargetID
		before.ReplicaTargetID = &was
	}
	// The form sends the row back whole, sort_order included; UpdateStorage
	// never writes it (SetOrder does), so the answer keeps the stored one.
	place := cur.SortOrder
	if err := json.NewDecoder(r.Body).Decode(cur); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	cur.ID = id
	cur.SortOrder = place
	if err := model.ValidatePublicAccess(cur.PublicAccess); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// Public or private is the top administrator's to decide
	// (storages_public_access.go). Asked only when the save changes it: the
	// form sends the row back whole, and a tenant administrator saving the
	// rest of a storage they may not publish is not refused for that.
	publicChanged := cur.PublicAccess != before.PublicAccess
	if publicChanged && refusePublicAccessChange(w, r, h.Store, id) {
		return
	}
	// Where it points is the platform operator's (storages_location.go). Asked
	// before anything opens the configuration.
	placed, ok := keepStorageLocation(w, r, cur.Driver, cur.ConfigJSON, &before)
	if !ok {
		return
	}
	cur.ConfigJSON = placed
	// The form shows credentials masked and sends them back as shown: those
	// are the stored ones - while they still go where they were saved.
	kept, err := storage.KeepSecrets(cur.Driver, cur.ConfigJSON, before.Driver, before.ConfigJSON)
	if err != nil {
		refuseStorageConfig(w, r, err)
		return
	}
	cur.ConfigJSON = kept
	// Its pages on the S3 address (storages_public_access.go, task #506):
	// dropped from a storage that is not public; turning it on is the
	// install's operator's, turning it off anybody's who may save the storage.
	if err := checkProtocolVersions(cur); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := settlePublicActiveContent(cur); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	activeBefore := publicActiveContentOn(&before)
	activeChanged := activeBefore != publicActiveContentOn(cur)
	if refusePublicActiveContent(w, r, activeBefore, publicActiveContentOn(cur)) {
		return
	}
	if err := h.denyOnDemo(cur.Driver); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	// A plugin storage is re-probed on every change: the operator may have
	// just pointed it at a different bucket, and a configuration that half
	// works fails the same way a half-working plugin does — in the user's
	// hands, looking like filex.
	if msg, ok := verifyPluginStorage(r.Context(), h.Plugins, h.StorageResolver, cur); !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if err := validateStorageRootPath(cur); err != nil {
		refuseStorageConfig(w, r, err)
		return
	}
	if err := validateScanExclusions(cur); err != nil {
		refuseStorageConfig(w, r, err)
		return
	}
	if err := model.ValidateSyncModeFor(cur.SyncMode, cur.Driver); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := validateLazySettings(cur); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := h.checkReplicaTarget(r.Context(), cur); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// The link points a storage at an instance-wide backup sink: changing it
	// is the platform operator's, like everything on the Replication page.
	if replicaPairingChanged(&before, cur) && !requireSupertenant(w, r, "replication fans every tenant's writes at a shared sink") {
		return
	}
	if err := h.Store.UpdateStorage(r.Context(), cur); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	h.applyLive(r.Context(), &before, cur)
	if publicChanged {
		auditPublicAccess(r.Context(), cur, before.PublicAccess)
	}
	if activeChanged {
		auditPublicActiveContent(r.Context(), cur, activeBefore)
	}
	auditProtocolVersions(r.Context(), storage.ProtocolVersionsIn(before.ConfigJSON), cur)
	writeJSON(w, http.StatusOK, h.savedAnswer(r.Context(), cur))
}

// checkReplicaTarget refuses a link to a replication target that does not
// exist: saved, it would point nowhere and replicate nothing, which is the
// silence #186 was about. 0 is "no link", the way the Replication page's
// picker says it.
func (h *Storages) checkReplicaTarget(ctx context.Context, st *model.Storage) error {
	if st.ReplicaTargetID == nil {
		return nil
	}
	if *st.ReplicaTargetID <= 0 {
		st.ReplicaTargetID = nil
		return nil
	}
	if _, err := h.Store.GetReplicationTarget(ctx, *st.ReplicaTargetID); err != nil {
		return fmt.Errorf("replication target %d does not exist", *st.ReplicaTargetID)
	}
	return nil
}

// SetOrder writes the order storages are listed in (issue #57):
//
//	PUT /api/admin/storages/order  {"ids": [3, 1, 7]}
//
// The list is the WHOLE order as the admin sees it, first = top: the storages
// it names get positions 1..n and every other storage the caller may
// administer is un-placed (NULL: after the placed ones, by id). An empty list
// is "back to the default order". Answers {"ok": true, "ids": [...]}.
//
// "May administer" is what h.Store.ListStorages returns for this request.
// h.Store is the tenant-scoped store, so for a tenant admin another tenant's
// storage is not in it: naming one is refused with exactly the words an id
// that never existed gets, and the other tenant's positions are never
// written (tenantown.go on why the two must be indistinguishable).
//
// Nothing here reaches outward, so a public demo lets it through.
func (h *Storages) SetOrder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs *[]int64 `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if body.IDs == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ids required"})
		return
	}
	ids := *body.IDs
	all, err := h.Store.ListStorages(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	mine := make(map[int64]bool, len(all))
	for _, st := range all {
		mine[st.ID] = true
	}
	named := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if !mine[id] {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("unknown storage id %d", id)})
			return
		}
		if named[id] {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("duplicate storage id %d", id)})
			return
		}
		named[id] = true
	}
	var cleared []int64
	for _, st := range all {
		if !named[st.ID] {
			cleared = append(cleared, st.ID)
		}
	}
	if err := h.Store.SetStorageOrder(r.Context(), ids, cleared); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ids": ids})
}

// applyLive makes an edited storage row the one the running process uses.
//
// Creating a storage starts a syncer; deleting one stops it. Editing one used
// to do neither, and every live consumer went on holding the copy it had taken
// when the process started: the syncer's snapshot — name, driver config, root
// path, schedule, enabled flag, and the driver it initialised for itself — and
// the resolver's cached driver behind every read, download and thumbnail.
//
// The operator was told the save succeeded, because it had; the database row
// was correct. Only the restart nobody knew to perform applied it. So a fixed
// bucket kept failing the old way, a disabled storage kept being walked, and a
// renamed one kept writing its old name into the log (issue #21).
//
// Rebuilding is deliberately blunt — forget the driver, stop the syncer, start
// a fresh one from the row just written. A syncer mid-walk is cancelled by the
// stop, the scans "Sync now" started included (sync.Worker.Trigger); that is
// correct, since they walk a configuration the operator has just replaced, and
// the next run is a full pass anyway.
//
// ⚠ Only when the save changed something the scan or the driver reads
// (scanSettingsChanged). Every save used to rebuild, so renaming a storage,
// switching it read-only or pairing a replica (which saves the row) cut a
// running scan off as "aborted" for nothing.
//
// ⚠⚠ The replica pairing is part of the driver, NOT of the scan: a storage
// linked to a target is handed out wrapped (internal/server
// storage_cache.go), so a save that links, relinks or unlinks it drops the
// driver - the next request gets it wrapped for the new target, or bare -
// and leaves the syncer alone (the scan walks the same storage either way).
// This comment used to say the pairing was "read from the row where used";
// nothing read it, and a link saved here replicated nothing (#186).
func (h *Storages) applyLive(ctx context.Context, before, st *model.Storage) {
	scan := before == nil || scanSettingsChanged(before, st)
	pair := before != nil && replicaPairingChanged(before, st)
	if !scan && !pair {
		return
	}
	if h.ForgetStorage != nil {
		h.ForgetStorage(st.ID)
	}
	if pair && h.ReplicaLinks != nil {
		h.ReplicaLinks.StorageLinkChanged(ctx, st.ID)
	}
	if !scan || h.Worker == nil {
		return
	}
	h.Worker.RemoveStorage(st.ID)
	if !st.Enabled {
		return
	}
	// Detached from the request: the caller's context dies with the response,
	// and this syncer has to outlive it. Worker.Stop still cancels it.
	if err := h.Worker.AddStorage(context.Background(), st); err != nil {
		slog.Warn("storages: restarting the syncer after an edit failed",
			slog.String("storage", st.Name), slog.String("err", err.Error()))
	}
}

// scanSettingsChanged reports whether a save touched what the syncer and the
// resolver's driver were built from. The name, read-only, access control and
// the mount path are read from the row where they are used, and none of them
// changes what a scan walks. The replica pairing changes the driver but not
// the scan: replicaPairingChanged. Neither do `public_active_content` and
// `protocol_versions`, which live in the config but only the S3 gateway and
// the SFTP, FTPS and NFS servers read, from the row: turning one on or off
// must not cut a running scan off.
func scanSettingsChanged(a, b *model.Storage) bool {
	return a.Driver != b.Driver ||
		!sameJSON(storage.WithoutServingSwitches(a.ConfigJSON), storage.WithoutServingSwitches(b.ConfigJSON)) ||
		a.SyncMode != b.SyncMode ||
		a.SyncIntervalS != b.SyncIntervalS ||
		a.Enabled != b.Enabled
}

// replicaPairingChanged reports whether a save linked, relinked or unlinked
// the storage's replication target.
func replicaPairingChanged(a, b *model.Storage) bool {
	switch {
	case a.ReplicaTargetID == nil && b.ReplicaTargetID == nil:
		return false
	case a.ReplicaTargetID == nil || b.ReplicaTargetID == nil:
		return true
	default:
		return *a.ReplicaTargetID != *b.ReplicaTargetID
	}
}

// sameJSON reports whether two JSON documents say the same thing, however
// they are spelled.
//
// ⚠ Not bytes.Equal. The saved config comes back from the database, and
// PostgreSQL (JSONB) and MySQL (JSON) store a document in their own form —
// keys reordered, spaces added or dropped — so the row read back never equals,
// byte for byte, what the admin page sends again. On those engines every save
// of an unchanged storage restarted its syncer and cut a running scan off as
// "aborted", the thing scanSettingsChanged exists to prevent. A document
// either side cannot read is compared as bytes.
func sameJSON(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// Delete removes a storage and its descendant nodes (cascade).
func (h *Storages) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	if !ownsStorage(w, r, id, "storage") {
		return
	}
	// Existence check before destructive work (DeleteStorage swallows
	// "no rows" for some drivers + RemoveStorage silently no-ops on
	// unknown ids). Without this, DELETE on a bogus id returns
	// {ok:true} which is misleading.
	gone, gerr := h.Store.GetStorage(r.Context(), id)
	if gerr != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "storage not found"})
		return
	}
	if h.Worker != nil {
		h.Worker.RemoveStorage(id)
	}
	if h.ForgetStorage != nil {
		h.ForgetStorage(id)
	}
	// ⚠⚠ The delete runs to its end whoever stops waiting. Removing a large
	// storage's rows outlasts the admin panel's wait and a proxy's, and on the
	// request's context their hang-up cancelled it: the row stayed, having
	// already lost its syncer above, so the storage went on existing with no
	// scan and "Sync now" answering 404 until the next restart.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), storageDeleteCeiling)
	defer cancel()
	if err := h.Store.DeleteStorage(ctx, id); err != nil {
		// Still there: it gets its syncer back, as it was before the press.
		if h.Worker != nil && gone.Enabled {
			_ = h.Worker.AddStorage(context.Background(), gone)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// A storage that replicated leaves no initial copy behind.
	if gone.ReplicaTargetID != nil && h.ReplicaLinks != nil {
		h.ReplicaLinks.StorageLinkChanged(r.Context(), id)
	}
	// The row is gone once the log is read: keep its name.
	auth.SetAuditTarget(r.Context(), "", gone.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// storageDeleteCeiling bounds a storage's deletion once it no longer ends
// with its client (Delete).
const storageDeleteCeiling = 30 * time.Minute

// ScopedRescanTimeout bounds a folder rescan (TriggerSync with ?path=), which
// answers inside the request.
var ScopedRescanTimeout = 10 * time.Minute

// TriggerSync forces an immediate sync run for a storage — or, with
// ?path=<folder>, a rescan of that one catalogued folder (rescanFolder).
func (h *Storages) TriggerSync(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	if !ownsStorage(w, r, id, "storage") {
		return
	}
	if h.Worker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "worker offline"})
		return
	}
	// ?path=<folder> rescans that one catalogued folder instead of the whole
	// storage. "", "/" and anything that cleans to the root are the full scan
	// below, exactly as before.
	if raw := r.URL.Query().Get("path"); raw != "" {
		dir, err := syncpkg.ScopePath(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if dir != "" {
			h.rescanFolder(w, r, id, dir)
			return
		}
	}
	// ⚠⚠ The run is DETACHED from the request, and answered immediately.
	//
	// It used to run inside the HTTP handler, which made a manual sync of a
	// large storage fail twice over: the browser gave up at its own 30-second
	// timeout and showed the operator "30000 milliseconds exceeded" for a sync
	// that was proceeding perfectly well — and, worse, the cancelled request
	// cancelled the CONTEXT the walk was using, so the pass stopped halfway,
	// leaving the catalogue half-updated and the tombstone pass with a partial
	// view. Reported on a Garage/S3 storage in issue #21.
	//
	// A second press while a run is in flight is answered, not queued: the
	// syncer admits one run per storage (sync.ErrRunInProgress) and the run the
	// operator wants is the one already walking. It is still a 202 — the
	// request was "scan this storage" and that is what is happening — with
	// `status: "running"` so a caller that cares can tell. A script that
	// creates a storage and asks for a scan straight away lands here every
	// time (the first poll starts with the syncer), and refusing it would turn
	// a correct sequence into an error. Progress is where it already was:
	// Storages → sync runs.
	//
	// ⚠ The scan holds the storage's run slot before this answers (StartScan),
	// so the answer is true and Running(id) agrees with it at once. It runs on
	// the storage's syncer, which a save of new scan settings, a delete or a
	// shutdown stops, and under a generous ceiling: a walk of a large bucket
	// is minutes, and an unbounded one is how a stuck driver becomes a leak.
	started, err := h.Worker.StartScan(id, 6*time.Hour)
	if errors.Is(err, syncpkg.ErrNoSyncer) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "storage not found"})
		return
	}
	if !started {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"ok":     true,
			"status": "running",
			"note":   "a scan is already running for this storage; no second one was started - watch its progress under sync runs",
		})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":     true,
		"status": "started",
		"note":   "the sync runs in the background; watch its progress under sync runs",
	})
}

// rescanFolder is TriggerSync for one folder (sync.Worker.RescanFolder).
//
// Unlike the full scan it answers with its result, because a folder is small
// enough to wait for — and bounded by ScopedRescanTimeout, because some are
// not. It runs detached from the request like the full scan (a client that
// gives up must not cancel a walk half way); on the time limit it answers 504
// with the counts so far: the rows it reached are updated, and nothing was
// removed, since the tombstone pass never runs on a partial view. No sync_runs
// row is written and the storage's last-synced time does not move.
func (h *Storages) rescanFolder(w http.ResponseWriter, r *http.Request, id int64, dir string) {
	if !h.Worker.Known(id) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "storage not found"})
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), ScopedRescanTimeout)
	defer cancel()
	res, err := h.Worker.RescanFolder(ctx, id, dir)
	body := map[string]any{
		"path":       res.Path,
		"scanned":    res.Scanned,
		"added":      res.Added,
		"updated":    res.Updated,
		"removed":    res.Removed,
		"reconciled": res.Reconciled,
	}
	if res.RemovalSkipped != "" {
		body["removal_skipped"] = res.RemovalSkipped
	}
	switch {
	case err == nil:
		body["ok"] = true
		writeJSON(w, http.StatusOK, body)
	case errors.Is(err, syncpkg.ErrRunInProgress):
		// The same answer as a second full-scan press: not queued, not an
		// error — the storage is being walked right now.
		writeJSON(w, http.StatusAccepted, map[string]any{
			"ok":     true,
			"status": "running",
			"note":   "a scan is already running for this storage; no folder rescan was started - ask again once it has finished",
		})
	case errors.Is(err, syncpkg.ErrFolderNotCatalogued):
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": err.Error() + "; rescan the folder above it, or run a full scan",
		})
	case errors.Is(err, syncpkg.ErrNotAFolder), errors.Is(err, syncpkg.ErrScopeInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		body["error"] = fmt.Sprintf("the rescan did not finish within %s: the rows it reached are updated and nothing was removed; rescan a smaller folder, or run a full scan", ScopedRescanTimeout)
		writeJSON(w, http.StatusGatewayTimeout, body)
	default:
		slog.Warn("storages: folder rescan failed",
			slog.Int64("storage", id), slog.String("path", dir), slog.String("err", err.Error()))
		body["error"] = err.Error()
		writeJSON(w, http.StatusInternalServerError, body)
	}
}
