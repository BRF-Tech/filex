// Package onlyoffice integrates a self-hosted OnlyOffice Document Server
// with filex storage backends.
//
// Three pieces cooperate:
//
//   - Config: builds a JWT-signed editor descriptor for the embed iframe.
//     Includes a signed fetch URL the document server uses to pull source
//     bytes from filex.
//   - Fetch: serves source bytes back to the document server (HMAC-signed
//     URL). Public — no session required, but the URL is unguessable and
//     short-lived.
//   - Callback: receives save events from the document server, validates
//     the JWT it sends, downloads the saved revision, and writes back to
//     storage.
//
// All signing uses HS256 (HMAC-SHA256) with the JWTSecret loaded from
// config (FILEX_ONLYOFFICE_JWT). That same secret is what the document
// server has in its `local.json` -> `services.CoAuthoring.token.enable`
// stanza.
package onlyoffice

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/editkind"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/memcache"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/officesave"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Service builds editor configs and validates document-server callbacks.
type Service struct {
	Store           db.Store
	StorageResolver func(int64) (storage.Driver, error)
	// multiTenant is the mode in force (AttachMultiTenant).
	multiTenant bool

	// DocumentServerURL / JWTSecret are the BOOT-TIME values (env/YAML). They
	// are the fallback only: when Live is wired the running configuration is
	// read from the `external_services` row on every call, so an operator who
	// configures OnlyOffice in the admin UI does not have to restart filex.
	// See internal/external and issue #17.
	DocumentServerURL string // e.g. https://docs.example.com
	JWTSecret         string // shared secret with the doc server
	// Live, when non-nil, returns the current url + secret. Nil means "use the
	// fields", which is what the unit tests and any no-DB caller want.
	Live      func(ctx context.Context) (url, secret string)
	PublicURL string // filex public base URL — used to build callbacks
	// LivePublicURL, when non-nil, answers PublicURL at the moment of asking:
	// the install's public address (internal/publicaddr), a value saved on
	// the admin panel included.
	LivePublicURL func() string
	// LiveCallbackURL, when non-nil, returns the address the DOCUMENT SERVER
	// should use to reach filex. Empty result means "the public URL".
	//
	// ⚠ These are two different addresses for two different readers. PublicURL
	// is what a person's browser uses and what every share link is built from;
	// this one is only ever read by the document server's container. They are
	// usually the same string, and on podman or a private network they cannot
	// be — which is why a document opened and its save never came back with
	// nothing in filex's log to show for it (issue #17).
	LiveCallbackURL func(ctx context.Context) string
	// LiveInternalURL, when non-nil, returns the address FILEX reaches the
	// document server at, when it is not the configured URL
	// (FILEX_ONLYOFFICE_INTERNAL_URL, GitHub #143). Empty means the URL. The
	// URL stays the browser's (api.js, the editor config's documentServerUrl);
	// every request the filex process makes to the document server goes
	// through serverBase.
	LiveInternalURL func(ctx context.Context) string
	// LiveEditorLang, when non-nil, returns the administrator's editor
	// language: "auto" (each person's own) or a fixed language (External
	// services → ONLYOFFICE, FILEX_ONLYOFFICE_LANG). Read on every editor
	// config, like the URL. Nil means "auto" (lang.go).
	LiveEditorLang func(ctx context.Context) string
	// DefaultLocale is the instance's language (FILEX_DEFAULT_LOCALE): the
	// editor's language for a person who named none (lang.go).
	DefaultLocale string
	FetchTTL      time.Duration

	// probeReg holds the one-shot tokens VerifyReversePath hands the document
	// server. Lazily built (see probes) so a zero Service still works.
	probeOnce sync.Once
	probeReg  *probeRegistry

	// fetchLogV remembers, per document, when filex last opened it and what
	// the fetch endpoint last answered the document server (fetchlog.go).
	// Lazily built, like probeReg.
	fetchLogOnce sync.Once
	fetchLogV    *fetchLog

	// purposeLogV is what the fetch endpoint answered the document server's
	// downloads for a conversion (a thumbnail, an app's), kept apart from the
	// editor's record (purpose.go). Lazily built, like probeReg.
	purposeOnce sync.Once
	purposeLogV *purposeLog

	// offerReg holds the files on offer to the document server for one
	// conversion each (offer.go). Lazily built, like probeReg.
	offerOnce sync.Once
	offerReg  *offerRegistry

	// refusedMu/refused count, per document, the saves the callback refused
	// (callback_csv.go). The count is part of the next editing session's key:
	// measured on Docs 9.4, an editor opened with the key of a session whose
	// save was refused never finishes loading, and the file is unchanged, so
	// its key would be the same.
	refusedMu sync.Mutex
	refused   map[int64]int

	// openersMu/openers record, per editing session (the document key), who
	// was handed an EDIT config for it and when (callback_identity.go). The
	// callback's editors are held to it before a save is written beside a
	// document in their name.
	openersMu sync.Mutex
	openers   map[string]map[int64]time.Time

	// basesV records, per editing session (the document key), the version of
	// the file it opened on (session_base.go, #184): a save is written over
	// the file only while the file is still that version. The database, with
	// the in-process cache in front of it (internal/memcache); built on first
	// use. prunedAt is when its expired rows were last swept (UnixNano).
	basesOnce sync.Once
	basesV    *memcache.Through[string, sessionBase]
	prunedAt  atomic.Int64

	// Body resolves where a document's bytes are: the driver, or filex's
	// staging area while a staged upload is still transferring. It is the
	// resolver the fetch endpoint serves the document server from, so the
	// callback compares a saved CSV with the bytes the editor was given
	// (callback_csv.go csvOriginal). Nil-safe: it then answers the driver.
	Body *filebody.Resolver

	// Sync is the shared post-write gate every other write surface in filex
	// goes through: it upserts the node row, re-indexes the document,
	// dispatches a thumbnail, tells open explorers, emits the canonical
	// `file.updated` webhook event and schedules the antivirus scan.
	//
	// ⚠ Optional, and its absence degrades gracefully rather than silently:
	// an unwired Service falls back to a Syncer with no search index (see
	// syncer), so a save still announces itself and is still scanned — only
	// the re-index is skipped. Wire it with AttachSync at boot.
	Sync *protocolsync.Syncer

	// ACL is the one ACL resolver every write door hands writegate
	// (api.Deps.ACL, AttachACL): the save is checked against the lock view it
	// builds, and the person a save is written beside the document for against
	// the request set it builds.
	//
	// ⚠⚠ It has to be THAT resolver, not a fresh acl.New: the vault rule
	// (inside a vault only the vault API writes, docs/E2E-VAULT-FORMAT.md →
	// Writes from anywhere else) is attached to it alone
	// (acl.Resolver.AttachVaults), and a fresh one answers "in no vault" for
	// every path. The save gates here used acl.New until the vault's last
	// review (#94), so a document planted inside a vault folder could be
	// saved over from the editor. Nil only for a Service built by hand
	// (tests): then a fresh resolver over Store answers, without the vault
	// rule.
	ACL *acl.Resolver
}

// AttachACL wires the shared ACL resolver (see ACL). BuildRouter calls it with
// the router's, the one every other door uses.
func (s *Service) AttachACL(r *acl.Resolver) { s.ACL = r }

// AttachMultiTenant tells the save gates the mode in force: whether an
// editor's account may still sign in (auth.LoginAllowed, mayDo) depends on it
// (maintenance mode). BuildRouter wires it.
func (s *Service) AttachMultiTenant(on bool) { s.multiTenant = on }

// aclResolver is the resolver the save gates ask: the attached one, else a
// fresh one over the store (a Service built by hand).
func (s *Service) aclResolver() *acl.Resolver {
	if s.ACL != nil {
		return s.ACL
	}
	return acl.New(s.Store)
}

// gateRefusal is the callback's answer to a save writegate refused. The
// message is a constant plus, for an app's lock, the app's name - never the
// path: see the guard in HandleCallback for why this route does not echo
// paths.
func gateRefusal(gerr error) map[string]any {
	var le *writegate.LockedError
	switch {
	case errors.As(gerr, &le):
		return map[string]any{"error": 1, "message": "locked by app " + le.Lock.PluginName}
	case errors.Is(gerr, writegate.ErrVaultPath), errors.Is(gerr, writegate.ErrVaultKeyFile):
		return map[string]any{"error": 1, "message": writegate.ErrVaultPath.Error()}
	}
	return map[string]any{"error": 1, "message": syspath.ErrReserved.Error()}
}

// AttachBody wires the byte-source resolver, the one the fetch endpoint reads
// a document through.
func (s *Service) AttachBody(b *filebody.Resolver) { s.Body = b }

// AttachSync wires the post-write gate. ⚠ Without it an edited document keeps
// its PRE-EDIT text in content search, because nothing else ever revisits a
// file whose path did not change.
func (s *Service) AttachSync(sy *protocolsync.Syncer) { s.Sync = sy }

// syncer returns the gate to fan out through. The fallback carries no index
// (there is none to carry) but keeps the other three side effects, because a
// missing wire must not be the difference between a document being scanned and
// not being scanned.
//
// ⚠ It always carries a way back to the backend. The callback stores the etag
// of the saved document (read with Stat) BEFORE it announces the save, and the
// gate records what landed on an overwrite; a gate that could not ask would
// record an empty etag over the correct one it was handed. So a syncer
// attached without a Resolver is given this service's own, on a copy — the
// attached one is left as it was.
func (s *Service) syncer() *protocolsync.Syncer {
	sy := s.Sync
	if sy == nil {
		sy = protocolsync.New(s.Store, nil, nil, writehook.OriginOnlyOffice)
	}
	if sy.Resolver == nil && s.StorageResolver != nil {
		c := *sy
		c.Resolver = s.StorageResolver
		sy = &c
	}
	return sy
}

// settings resolves the configuration in force RIGHT NOW.
//
// ⚠ Every path that signs, verifies or hands out a document-server URL goes
// through here. A path that reads the struct fields directly would keep working
// on an env-configured install and silently 503 on a UI-configured one — which
// is exactly the shape of the bug this replaced.
//
// ⚠⚠ Wired to the live configuration (Live), that is the ONLY answer, empty
// included. It used to fall back to the boot-time values when Live said
// nothing, so on an install configured by FILEX_ONLYOFFICE_URL an
// administrator who switched OnlyOffice off under External services was told
// "off" by capabilities, About and the card while the editor, the office
// thumbnails and the apps' office engine went on using the document server
// (0.50 test phase: e2e 116 switched it off, 195 then watched the thumbnails
// still being drawn). Switched off is off everywhere now; the environment
// writes its value back at the next boot (server.seedExternalDefaults). The
// boot-time fields answer only for a Service with no live source (tests).
func (s *Service) settings(ctx context.Context) (string, string) {
	if s == nil {
		return "", ""
	}
	if s.Live != nil {
		u, sec := s.Live(ctx)
		return strings.TrimRight(u, "/"), sec
	}
	return s.DocumentServerURL, s.JWTSecret
}

// serverBase is the address filex's OWN requests to the document server go
// to: the internal address when one is set (GitHub #143), else the URL in
// force. browser is that URL - the browser's, which api.js loads from - when
// it differs from base, "" otherwise: the document server names its results
// and saved documents on the origin the request it answers came in on, and
// an editor's session comes in on the browser's (onDocumentServer).
//
// ⚠ Every request filex sends the document server - a conversion, a
// thumbnail, the Test's questions, the download of a saved document - goes
// through here. One that reads settings() directly works wherever the two
// addresses agree, and fails on exactly the install behind a TLS-ending proxy
// that set the internal address.
func (s *Service) serverBase(ctx context.Context) (base, browser string) {
	u, _ := s.settings(ctx)
	if u == "" {
		return "", ""
	}
	if s.LiveInternalURL != nil {
		if in := strings.TrimRight(strings.TrimSpace(s.LiveInternalURL(ctx)), "/"); in != "" && in != u {
			return in, u
		}
	}
	return u, ""
}

// callbackBase is the base URL the document server is told to come back to:
// the configured callback address, or filex's public URL when none is set.
//
// ⚠ Every URL handed to the document server — the document fetch and the save
// callback — must go through here. One that reads PublicURL directly works on
// every install where the two addresses agree, which is most of them, and
// fails silently on exactly the install that needed the setting.
func (s *Service) callbackBase(ctx context.Context) string {
	if s == nil {
		return ""
	}
	if s.LiveCallbackURL != nil {
		if u := strings.TrimRight(s.LiveCallbackURL(ctx), "/"); u != "" {
			return u
		}
	}
	return s.publicURL()
}

// publicURL is filex's public address as it is now.
func (s *Service) publicURL() string {
	if s.LivePublicURL != nil {
		return strings.TrimRight(s.LivePublicURL(), "/")
	}
	return s.PublicURL
}

// New constructs a Service. fetchTTL defaults to 1 hour when zero.
func New(store db.Store, resolver func(int64) (storage.Driver, error), docURL, jwtSecret, publicURL string, fetchTTL time.Duration) *Service {
	if fetchTTL <= 0 {
		fetchTTL = time.Hour
	}
	return &Service{
		Store:             store,
		StorageResolver:   resolver,
		DocumentServerURL: strings.TrimRight(docURL, "/"),
		JWTSecret:         jwtSecret,
		PublicURL:         strings.TrimRight(publicURL, "/"),
		FetchTTL:          fetchTTL,
	}
}

// Enabled reports whether the service has the minimum config to run, as of
// this instant — not as of the last restart.
func (s *Service) Enabled() bool { return s.EnabledCtx(context.Background()) }

// EnabledCtx is Enabled with a caller-supplied context, so the DB read that
// backs it inherits the request's deadline and cancellation.
func (s *Service) EnabledCtx(ctx context.Context) bool {
	if s == nil {
		return false
	}
	u, sec := s.settings(ctx)
	return u != "" && sec != ""
}

// EditorConfig is the descriptor we send to the embed iframe.
type EditorConfig struct {
	DocumentServerURL string         `json:"documentServerUrl"`
	Config            map[string]any `json:"config"`
	// Frame is the address of the editor's frame on another origin (task #92):
	// FrameHostPath on FILEX_ONLYOFFICE_FRAME_ORIGIN (normally the document
	// server's own), else FramePath under FILEX_APP_UI_ORIGIN. The explorer
	// frames it and hands it Config, and api.js runs there instead of in
	// filex's page. Absent: neither is set, and api.js runs in the page.
	Frame string `json:"frame,omitempty"`
}

// ConfigOption adds to an editor config what only the caller knows.
type ConfigOption func(*configExtras)

type configExtras struct {
	head           []byte
	acceptLanguage string
	noDownload     bool
}

// WithoutDownload turns the editor's own Download as off: the person may open
// the document (a preview stays open) but not save a copy of it - files.download
// refused on its path, the answer every other download door gives.
func WithoutDownload() ConfigOption {
	return func(x *configExtras) { x.noDownload = true }
}

// WithHead hands over the first bytes of the document (CSVSniffBytes is
// plenty): for a CSV they say its delimiter and encoding, which the config
// passes on so ONLYOFFICE opens it without asking (csv.go).
func WithHead(head []byte) ConfigOption {
	return func(x *configExtras) { x.head = head }
}

// WithAcceptLanguage hands over the request's Accept-Language header: the
// language on the person's screen, which the viewer sends with the request.
// One of the things the editor's language is chosen from (lang.go).
func WithAcceptLanguage(h string) ConfigOption {
	return func(x *configExtras) { x.acceptLanguage = h }
}

// BuildConfigForNode resolves the node, presigns the fetch URL, and signs
// the JSON descriptor with HS256. `mode` selects "edit" or "view"; any
// value other than "edit" is treated as read-only and toggles the
// permissions block so OnlyOffice renders the document with toolbars
// disabled. `lang` is the language the request names, if any: the editor's
// language and region are the server's choice (EditorLocale, lang.go), of
// which that is one input.
func (s *Service) BuildConfigForNode(ctx context.Context, node *model.Node, user *model.User, lang, mode string, opts ...ConfigOption) (*EditorConfig, error) {
	var extras configExtras
	for _, o := range opts {
		o(&extras)
	}
	docURL, secret := s.settings(ctx)
	if docURL == "" || secret == "" {
		return nil, errors.New("onlyoffice: not configured")
	}
	if node == nil {
		return nil, errors.New("onlyoffice: nil node")
	}
	fileType := strings.TrimPrefix(strings.ToLower(path.Ext(node.Name)), ".")
	if fileType == "" {
		return nil, errors.New("onlyoffice: cannot determine file type")
	}
	docType := DocumentType(fileType)
	if docType == "" {
		return nil, fmt.Errorf("onlyoffice: unsupported file type %q", fileType)
	}

	// Sealed with the document's id (callback_trust.go): the callback acts only
	// on a key filex made for the document it names.
	key := s.keyFor(ctx, node)

	exp := time.Now().Add(s.FetchTTL).Unix()
	base := s.callbackBase(ctx)
	// The tenant the document's storage is in, signed into the fetch URL: the
	// fetch serves it only while that tenant still has the storage
	// (db.StampStands), not for the hour the URL lives whatever the platform
	// operator does with the storage meanwhile.
	var tenant int64
	if s.Store != nil {
		t, err := db.StorageStamp(ctx, s.Store, node.StorageID)
		if err != nil {
			return nil, fmt.Errorf("onlyoffice: the document's tenant: %w", err)
		}
		tenant = t
	}
	fetchURL := s.signedFetchURLBase(base, node.ID, exp, tenant, secret)
	callbackURL := fmt.Sprintf("%s/api/files/onlyoffice/callback?node=%d", base, node.ID)

	userID := "anon"
	userName := "anonymous"
	if user != nil {
		userID = strconv.FormatInt(user.ID, 10)
		userName = user.Email
	}

	effectiveMode := "edit"
	if mode != "" && mode != "edit" {
		effectiveMode = "view"
	}
	canEdit := effectiveMode == "edit"
	document := map[string]any{
		"key":      key,
		"title":    node.Name,
		"url":      fetchURL,
		"fileType": fileType,
		"permissions": map[string]any{
			"edit":     canEdit,
			"download": !extras.noDownload,
			"print":    true,
			"comment":  canEdit,
			"review":   canEdit,
		},
	}
	// A CSV opens without ONLYOFFICE's "Choose CSV options" dialog: its
	// encoding and delimiter, read from its first bytes, go in the config
	// (csv.go). A file that is not UTF-8 gets none, and the dialog asks.
	if fileType == "csv" && extras.head != nil {
		if o := OpenOptions(officesave.SniffCSV(extras.head)); o != nil {
			document["options"] = o
		}
	}
	// The editor's language and regional setting: the server's choice, for
	// every screen that opens it (lang.go, GitHub Discussion #93).
	loc := s.EditorLocale(ctx, user, lang, extras.acceptLanguage)
	body := map[string]any{
		"document":     document,
		"documentType": docType,
		"editorConfig": map[string]any{
			"callbackUrl": callbackURL,
			"user": map[string]any{
				"id":   userID,
				"name": userName,
			},
			"lang": loc.Lang,
			"mode": effectiveMode,
		},
	}
	if ec, ok := body["editorConfig"].(map[string]any); ok && loc.Region != "" {
		ec["region"] = loc.Region
	}

	token, err := signHS256(body, secret)
	if err != nil {
		return nil, fmt.Errorf("sign config: %w", err)
	}
	body["token"] = token
	// From here on a fetch for this document belongs to this opening, which is
	// what the editor's "Download failed" diagnosis compares against.
	s.noteOpened(node.ID)
	if canEdit && user != nil {
		s.noteOpener(key, user.ID)
	}
	// The version this editing session stands on (#184, session_base.go).
	if canEdit {
		s.noteBase(ctx, key, node)
	}

	return &EditorConfig{
		DocumentServerURL: docURL,
		Config:            body,
	}, nil
}

// SignedFetchURL returns an HMAC-signed URL the document server can use to
// pull document bytes from filex without authenticating.
//
// The URL embeds node id + expiry + sig=base64-url(HMAC-SHA256(secret, "n=<id>&exp=<exp>")).
func (s *Service) SignedFetchURL(nodeID, exp int64) string {
	_, secret := s.settings(context.Background())
	return s.signedFetchURL(nodeID, exp, secret)
}

func (s *Service) signedFetchURL(nodeID, exp int64, secret string) string {
	return s.signedFetchURLBase(s.callbackBase(context.Background()), nodeID, exp, 0, secret)
}

// signedFetchURLBase builds the fetch URL. tenant is the stamp the fetch is
// held to (db.StorageStamp), 0 for none; it is signed with the rest and
// carried as `ten`.
func (s *Service) signedFetchURLBase(base string, nodeID, exp, tenant int64, secret string) string {
	v := url.Values{}
	v.Set("n", strconv.FormatInt(nodeID, 10))
	v.Set("exp", strconv.FormatInt(exp, 10))
	if tenant > 0 {
		v.Set("ten", strconv.FormatInt(tenant, 10))
	}
	v.Set("sig", fetchSignatureIn(nodeID, exp, tenant, secret))
	return base + "/api/files/onlyoffice/fetch?" + v.Encode()
}

// VerifyFetchSignature validates a query against the fetch HMAC.
func (s *Service) VerifyFetchSignature(nodeID, exp int64, sig string) error {
	return s.VerifyFetchSignatureCtx(context.Background(), nodeID, exp, sig)
}

// VerifyFetchSignatureCtx is VerifyFetchSignature with the request context, so
// the secret is the one in force now.
func (s *Service) VerifyFetchSignatureCtx(ctx context.Context, nodeID, exp int64, sig string) error {
	return s.VerifyFetchSignatureIn(ctx, nodeID, exp, 0, sig)
}

// VerifyFetchSignatureIn is VerifyFetchSignatureCtx for a URL that carries a
// tenant stamp (`ten`, 0 when it carries none). The stamp is part of what is
// signed; whether the tenant still has the storage is the caller's to ask
// (db.StampStands), once it has the document's row.
func (s *Service) VerifyFetchSignatureIn(ctx context.Context, nodeID, exp, tenant int64, sig string) error {
	_, secret := s.settings(ctx)
	return verifyFetchIn(nodeID, exp, tenant, sig, secret)
}

// The two ways a fetch signature is refused. Callers tell them apart with
// errors.Is: an expired link and a wrong secret want different advice.
var (
	ErrSignatureExpired = errors.New("onlyoffice: signature expired")
	ErrBadSignature     = errors.New("onlyoffice: bad signature")
)

// verifyFetch is the one check a fetch signature gets, for a document and for
// the reverse-path probe alike.
func verifyFetch(nodeID, exp int64, sig, secret string) error {
	return verifyFetchIn(nodeID, exp, 0, sig, secret)
}

func verifyFetchIn(nodeID, exp, tenant int64, sig, secret string) error {
	if exp < time.Now().Unix() {
		return ErrSignatureExpired
	}
	want := fetchSignatureIn(nodeID, exp, tenant, secret)
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return ErrBadSignature
	}
	return nil
}

func fetchSignature(nodeID, exp int64, secret string) string {
	return fetchSignatureIn(nodeID, exp, 0, secret)
}

// fetchSignatureIn signs a fetch. A URL with no tenant stamp signs what it
// always did ("n=<id>&exp=<exp>"), so a single-tenant install's URLs and the
// reverse-path probe's are the same bytes as before.
func fetchSignatureIn(nodeID, exp, tenant int64, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "n=%d&exp=%d", nodeID, exp)
	if tenant > 0 {
		_, _ = fmt.Fprintf(mac, "&ten=%d", tenant)
	}
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// CallbackPayload is what the document server says on save / status
// transitions. See https://api.onlyoffice.com/editors/callback for the
// full schema; we use the fields filex actually needs.
//
// ⚠⚠ Read from the callback's VERIFIED token only (callbackFromToken,
// callback_trust.go), never from the body posted beside it: the route is
// public, and a body can say anything next to a token it was not built from.
type CallbackPayload struct {
	Key    string `json:"key"`
	Status int    `json:"status"`
	// URL is the saved document, on the document server: downloaded only from
	// its origin (callback_trust.go).
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
	// ChangesURL and History describe the session's changes. filex keeps
	// neither and never downloads ChangesURL; they are here so that whatever
	// reads them later reads the signed ones.
	ChangesURL string          `json:"changesurl,omitempty"`
	History    json.RawMessage `json:"history,omitempty"`
	// FileType is the type of the document at URL ("csv", "xlsx", ...). The
	// server saves in the document's own type by default
	// (`assemblyFormatAsOrigin`), in OOXML when that is off (filex 0.51,
	// callback_csv.go).
	FileType string `json:"filetype,omitempty"`
	// Users are the editors of the session: the user ids the editor config
	// named, filex account ids.
	Users []string `json:"users,omitempty"`
}

// Status codes per OnlyOffice callback spec.
const (
	StatusBeingEdited    = 1
	StatusReadyForSaving = 2
	StatusSavingError    = 3
	StatusClosedNoChange = 4
	StatusForceSave      = 6
	StatusForceSaveError = 7
)

// maxSavedBytes bounds what filex downloads as one saved document. It is far
// above what ONLYOFFICE saves; a variable for the tests.
var maxSavedBytes int64 = 2 << 30

// HandleCallback validates the JWT, downloads the saved version, and writes
// it back to storage.
//
// Returns the OnlyOffice expected JSON envelope.
//
// ⚠⚠ What it acts on is the signed callback and nothing else
// (callback_trust.go): the fields come from the verified token, the token has
// to be a callback (not an editor configuration, which every person who opens
// a document is handed, signed with the same secret), its key has to be one
// filex made for the document `?node=` names, and the saved document is
// fetched only from the document server's own origin. Until 0.54 the token's
// signature was the only check, and the fields came from the body.
func (s *Service) HandleCallback(r *http.Request, nodeID int64) (map[string]any, error) {
	docURL, secret := s.settings(r.Context())
	if docURL == "" || secret == "" {
		return nil, errors.New("onlyoffice: not configured")
	}
	// filex downloads the saved document itself, so from the address it
	// reaches the document server at (GitHub #143).
	serverURL, browserURL := s.serverBase(r.Context())
	body, err := io.ReadAll(io.LimitReader(r.Body, 1*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	defer r.Body.Close()

	// ⚠⚠ An UNSIGNED callback is refused (since 0.43.0): this route is public,
	// and anybody who could reach it could otherwise POST
	// {"status":2,"url":<their file>} with any node id. A document server with
	// JWT enabled always signs its callbacks (body `token`, or the
	// Authorization header); one without JWT cannot open filex's signed config
	// in the first place, so no working setup sends unsigned ones.
	tok, err := callbackToken(r, body)
	if err != nil {
		if errors.Is(err, errNotSigned) {
			return nil, fmt.Errorf("token: %w", err)
		}
		return nil, err
	}
	// The editors (`users`) are the SIGNED payload's too (callback_identity.go).
	p, err := callbackFromToken(tok, secret, time.Now())
	if err != nil {
		slog.Warn("onlyoffice callback refused: token", slog.Int64("node", nodeID), slog.String("why", err.Error()))
		return nil, fmt.Errorf("token: %w", err)
	}

	node, err := s.Store.GetNode(r.Context(), nodeID)
	if err != nil || node == nil {
		if p.Status != StatusReadyForSaving && p.Status != StatusForceSave {
			return map[string]any{"error": 0}, nil
		}
		return map[string]any{"error": 1, "message": "node not found"}, nil
	}
	// The key is the document's (callback_trust.go): a callback for another
	// document's session acts on nothing here.
	bound := s.KeyBelongsTo(r.Context(), keyOf(p), node)
	if !bound {
		slog.Warn("onlyoffice callback refused: the key is not this document's",
			slog.Int64("node", node.ID), slog.Int("status", p.Status))
	}

	// Status 1 (being edited) and 4 (closed no change) are no-ops - 4 ends
	// the session, and its record goes with it (session_base.go). Answered
	// {"error":0} whatever the key: the document server is not asked to retry
	// a status nothing is done for.
	if p.Status != StatusReadyForSaving && p.Status != StatusForceSave {
		answer := map[string]any{"error": 0}
		if bound {
			s.sessionOver(r.Context(), p, answer)
		}
		return answer, nil
	}
	if !bound {
		return map[string]any{"error": 1, "message": "the save is not for this document"}, nil
	}
	if p.URL == "" {
		return map[string]any{"error": 1, "message": "missing url"}, nil
	}
	// The document server names the saved document on the origin the
	// editor's session came in on - the browser's. With an internal address
	// set, it is moved onto that one; anywhere else is refused.
	savedURL, onServer := onDocumentServer(p.URL, serverURL, browserURL)
	if !onServer {
		slog.Warn("onlyoffice callback refused: "+errForeignSave.Error(),
			slog.Int64("storage", node.StorageID), slog.String("path", node.Path))
		return map[string]any{"error": 1, "message": errForeignSave.Error()}, nil
	}
	// writegate, before a byte is fetched: a save is a write like any other.
	//
	// ⚠⚠ A document opened before an app froze it (the signing app locks it
	// while signatures are collected) and saved after used to overwrite it —
	// measured {"error":0}, and the request died later as "the document
	// changed". The desktop's open-with working copy is the one reserved path
	// saved here (syspath.PutWorkCopy); anything else among filex's own (moved
	// to the trash mid-edit, say) is not written either.
	//
	// The message is a constant plus the app's name, never the path: see the
	// guard below for why this route does not echo paths.
	//
	// A draft (issue #71) is the other thing among filex's own saved here:
	// a new office document lives in its owner's drafts area until its first
	// save. The save is its OWNER's, and only theirs: the config this editor
	// session was opened with is handed out only to the draft's owner (their
	// ACL level on it is editor, everybody else's none — acl.Set), and this
	// callback is signed by the document server for that session's node.
	//
	// Inside a vault folder nothing is saved either (writegate.ErrVaultPath):
	// the lock view comes from the shared resolver, which knows the vaults
	// (see Service.ACL).
	target := writegate.Writes(node.Path).As(syspath.PutWorkCopy)
	if owner, ok := syspath.DraftOwner(node.Path); ok {
		target = writegate.Writes(node.Path).As(syspath.OwnDraft).By(owner)
	}
	if gerr := writegate.Check(s.aclResolver().Locks(r.Context(), node.StorageID), 0, target); gerr != nil {
		slog.Warn("onlyoffice callback refused",
			slog.Int64("storage", node.StorageID),
			slog.String("path", node.Path),
			slog.String("why", gerr.Error()))
		return gateRefusal(gerr), nil
	}
	drv, err := s.StorageResolver(node.StorageID)
	if err != nil {
		return map[string]any{"error": 1, "message": "no driver"}, nil
	}
	writer, ok := drv.(storage.Writer)
	if !ok {
		return map[string]any{"error": 1, "message": "storage not writable"}, nil
	}
	// #184: the person chose the outside version over this session's edits
	// (session_base.go). Nothing is written, and the document server is told
	// the save went well - it was answered.
	if s.dropped(r.Context(), node, keyOf(p)) {
		slog.Info("onlyoffice callback: save dropped, the person kept the outside version",
			slog.Int64("storage", node.StorageID), slog.String("path", node.Path))
		answer := map[string]any{"error": 0}
		s.sessionOver(r.Context(), p, answer)
		return answer, nil
	}

	// The document server saves in the clear, and the folder may have been
	// encrypted while the document was open: nothing of it is written then,
	// not beside the document either (internal/plaindoor).
	door := plaindoor.Door{Store: s.Store, Resolve: plaindoor.Resolver(s.StorageResolver)}
	if err := door.Upload(r.Context(), node.StorageID, node.Path, []byte("PK\x03\x04")); plaindoor.Refused(err) {
		s.refuseSave(r.Context(), node, s.sessionEditors(keyOf(p), p.Users), strings.ToLower(strings.TrimSpace(p.FileType)), notWritten(refusedEncrypted, nil))
		return map[string]any{"error": 1, "message": "the folder is end-to-end encrypted"}, nil
	} else if err != nil {
		slog.Warn("onlyoffice callback: encrypted folder lookup failed",
			slog.Int64("storage", node.StorageID), slog.String("path", node.Path), slog.Any("err", err))
		return map[string]any{"error": 1, "message": "could not tell whether the folder is encrypted"}, nil
	}

	req, err := http.NewRequestWithContext(r.Context(), "GET", savedURL, nil)
	if err != nil {
		return map[string]any{"error": 1, "message": "fetch saved doc: bad url"}, nil
	}
	resp, err := savedClient(serverURL).Do(req)
	if err != nil {
		if errors.Is(err, errForeignSave) {
			slog.Warn("onlyoffice callback refused: a redirect off the document server",
				slog.Int64("storage", node.StorageID), slog.String("path", node.Path))
			return map[string]any{"error": 1, "message": errForeignSave.Error()}, nil
		}
		return map[string]any{"error": 1, "message": "fetch saved doc: " + err.Error()}, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return map[string]any{"error": 1, "message": "fetch saved doc http " + strconv.Itoa(resp.StatusCode)}, nil
	}

	// What is written, and how long it is: the document server's bytes as
	// they come, except for a CSV (filex 0.51, callback_csv.go), which is
	// only ever written as CSV text in the file's own dialect, and a save in
	// another format than the file's (callback_format.go), which is written
	// beside the file and never over it.
	if resp.ContentLength > maxSavedBytes {
		s.refuseSave(r.Context(), node, s.sessionEditors(keyOf(p), p.Users), strings.ToLower(strings.TrimSpace(p.FileType)), savedTooLarge())
		return map[string]any{"error": 1, "message": "the saved document is too large"}, nil
	}
	// One that does not say how long it is stops there.
	resp.Body = http.MaxBytesReader(nil, resp.Body, maxSavedBytes)
	var saved io.Reader = resp.Body
	savedSize := resp.ContentLength
	want, got := officesave.DocExt(node.Name), strings.ToLower(strings.TrimSpace(p.FileType))
	switch {
	case want == "csv":
		data, err := s.csvSave(r.Context(), drv, node, resp.Body, got)
		if nw, ok := asNotWritten(err); ok {
			s.refuseSave(r.Context(), node, s.sessionEditors(keyOf(p), p.Users), got, nw)
			return map[string]any{"error": 1, "message": "the saved document is not a CSV"}, nil
		}
		if err != nil {
			return map[string]any{"error": 1, "message": "fetch saved doc"}, nil
		}
		saved, savedSize = bytes.NewReader(data), int64(len(data))
	case got != "" && got != want:
		if !officesave.BesideFormats[got] {
			s.refuseSave(r.Context(), node, s.sessionEditors(keyOf(p), p.Users), got, notWritten(refusedOtherType, srvtextVars("format", officesave.FormatName(got), "ext", want)))
			return map[string]any{"error": 1, "message": "the saved document is not in a format filex keeps"}, nil
		}
		answer, err := s.saveBeside(r.Context(), drv, writer, node, resp.Body, resp.ContentLength, got, keyOf(p), p.Users)
		if nw, ok := asNotWritten(err); ok {
			s.refuseSave(r.Context(), node, s.sessionEditors(keyOf(p), p.Users), got, nw)
			return map[string]any{"error": 1, "message": "the saved document is not what it says it is"}, nil
		}
		s.sessionOver(r.Context(), p, answer)
		return answer, nil
	}

	// ⚠⚠ #184: never over a version this session did not see. The file
	// changed since the session opened it (another save, a sync client, an
	// agent): the save goes BESIDE it as a conflict copy and the editors are
	// told (session_base.go). Asked here, right before the write, with the
	// bytes in hand.
	conflict := func() (map[string]any, error) {
		answer, err := s.saveConflict(r.Context(), drv, writer, node, saved, savedSize, keyOf(p), p.Users)
		if nw, ok := asNotWritten(err); ok {
			s.refuseSave(r.Context(), node, s.sessionEditors(keyOf(p), p.Users), got, nw)
			return map[string]any{"error": 1, "message": "the document changed while it was edited"}, nil
		}
		s.sessionOver(r.Context(), p, answer)
		return answer, nil
	}
	if s.verdict(r.Context(), drv, node, keyOf(p)) == SaveStale {
		return conflict()
	}

	// ⚠⚠ The save is written over the document only while one of its editors
	// may still change it: account on, tenant still reaching the storage,
	// files.modify there (anEditorMayChange). The callback is signed by the
	// document server, not by a person, and an editor can stay open for hours
	// - long enough for the platform operator to move the storage to another
	// tenant, or for the person's access to go. Before 0.59 nothing here asked.
	if editors := s.sessionEditors(keyOf(p), p.Users); !s.anEditorMayChange(r.Context(), node, editors) {
		s.refuseSave(r.Context(), node, editors, got, notWritten(refusedNoModify, nil))
		return map[string]any{"error": 1, "message": "nobody in this session may change the document any more"}, nil
	}
	// Saving back onto a name that has since become a folder would leave `X`
	// and `X/…` side by side on an object store (storage.ErrKindConflict).
	if err := storage.EnsureFileTarget(r.Context(), drv, node.Path); err != nil {
		return map[string]any{"error": 1, "message": "write back: " + err.Error()}, nil
	}
	// The last moment at which the bytes this save is about to replace still
	// exist -- see writehook/overwrite.go.
	//
	// ⚠⚠ The message handed back to the document server is a CONSTANT, never
	// the guard error itself. That error wraps the driver error and the
	// storage-relative path, and this callback sits on the PUBLIC route block
	// -- a caller should never be able to walk ?node=1,2,3... and read path
	// fragments back out of every tenant's storage. The detail still has to
	// reach an operator, so it goes to the log, the same shape every other
	// guarded site uses.
	//
	// And the verdict once more: another write of the file may have been
	// running when it was asked above.
	done, err := writehook.Overwrite(r.Context(), node.StorageID, node.Path, func(ctx context.Context) error {
		if s.verdict(ctx, drv, node, keyOf(p)) == SaveStale {
			return errStale
		}
		return nil
	})
	defer done()
	if errors.Is(err, errStale) {
		return conflict()
	}
	if err != nil {
		slog.Warn("onlyoffice callback refused: snapshot",
			slog.Int64("storage", node.StorageID),
			slog.String("path", node.Path),
			slog.String("err", err.Error()))
		return map[string]any{"error": 1, "message": "could not preserve the existing file"}, nil
	}
	wctx, err := filesum.Write(r.Context(), writer, node.Path, saved, savedSize)
	if err != nil {
		var over *http.MaxBytesError
		if errors.As(err, &over) {
			s.refuseSave(r.Context(), node, s.sessionEditors(keyOf(p), p.Users), got, savedTooLarge())
		}
		return map[string]any{"error": 1, "message": "write back: " + err.Error()}, nil
	}

	// ⚠ The driver Stat has to land on the row BEFORE the gate below runs, and
	// the etag is the reason. search.ContentFingerprint prefers the etag, and
	// the index re-extracts a document's text only when that fingerprint
	// drifted — so indexing while the row still carries the pre-edit etag
	// would re-index the metadata and leave the OLD TEXT searchable, which is
	// most of the symptom this write is fixing. It is also the only place the
	// backend's own mtime is available.
	size, mime := node.Size, node.Mime
	if obj, err := drv.Stat(r.Context(), node.Path); err == nil {
		_ = s.Store.UpdateNodeMeta(wctx, node.ID, obj.Size, obj.Mime, obj.Etag, obj.Mtime)
		size, mime = obj.Size, obj.Mime
		// The session's own save is the version it stands on now: a second
		// save of it (a force save, then the last) is not "stale".
		s.advanceBase(r.Context(), keyOf(p), node, obj)
	}

	s.announceSave(wctx, node, size, mime, p.Status)

	answer := map[string]any{"error": 0}
	s.sessionOver(r.Context(), p, answer)
	return answer, nil
}

// announceSave runs the shared post-write gate for a revision that has just
// landed on storage: node row, search index, thumbnail, realtime frame,
// canonical `file.updated` event and the antivirus scan.
//
// # Immediate or debounced, and why the status code decides
//
// The browser's text editor cannot tell a mid-session Ctrl+S from the last
// one, so it approximates the end of an editing session with a timer. The
// document server does not make filex guess — it says which kind of save this
// is, and the two kinds want opposite answers:
//
//	status 2 (ready for saving) — every editor has CLOSED the document and the
//	  server has assembled the final revision, which it posts about ten seconds
//	  later. It arrives once per editing session, after the editing is over, and
//	  the bytes are final. That is the shape of an upload, so it is scanned like
//	  one: deferring it would buy no coalescing at all and would leave the
//	  finished document unscanned for up to a full save window.
//
//	status 6 (force save) — an INTERIM save with the document still open. filex
//	  never asks for one and the document server does not send them by default
//	  (`autoAssembly` is off), but an operator can switch them on, and then they
//	  repeat for as long as somebody keeps the document open. That is the shape
//	  of a Ctrl+S burst, so it takes the same debounced window: one scan per
//	  file per window, reading the file as it stands when the scan finally runs.
//
// A session with force-save enabled therefore costs one scan per window while
// it is open, plus one immediate scan of the final revision when it closes.
// ⚠ That last one is deliberate belt-and-braces: it is what covers a session
// whose interim scan has not come due yet, and a document server that dies
// mid-session never sends status 2 at all, which is exactly when the debounced
// scan of the interim bytes is the only one there will ever be.
func (s *Service) announceSave(ctx context.Context, node *model.Node, size int64, mime string, status int) {
	st, err := s.Store.GetStorage(ctx, node.StorageID)
	if err != nil || st == nil {
		// The bytes are on storage and the row is refreshed; only the fan-out
		// is lost. Warn rather than fail the callback — telling the document
		// server the save failed would make it retry a write that succeeded.
		slog.Warn("onlyoffice callback: storage row for the post-write gate",
			slog.Int64("storage", node.StorageID),
			slog.String("path", node.Path))
		return
	}
	sy := s.syncer()
	if status == StatusForceSave {
		sy.WriteSaved(ctx, st, node.Path, size, mime)
		return
	}
	sy.Write(ctx, st, node.Path, size, mime)
}

// DocumentType returns "word", "cell", "slide", or "" for an extension.
//
// Matches the official OnlyOffice mapping. If the extension is unknown we
// return "" so callers can 415. The table is internal/editkind's, where the
// rule "which files open in the document server" is decided once and
// published to the clients (`capabilities.edit_kinds`, filex #211).
func DocumentType(ext string) string { return editkind.DocumentType(ext) }
