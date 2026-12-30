package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/basepath"
	"github.com/brf-tech/filex/backend/internal/captcha"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/mailer"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/shortlink"
	"github.com/brf-tech/filex/backend/internal/spancount"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/templates"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
)

// Drop serves the public file-drop (upload link) endpoints — the inverse of
// the Share download link. A visitor with a /d/{token} link can drop one or
// more files INTO the linked folder without an account and, critically,
// without ever seeing, listing or downloading the folder's existing contents
// ("blind drop"). The target folder is resolved server-side from the token;
// the anonymous client can never influence the destination path.
type Drop struct {
	// Templates renders the pages (internal/templates); nil = filex's own.
	Templates *templates.Renderer
	// ACL, when wired, closes a link whose creator may no longer make it
	// (link_creator.go). Nil in tests built by hand: every link answers.
	ACL       *acl.Resolver
	Store     db.Store
	Manager   *Manager
	Service   *share.Service
	Notify    notify.Service
	Mailer    *mailer.Service
	PublicURL string
	limiter   *ipLimiter
	// Branding resolves the public pages' identity (wiring:e1). Nil-safe.
	Branding *BrandingSource
	// DefaultLocale is the fallback language for the drop pages — used when
	// the visitor's browser asks for neither of the two we ship. Same
	// contract as Share.DefaultLocale; see publicLocale.
	DefaultLocale string
	// Tenants resolves which origin the owner-notification e-mail links to.
	Tenants tenanturl.Resolver
	// Shell is the SPA document a JavaScript browser gets at /d/{token}; the
	// page in this file is the no-JS answer behind it. nil (frontend not
	// bundled) means every visitor gets the Go page. See public_shell.go.
	Shell http.Handler
	// Captcha is the bot check on the upload (`file_request`: a pass from
	// POST /api/public/d/{token}/captcha) and on the PIN (`share_password`).
	// The no-JavaScript page cannot carry it and says so while either is
	// protected. Nil = none.
	Captcha *Captcha

	// parts holds the uploads arriving in parts (drop_chunked.go), made on
	// first use.
	partsOnce sync.Once
	parts     *dropUploads
}

// AttachCaptcha wires the bot check.
func (h *Drop) AttachCaptcha(c *Captcha) { h.Captcha = c }

// AttachShell wires the SPA document served to JavaScript browsers.
func (h *Drop) AttachShell(shell http.Handler) { h.Shell = shell }

// AttachTenants wires the shared per-request origin resolver (internal/tenanturl).
func (h *Drop) AttachTenants(rv tenanturl.Resolver) { h.Tenants = rv }

// AttachBranding wires the shared branding source (wiring:e1).
func (h *Drop) AttachBranding(b *BrandingSource) { h.Branding = b }

// AttachLocale sets the fallback language for the drop pages.
func (h *Drop) AttachLocale(def string) { h.DefaultLocale = def }

// AttachACL wires the permission resolver: a file request closes when its
// creator may no longer make one, and the creator's blocked file types apply
// to what is dropped (link_creator.go).
func (h *Drop) AttachACL(r *acl.Resolver) { h.ACL = r }

// ownerLocale resolves the language for everything a drop sends to the folder
// owner - the bell notification, the webhook v2 payload, the owner e-mail and
// the NOT.txt written beside the files.
//
// It is deliberately NOT the uploader's language: a drop link is opened by an
// anonymous visitor who has no account and therefore no stored locale, and the
// owner is the only person who reads any of it. Falls back to the instance
// default (FILEX_DEFAULT_LOCALE) when the owner never picked one.
func (h *Drop) ownerLocale(ctx context.Context, sh *model.Share) string {
	owner := ""
	if sh != nil && sh.CreatedBy != nil && h.Store != nil {
		if u, err := h.Store.GetUser(ctx, *sh.CreatedBy); err == nil && u != nil {
			owner = u.Locale
		}
	}
	// ⚠ Resolved here, once, against what the server catalogue speaks: an
	// owner set to a language pack's `es` gets Spanish (it got the Turkish
	// branch before), and one whose pack was since removed gets the instance
	// default rather than a language nothing can render.
	return srvtext.Pick(owner, h.DefaultLocale)
}

// chrome computes the branded page fragments for one request (wiring:e1).
func (h *Drop) chrome(r *http.Request) publicChrome { return publicChromeFor(h.Branding, r) }

// pub resolves the language, string table, chrome and footer for one public
// drop request — the same single-language contract Share.pub keeps.
func (h *Drop) pub(r *http.Request) (string, map[string]string, publicChrome, template.HTML) {
	return publicPageLang(h.Branding, r, h.DefaultLocale)
}

// NewDrop constructs the file-drop handler. mgr provides the shared ingest
// path (IngestFile / EnsureDir); notify + mailer are optional (nil disables
// that channel).
func NewDrop(store db.Store, mgr *Manager, svc *share.Service, nf notify.Service, ml *mailer.Service, publicURL string) *Drop {
	d := &Drop{
		Store:     store,
		Manager:   mgr,
		Service:   svc,
		Notify:    nf,
		Mailer:    ml,
		PublicURL: strings.TrimRight(publicURL, "/"),
		Tenants:   tenanturl.New(store, publicURL, false),
		limiter:   newIPLimiter(40, time.Hour),
	}
	// An upload in parts holds staging the sweeper has no row for: it asks
	// the drop before it takes one, and lets it end its idle uploads.
	if mgr != nil && mgr.Staged != nil {
		mgr.Staged.AttachTenant(d)
	}
	return d
}

// ─────────────────── limits / settings ───────────────────

// dropSettings mirrors the JSON blob persisted on a drop share (the
// "Gelişmiş" (Advanced) options from the create modal). Zero fields fall back
// to the defaults below.
type dropSettings struct {
	MaxFiles      int      `json:"max_files"`
	MaxFileSizeMB int      `json:"max_file_size_mb"`
	AllowedExt    []string `json:"allowed_ext"`
	AskName       bool     `json:"ask_name"`
}

const (
	dropDefaultMaxFiles      = 20
	dropDefaultMaxFileSizeMB = 500
)

// parseDropSettings decodes the persisted blob, applying defaults for any
// unset field. A nil/empty blob means "no advanced options" → ask for a name
// and use the default caps.
func parseDropSettings(raw *string) dropSettings {
	ds := dropSettings{MaxFiles: dropDefaultMaxFiles, MaxFileSizeMB: dropDefaultMaxFileSizeMB, AskName: true}
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return ds
	}
	var parsed dropSettings
	if err := json.Unmarshal([]byte(*raw), &parsed); err != nil {
		return ds
	}
	if parsed.MaxFiles > 0 {
		ds.MaxFiles = parsed.MaxFiles
	}
	if parsed.MaxFileSizeMB > 0 {
		ds.MaxFileSizeMB = parsed.MaxFileSizeMB
	}
	ds.AllowedExt = normalizeExts(parsed.AllowedExt)
	ds.AskName = parsed.AskName
	return ds
}

// normalizeExts lowercases, strips a leading dot and drops blanks so the
// allowlist compares cleanly against filepath extensions.
func normalizeExts(in []string) []string {
	var out []string
	for _, e := range in {
		e = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(e), ".")))
		if e != "" {
			out = append(out, e)
		}
	}
	return out
}

// extAllowed reports whether name's extension is in the (already-normalized)
// allowlist. An empty allowlist allows everything.
func extAllowed(name string, allow []string) bool {
	if len(allow) == 0 {
		return true
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	for _, a := range allow {
		if a == ext {
			return true
		}
	}
	return false
}

// ─────────────────── GET /d/{token} — render page ───────────────────

// Page renders the public upload UI (or a PIN gate). Mirrors the download
// side's /s/{token}: a PIN-protected drop shows the PIN form first; once the
// PIN is accepted (via POST) the uploader page is rendered with the PIN
// embedded so the browser's upload carries it.
func (h *Drop) Page(w http.ResponseWriter, r *http.Request) {
	// A browser gets the branded public surface, which sends one that cannot
	// run it back here with ?nojs=1; everything else falls through to the
	// page below (public_shell.go says why).
	if wantsPublicShell(r, h.Shell) {
		h.Shell.ServeHTTP(w, withShellPage(r, h.Store, h.ACL, h.Tenants.MultiTenant, h.DefaultLocale, "file_request"))
		return
	}
	tok := pathParam(r, "token")
	sh, ok := h.resolveKind(w, r, tok)
	if !ok {
		return
	}
	// The bot check runs in the browser: this page cannot carry it, so while
	// the upload (or the PIN it would ask for) is protected it says so rather
	// than offer a form that cannot succeed.
	locked := sh.PinHash != "" && !shareUnlocked(h.Service, r, sh)
	if h.Captcha.Protected(r.Context(), captcha.FormFileRequest) ||
		(locked && h.Captcha.Protected(r.Context(), captcha.FormSharePassword)) {
		h.renderDropError(w, r, http.StatusUnprocessableEntity, "captcha_js")
		return
	}
	// ⚠ An unlock cookie counts as having answered the PIN — the visitor may
	// have entered it in the SPA shell before falling back here.
	if locked {
		// GET otherwise shows the PIN form; the accepted uploader page is
		// reachable via a successful POST (see Upload) or the cookie.
		h.renderDropPinForm(w, r, sh, tok, "")
		return
	}
	h.renderUploader(w, r, tok, sh, "")
}

// ─────────────────── POST /d/{token} — PIN submit or upload ───────────────────

// Upload handles two POST shapes on the same URL:
//   - multipart/form-data (files present) → the actual drop.
//   - urlencoded PIN form submit → validate the PIN and render the uploader.
func (h *Drop) Upload(w http.ResponseWriter, r *http.Request) {
	tok := pathParam(r, "token")
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		h.handleDrop(w, r, tok)
		return
	}
	// PIN form submit.
	sh, ok := h.resolveKind(w, r, tok)
	if !ok {
		return
	}
	if sh.PinHash != "" && h.Captcha.Protected(r.Context(), captcha.FormSharePassword) {
		h.renderDropError(w, r, http.StatusUnprocessableEntity, "captcha_js")
		return
	}
	_ = r.ParseForm()
	pin := r.PostForm.Get("pin")
	// ⚠ The counted gate, not Service.Resolve: a file-request PIN was
	// guessable at the speed of HTTP until the lock moved onto the share row
	// (internal/share/pin.go).
	switch err := h.Service.CheckPIN(r.Context(), sh, pin); {
	case errors.Is(err, share.ErrLocked):
		h.renderDropPinForm(w, r, sh, tok, "pin_locked")
		return
	case errors.Is(err, share.ErrPinBusy):
		h.renderDropPinForm(w, r, sh, tok, pinBusy)
		return
	case err != nil:
		h.renderDropPinForm(w, r, sh, tok, "pin_wrong")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: share.CookieName(sh.Token), Value: h.Service.MintUnlock(sh.Token),
		Path: basepath.CookiePath(r.Context()), HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode,
		MaxAge: int(share.UnlockTTL().Seconds()),
	})
	h.renderUploader(w, r, tok, sh, pin)
}

// dropRefusalText is the sentence each refusal of an upload is said with.
//
// ⚠⚠ Why the answer carries words and not only a code: the JavaScript page
// (packages/core PublicRequestBody) had nothing to say for a code it did not
// know, so a file the link does not accept came back as "The app returned an
// error" — the APP PLUGIN runtime's sentence, on a page that has no app on it
// (QA, 2026-09-21). The server already has every one of these sentences, in
// every language a pack gives it (`server.public.*`, the same ones the
// no-JavaScript page's script uses), so it says them here once and every
// client shows `message` as it is. A code missing from this map still gets
// the generic sentence rather than nothing.
var dropRefusalText = map[string]string{
	"rate_limited":        "server.public.drop_err_rate",
	"locked":              "server.public.pin_locked",
	"busy":                "server.login.busy",
	"bad_pin":             "server.public.drop_err_bad_pin",
	"not_found":           "server.public.err_drop_notfound_body",
	"folder_missing":      "server.public.err_drop_notfound_body",
	"not_a_drop_link":     "server.public.err_drop_notdrop_body",
	"expired":             "server.public.err_drop_expired_body",
	"no_files":            "server.public.drop_err_no_files",
	"too_many_files":      "server.public.drop_err_too_many",
	"exceeds_remaining":   "server.public.drop_err_too_many",
	"file_too_large":      "server.public.drop_err_large_any",
	"ext_not_allowed":     "server.public.drop_err_ext_any",
	"file_not_allowed":    "server.public.drop_err_not_allowed",
	"storage_error":       "server.public.drop_err_storage",
	"storage_unavailable": "server.public.drop_err_storage",
	"quota_exceeded":      "server.public.drop_err_quota",
	"name_too_long":       "server.public.drop_err_name_long",
	// A FILE's name (task #238): one no door may create (leafname), and
	// one longer than the folder's storage holds.
	"bad_name":           "server.public.drop_err_bad_name",
	"file_name_too_long": "server.public.drop_err_file_name_long",
	// A key file or `.fxe` the link creator may not create (refusesE2E): to
	// the visitor, a file the link does not take.
	"e2e_not_allowed": "server.public.drop_err_ext_any",
	// Bytes that are not the ones the page declared (upload_checksum.go).
	"checksum_mismatch": "server.error.checksum_mismatch",
	"checksum_invalid":  "server.error.checksum_invalid",
}

// refuse answers a refused upload: the code a script can branch on, and the
// sentence (`message`) a person reads, in the visitor's language.
func (h *Drop) refuse(w http.ResponseWriter, r *http.Request, status int, body map[string]any) {
	code, _ := body["error"].(string)
	key, ok := dropRefusalText[code]
	if !ok {
		key = "server.public.drop_err_generic"
	}
	lang := publicLocale(r, h.DefaultLocale)
	switch code {
	case "too_many_files":
		n, _ := body["max_files"].(int)
		body["message"] = srvtext.Plural(lang, key, n, nil)
	case "exceeds_remaining":
		n, _ := body["remaining"].(int)
		body["message"] = srvtext.Plural(lang, key, n, nil)
	case "file_too_large":
		body["message"] = srvtext.Text(lang, key, srvtext.Vars{"mb": fmt.Sprint(body["max_file_size_mb"])})
	case "name_too_long":
		body["message"] = srvtext.Text(lang, key, srvtext.Vars{"max": fmt.Sprint(body["name_max"])})
	default:
		body["message"] = srvtext.Text(lang, key, nil)
	}
	writeJSON(w, status, body)
}

// refuseChecksum is the package's refuseChecksum in the shape this page reads.
func (h *Drop) refuseChecksum(w http.ResponseWriter, r *http.Request, status int, err error) bool {
	var mismatch *filesum.MismatchError
	switch {
	case errors.As(err, &mismatch):
		h.refuse(w, r, status, map[string]any{"error": "checksum_mismatch", "code": codeChecksumMismatch})
	case errors.Is(err, filesum.ErrBadDeclared):
		h.refuse(w, r, http.StatusBadRequest, map[string]any{"error": "checksum_invalid", "code": codeChecksumInvalid})
	default:
		return false
	}
	return true
}

// refuseOverCap answers an upload the link's total cap has no room for:
// remaining is what the cap leaves. None left is an ended link (410); some is
// "send fewer" (422).
func (h *Drop) refuseOverCap(w http.ResponseWriter, r *http.Request, remaining int) {
	if remaining <= 0 {
		h.refuse(w, r, http.StatusGone, map[string]any{"error": "expired"})
		return
	}
	h.refuse(w, r, http.StatusUnprocessableEntity, map[string]any{"error": "exceeds_remaining", "remaining": remaining})
}

// dropWriteCeiling bounds a drop's writes once its request has fully arrived
// and no longer ends with the client: a storage that stopped answering must
// not hold the work for ever.
const dropWriteCeiling = 2 * time.Hour

// handleDrop processes the actual multipart upload: enforce limits, write each
// file into a fresh per-submission subfolder, notify the owner. Returns JSON
// so the page's uploader script can show progress/success. It NEVER lists or
// returns existing folder contents.
//
// ⚠ Its rules live in the helpers below (openDropLink, checkDropFiles,
// dropUploader, submissionFolder, deliverDrop), and a file request's chunked
// upload (drop_chunked.go) asks the same ones: a link holds a file to one set
// of rules whichever way it arrives.
func (h *Drop) handleDrop(w http.ResponseWriter, r *http.Request, tok string) {
	// Rate-limit anonymous writers per source IP.
	if !h.limiter.allow(clientIP(r)) {
		h.refuse(w, r, http.StatusTooManyRequests, map[string]any{"error": "rate_limited"})
		return
	}
	// The bot check's pass, before a byte of the body is read: it was earned
	// on POST /api/public/d/{token}/captcha (a refusal sent while a multipart
	// body is still arriving cannot be read by the browser), it names this
	// link, and it is spent here.
	if !h.Captcha.GateDropUpload(w, r, tok) {
		return
	}
	// Spilled multipart temp files outlive the response unless dropped here —
	// see the note in AI.Upload. Anonymous drops make this the easiest surface
	// to fill a disk from, so the cleanup runs even for rejected bodies.
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		h.refuse(w, r, http.StatusBadRequest, map[string]any{"error": "bad multipart"})
		return
	}
	// ⚠⚠ Everything the visitor sent has arrived. What is left is the
	// server's own work, above all writing the files to the storage one after
	// another, and for a large drop into an object store that outlasts a
	// proxy's wait (Cloudflare gives up at 100 s, nginx at 60 s). The proxy's
	// hang-up cancelled the request, and the write loop stopped between two
	// files: half the drop landed, the visitor was told none of it had, and a
	// retry made a second submission of it. From here on the request's
	// cancellation no longer stops the work; a ceiling still bounds it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), dropWriteCeiling)
	defer cancel()
	r = r.WithContext(ctx)
	r, l, ok := h.openDropLink(w, r, tok, r.FormValue("pin"), true)
	if !ok {
		return
	}

	files := r.MultipartForm.File["file[]"]
	if len(files) == 0 {
		files = r.MultipartForm.File["file"]
	}
	sizes := make([]int64, len(files))
	for i, fh := range files {
		sizes[i] = fh.Size
	}
	// `name[]` carries each name as the person's browser had it
	// (upload_names.go).
	names, ok := h.checkDropFiles(w, r, l, uploadRawNames(r.MultipartForm, files), sizes, 0)
	if !ok {
		return
	}
	uploaderName, ok := h.dropUploader(w, r, r.FormValue("uploader_name"))
	if !ok {
		return
	}
	sub, subRel := h.submissionFolder(r.Context(), l, uploaderName)
	// Who may encrypt, for the link creator — before the submission folder or
	// a byte is written (e2e_policy_gate.go).
	if h.refusesE2E(w, r, l.sh, l.st, subRel, names) {
		return
	}
	if _, err := verifyDeclaredParts(r.MultipartForm, files); err != nil {
		if !h.refuseChecksum(w, r, http.StatusUnprocessableEntity, err) {
			h.failWrite(w, r, err, "checksum", nil, "", 0)
		}
		return
	}
	h.deliverDrop(w, r, l, sub, subRel, uploaderName, r.FormValue("note"), len(files),
		func(ctx context.Context, i int) (*model.Node, error) {
			src, err := files[i].Open()
			if err != nil {
				return nil, err
			}
			defer src.Close()
			return h.Manager.IngestFile(ctx, l.st, subRel, names[i], src, files[i].Size)
		})
}

// dropLink is a file request that has passed every rule standing before its
// files are looked at (openDropLink): the link, the folder it fills, that
// folder's storage and the link's own limits.
type dropLink struct {
	sh   *model.Share
	node *model.Node
	st   *model.Storage
	ds   dropSettings
}

// openDropLink holds a request to every rule of a file request that comes
// before its files: a link of the upload door, not expired, whose creator may
// still make one, answered (its PIN, when askPIN), a folder that is still
// there, on a storage that takes writes. It answers a refusal itself.
//
// The request it returns bills the bytes to the link's creator and marks them
// as having arrived from outside; every write of the upload goes through it.
//
// askPIN is false only for the later calls of a chunked upload, whose begin
// asked it (drop_chunked.go): the upload id it holds is what proves it.
func (h *Drop) openDropLink(w http.ResponseWriter, r *http.Request, tok, pin string, askPIN bool) (*http.Request, *dropLink, bool) {
	// The upload door: only a file request writes here (linkAt).
	sh, err := linkAt(r.Context(), h.Store, tok, model.DoorUpload)
	switch {
	// ⚠ Named, not folded into not_found: whoever is holding this token can
	// already open it at /s/, so saying "that is a download link" tells them
	// nothing they do not have — and it is the difference between a caller
	// fixing their URL and a caller filing a bug.
	case errors.Is(err, errWrongDoor):
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_a_drop_link"})
		return r, nil, false
	case err != nil:
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_found"})
		return r, nil, false
	}
	if sh.IsExpired(time.Now()) {
		h.refuse(w, r, http.StatusGone, map[string]any{"error": "expired"})
		return r, nil, false
	}
	// A file request whose creator may no longer make one closes
	// (link_creator.go): the same answer as an unknown token.
	if !linkCreatorAllows(r.Context(), h.ACL, h.Store, sh, h.Tenants.MultiTenant) {
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_found"})
		return r, nil, false
	}
	// The PIN may be in the form (the no-JS page embeds it) or already
	// answered on this browser (the SPA's cookie). One gate, counted.
	if askPIN && !shareUnlocked(h.Service, r, sh) {
		// A PIN in the form cannot carry the bot check: while the PIN is
		// protected, it is answered on /api/public/d/{token}/pin only.
		if h.Captcha.Protected(r.Context(), captcha.FormSharePassword) {
			writeCaptchaRefusal(w, r, captcha.Result{Status: captcha.StatusInvalid, Reason: captcha.ReasonMissingToken})
			return r, nil, false
		}
		switch err := h.Service.CheckPIN(r.Context(), sh, pin); {
		case errors.Is(err, share.ErrLocked):
			h.refuse(w, r, http.StatusTooManyRequests, map[string]any{"error": "locked"})
			return r, nil, false
		case errors.Is(err, share.ErrPinBusy):
			w.Header().Set("Retry-After", "3")
			h.refuse(w, r, http.StatusServiceUnavailable, map[string]any{"error": "busy"})
			return r, nil, false
		case err != nil:
			h.refuse(w, r, http.StatusUnauthorized, map[string]any{"error": "bad_pin"})
			return r, nil, false
		}
	}

	// Bill the bytes to the person whose link this is. The uploader is
	// anonymous by design, but the files land in the link creator's storage,
	// so they are the link creator's bytes. Without this, the public drop
	// would be the one write surface with no owner and therefore no quota —
	// a way to fill somebody's disk for free. Set on the request context so
	// EnsureDir and every IngestFile below inherit it.
	if sh.CreatedBy != nil && *sh.CreatedBy > 0 {
		r = r.WithContext(quotastore.WithOwner(r.Context(), *sh.CreatedBy))
	}
	// …and mark the row as having ARRIVED FROM OUTSIDE. Ownership and origin
	// are two different facts and this is the one place they come apart: the
	// link's creator owns the file (they asked for it, it is in their storage,
	// it is on their quota) but they did not put it there. The person who did
	// is anonymous by design — no user row is invented for them, so the mark
	// is the only honest way for the row to say "somebody else handed this in".
	r = r.WithContext(quotastore.WithExternalOrigin(r.Context()))

	// Resolve the target folder + storage server-side. The uploader supplies
	// NONE of this — the destination is fixed by the token.
	node, err := h.Store.GetNode(r.Context(), sh.NodeID)
	if err != nil || node == nil || node.Type != model.NodeTypeDirectory {
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "folder_missing"})
		return r, nil, false
	}
	st, err := h.Store.GetStorage(r.Context(), node.StorageID)
	if err != nil || st == nil {
		h.refuse(w, r, http.StatusInternalServerError, map[string]any{"error": "storage_error"})
		return r, nil, false
	}
	if st.ReadOnly {
		h.refuse(w, r, http.StatusForbidden, map[string]any{"error": "read_only"})
		return r, nil, false
	}
	// A link made before the folder was encrypted (publicLinkRefusal makes none
	// after): what the visitor sends would lie in it unencrypted. The visitor
	// is told what an unusable link says, nothing of the folder.
	if err := plaintextWriteErr(r.Context(), h.Store, h.Manager.StorageResolver, node.StorageID, node.Path); err != nil {
		if errors.Is(err, errPlaintextIntoEncrypted) {
			h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "folder_missing"})
		} else {
			slog.Error("drop: encrypted folder lookup", slog.String("err", err.Error()))
			h.refuse(w, r, http.StatusServiceUnavailable, map[string]any{"error": "storage_error"})
		}
		return r, nil, false
	}
	return r, &dropLink{sh: sh, node: node, st: st, ds: parseDropSettings(sh.DropSettings)}, true
}

// checkDropFiles holds the files of one submission to the link's rules before
// a byte of them is kept: how many, each name through the one name rule, each
// size, each type (the link's list and its creator's blocked types), and the
// room the link's total cap leaves, less `held` files that the link's open
// chunked uploads already count on. raws are the names as the client sent
// them, sizes the sizes it declared; it returns the names as they will be
// saved, or answers the refusal itself.
func (h *Drop) checkDropFiles(w http.ResponseWriter, r *http.Request, l *dropLink, raws []string, sizes []int64, held int) ([]string, bool) {
	ds := l.ds
	if len(raws) == 0 {
		h.refuse(w, r, http.StatusBadRequest, map[string]any{"error": "no_files"})
		return nil, false
	}
	if len(raws) > ds.MaxFiles {
		h.refuse(w, r, http.StatusUnprocessableEntity, map[string]any{"error": "too_many_files", "max_files": ds.MaxFiles})
		return nil, false
	}
	// Every file's name through the one name rule (leafname, task #238),
	// before anything is written: a name no door may create is the
	// visitor's to change (400 bad_name), never "storage unavailable".
	// nil: every file of a drop is new (a fresh submission folder), so no
	// refused name can be an existing file's.
	names, nameErr := checkedUploadNames(raws, nil)
	if nameErr != nil {
		h.refuse(w, r, http.StatusBadRequest, map[string]any{"error": "bad_name", "reason": leafname.Reason(nameErr)})
		return nil, false
	}
	maxBytes := int64(ds.MaxFileSizeMB) << 20
	// The creator's own role: a file type it blocks, or a name or a folder
	// part it adds nothing to. Asked where the file lands, in a submission
	// folder of its own.
	creator := linkCreatorSetOn(r.Context(), h.ACL, h.Store, l.sh, l.st)
	_, subRel := h.submissionFolder(r.Context(), l, "")
	for i := range names {
		if sizes[i] > maxBytes {
			h.refuse(w, r, http.StatusRequestEntityTooLarge, map[string]any{"error": "file_too_large", "max_file_size_mb": ds.MaxFileSizeMB})
			return nil, false
		}
		if !extAllowed(names[i], ds.AllowedExt) {
			h.refuse(w, r, http.StatusUnsupportedMediaType, map[string]any{"error": "ext_not_allowed", "allowed_ext": ds.AllowedExt})
			return nil, false
		}
		if creator == nil {
			continue
		}
		at := path.Join(subRel, names[i])
		if ext := creator.BlockedExtension(at); ext != "" {
			h.refuse(w, r, http.StatusUnsupportedMediaType, map[string]any{"error": "ext_not_allowed", "extension": ext})
			return nil, false
		}
		if !creator.AllowsAt(at, perm.FilesCreate) {
			h.refuse(w, r, http.StatusForbidden, map[string]any{"error": "file_not_allowed"})
			return nil, false
		}
	}
	// Total-files cap across the link's lifetime: the quick answer, from the
	// row this request read. It is not the enforcement - the claim before the
	// first write is.
	if l.sh.MaxUploads != nil {
		if remaining := *l.sh.MaxUploads - l.sh.UploadCount - held; len(names) > remaining {
			h.refuseOverCap(w, r, remaining)
			return nil, false
		}
	}
	return names, true
}

// dropUploader is the name the visitor gave, as the submission folder carries
// it.
//
// ⚠ A name longer than dropNameMax is REFUSED, not cut. The page's box stops
// at the same number (`limits.name_max`), so only a client that ignored it
// gets here - and it used to get a different name saved than the one it
// sent, without a word.
func (h *Drop) dropUploader(w http.ResponseWriter, r *http.Request, raw string) (string, bool) {
	if utf8.RuneCountInString(strings.TrimSpace(raw)) > dropNameMax {
		h.refuse(w, r, http.StatusBadRequest, map[string]any{"error": "name_too_long", "name_max": dropNameMax})
		return "", false
	}
	return sanitizeSubName(raw), true
}

// submissionFolder is the folder one submission lands in:
// <YYYY-MM-DD_HHMMSS>_<name|anon>, with a random suffix on the rare
// same-second collision. Keeps submissions from overwriting each other and
// shows the owner who sent what.
func (h *Drop) submissionFolder(ctx context.Context, l *dropLink, uploaderName string) (sub, subRel string) {
	stamp := time.Now().Format("2006-01-02_150405")
	who := uploaderName
	if who == "" {
		who = "anon"
	}
	sub = stamp + "_" + who
	subRel = path.Join(l.node.Path, sub)
	if existing, _ := h.Store.GetNodeByPath(ctx, l.node.StorageID, pathkey.Hash(l.node.StorageID, normalizeDBPath(subRel))); existing != nil {
		sub = sub + "-" + randHex6()
		subRel = path.Join(l.node.Path, sub)
	}
	return sub, subRel
}

// deliverDrop writes a submission whose files passed every rule: it claims
// them against the link's cap, makes the submission folder, writes each file
// (write, for i from 0 to count-1), keeps the note beside them, tells the
// owner once and answers the visitor with how many landed and where. The
// multipart upload and a chunked one end here alike, so a submission lands
// the same way whichever way its bytes came.
func (h *Drop) deliverDrop(
	w http.ResponseWriter,
	r *http.Request,
	l *dropLink,
	sub, subRel, uploaderName, note string,
	count int,
	write func(ctx context.Context, i int) (*model.Node, error),
) {
	sh, node, st := l.sh, l.node, l.st
	// ⚠⚠ Claim the files against the cap BEFORE anything is written
	// (GHSA-4pc6-66f4-q2x4). The check above reads the row this request
	// loaded, and the count used to move only once the files had landed:
	// every upload that overlapped another read the same count, passed, and
	// was written - a link capped at ONE file took fifteen concurrent
	// uploads. The database decides now, in one statement, and what could
	// not be written is handed back (the deferred release below).
	claim := count
	got, err := h.Service.ReserveUpload(r.Context(), sh.ID, claim)
	if err != nil {
		h.refuse(w, r, http.StatusInternalServerError, map[string]any{"error": "storage_error"})
		return
	}
	if !got {
		// The cap as it is now: another upload may have taken the last
		// places while this one was arriving.
		remaining := 0
		if cur, err := h.Store.GetShareByID(r.Context(), sh.ID); err == nil && cur != nil && cur.MaxUploads != nil {
			remaining = *cur.MaxUploads - cur.UploadCount
		}
		h.refuseOverCap(w, r, remaining)
		return
	}
	saved := 0
	defer func() {
		if unused := claim - saved; unused > 0 {
			_ = h.Service.ReleaseUpload(r.Context(), sh.ID, unused)
		}
	}()

	if _, err := h.Manager.EnsureDir(r.Context(), st, subRel); err != nil {
		h.failWrite(w, r, err, "mkdir", st, subRel, 0)
		return
	}

	// Keep the LAST write error: with `saved == 0` it is the only account of
	// why nothing landed, and it decides what the visitor is told.
	var lastErr error
	for i := 0; i < count; i++ {
		ingested, err := write(r.Context(), i)
		if err != nil {
			lastErr = err
			continue
		}
		enqueueAntivirusScan(r.Context(), ingested) /* koru:k2 av */
		saved++
	}
	if saved == 0 {
		h.failWrite(w, r, lastErr, "ingest", st, subRel, count)
		return
	}

	// Persist the optional note alongside the files so the owner sees the
	// message next to the drop.
	if note := strings.TrimSpace(note); note != "" {
		var b strings.Builder
		if uploaderName != "" {
			b.WriteString(dropNoteHeader(h.ownerLocale(r.Context(), sh), uploaderName))
		}
		b.WriteString(note + "\n")
		body := b.String()
		_, _ = h.Manager.IngestFile(r.Context(), st, subRel, "NOT.txt", strings.NewReader(body), int64(len(body)))
	}

	h.notifyOwner(r, sh, node, saved, uploaderName, sub)

	// Live: a public drop created a new submission subfolder — refresh anyone
	// viewing the drop target folder.
	emitFolderChange(node.StorageID, node.Path, realtime.ChangeEvent{Action: "create", Name: sub})

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": saved, "folder": sub})
}

// failWrite answers a drop whose bytes never landed, and — this is the point —
// says WHY, in three places at once.
//
// It used to answer a bare 500 `{"error":"mkdir_failed"}` with nothing logged.
// When Hetzner's object storage went 503 on 2026-08-25, every drop into an S3
// folder hung for over a minute and then returned that 500: the uploader was
// told "could not send, please try again" (so they retried, into the same dead
// storage), the owner saw nothing, and the server log carried no trace of the
// failure at all — the cause had to be inferred from the *sync worker's*
// unrelated warnings. So:
//
//   - the visitor gets a message that distinguishes "the storage is down, your
//     link is fine, come back shortly" from "you did something wrong",
//   - a 503 (not a 500) says the request was fine and the dependency was not,
//     which is also what stops a retry loop from looking like success,
//   - slog.Error carries it to the error tracker with the storage and path
//     attached, so the outage shows up where outages are looked for.
func (h *Drop) failWrite(w http.ResponseWriter, r *http.Request, err error, stage string, st *model.Storage, dest string, files int) {
	code := "storage_unavailable"
	status := http.StatusServiceUnavailable
	if errors.Is(err, errUploadNotEncrypted) {
		// Encrypted since the link was opened: what openDropLink says of it.
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "folder_missing"})
		return
	}
	if errors.Is(err, quota.ErrQuotaExceeded) {
		// Not an outage: the owner is out of room. Different message, and a
		// 507 so a client can tell the two apart without parsing prose.
		//
		// One answer for the owner's quota and their tenant's
		// (quota.ErrTenantQuotaExceeded wraps ErrQuotaExceeded): the person
		// uploading is not the link's owner, and whether the owner's
		// account belongs to a tenant, or that tenant is full, is not
		// theirs to learn.
		code = "quota_exceeded"
		status = http.StatusInsufficientStorage
	}
	if errors.Is(err, quota.ErrFileTooLarge) {
		// Not an outage: the link creator's role caps a single file's size
		// (quotastore.WithOwner holds the drop against the creator).
		code = "file_too_large"
		status = http.StatusRequestEntityTooLarge
	}
	if errors.Is(err, syspath.ErrReserved) {
		// Not an outage either: every file was named like filex's own.
		code = "reserved_name"
		status = http.StatusForbidden
	}
	// Nor a name the visitor can change (task #238): one no door may create,
	// or one longer than the folder's storage holds. A 503 told them to
	// retry, into the same refusal.
	if errors.Is(err, leafname.ErrRefused) {
		code = "bad_name"
		status = http.StatusBadRequest
	}
	if storage.IsNameTooLong(err) {
		code = "file_name_too_long"
		status = http.StatusBadRequest
	}
	msg := "no error" // saved==0 with every file open+ingest succeeding is impossible, but never log a nil deref
	if err != nil {
		msg = err.Error()
	}
	attrs := []any{
		slog.String("stage", stage),
		slog.String("dest", dest),
		slog.String("code", code),
		slog.String("err", msg),
	}
	if st != nil {
		attrs = append(attrs, slog.String("storage", st.Name), slog.String("driver", st.Driver))
	}
	if files > 0 {
		attrs = append(attrs, slog.Int("files", files))
	}
	switch {
	case status == http.StatusBadRequest:
		// The visitor's file name, not an outage: not an error to page on.
		slog.Info("drop: upload refused for its name", attrs...)
	case code != "storage_unavailable":
		// The owner's room, a role's size limit, a reserved name: answers,
		// not outages - not errors to page on either. A drop in parts meets
		// them at begin, before a byte (drop_chunked.go).
		slog.Info("drop: upload refused", attrs...)
	default:
		slog.Error("drop: upload could not be written", attrs...)
	}
	h.refuse(w, r, status, map[string]any{"error": code})
}

// notifyOwner fires the in-app notification + owner email after a successful
// drop. Both channels are best-effort.
// The uploader's own request carries the origin: they opened the tenant's
// /d/ link, so the owner's admin link belongs on that same host.
func (h *Drop) notifyOwner(r *http.Request, sh *model.Share, node *model.Node, count int, uploaderName, sub string) {
	ctx := r.Context()
	locale := h.ownerLocale(ctx, sh)
	who := uploaderName
	if who == "" {
		who = dropUploaderFallback(locale)
	}
	title, body := dropNotifyText(locale, who, node.Name, count, sub)

	/* bag:b3 event */
	// Canonical webhook-v2 event name (was the ad-hoc "file_dropped") with the
	// structured node/share payload. Title and Body are only the row's
	// fallback: what the owner reads - in the bell, on a phone, in the email -
	// is said from the facts by notify say.go, in their language.
	ev := notify.Event{
		Event:    notify.EventDropReceived,
		Severity: notify.SeverityInfo,
		Title:    title,
		Body:     body,
		Meta:     map[string]any{"folder": node.Name, "count": count, "submission": sub, "uploader": uploaderName},
		TS:       time.Now(),
		Node:     &notify.NodeRef{StorageID: node.StorageID, Path: node.Path, Name: node.Name},
		Share:    &notify.ShareRef{Token: sh.Token, Path: node.Path},
		UserID:   sh.CreatedBy,
		// ⚠ The FOLDER, not the drop link. The owner is being told files
		// arrived; what they want is the files, and a drop can carry several
		// of them, so there is no single file to select.
		Target: notify.DirTarget(node.Path),
	}

	if h.Notify != nil {
		// Delivered off the request path: the anonymous uploader's response
		// must not wait on (or cancel) the owner notification + webhook
		// fan-out.
		if sh.CreatedBy != nil {
			// The owner's email rides the event: when they hold file-request
			// notices for their digest (internal/notify digest.go) it waits
			// too and comes once for the window, as the digest's; otherwise
			// it goes at once - the bell's words, and this link under them.
			link := ""
			if base := h.Tenants.FromRequest(r); base != "" {
				link = base + "/admin/"
			}
			ev.Mail = &notify.Mail{Lang: locale, Link: link}
		}
		c := context.WithoutCancel(ctx)
		go func() { _, _ = h.Notify.Send(c, ev) }()
		return
	}
	// Without notifications (FILEX_NOTIFY_ENABLED off) the owner still gets
	// the email - in the same words the notification would have said
	// (notify.SayEvent, the one code path a notification's words come from).
	if h.Mailer != nil && sh.CreatedBy != nil {
		if u, err := h.Store.GetUser(ctx, *sh.CreatedBy); err == nil && u != nil && strings.TrimSpace(u.Email) != "" {
			said := notify.SayEvent(locale, ev)
			link := ""
			if base := h.Tenants.FromRequest(r); base != "" {
				link = base + "/admin/"
			}
			lines := make([]any, len(said.Lines))
			for i, l := range said.Lines {
				lines[i] = l
			}
			// The template every notification email uses (mail.notification),
			// as the notify service would have sent it.
			_ = sendTemplateMail(ctx, orDefaultTemplates(h.Templates), h.Mailer, u.Email,
				templates.Target{TenantID: mailTenant(ctx, sh), Lang: locale}, "mail.notification", map[string]any{
					"notice": map[string]any{"event": string(ev.Event), "title": said.Title, "lines": lines},
					"link":   map[string]any{"url": link},
				})
		}
	}
}

// resolveKind loads a token, verifies it's a live drop link, and renders the
// appropriate HTML error page otherwise. Returns ok=false when it has already
// written a response.
func (h *Drop) resolveKind(w http.ResponseWriter, r *http.Request, tok string) (*model.Share, bool) {
	sh, err := linkAt(r.Context(), h.Store, tok, model.DoorUpload)
	switch {
	case errors.Is(err, errWrongDoor):
		h.renderDropError(w, r, http.StatusNotFound, "drop_notdrop")
		return nil, false
	case err != nil:
		h.renderDropError(w, r, http.StatusNotFound, "drop_notfound")
		return nil, false
	}
	if sh.IsExpired(time.Now()) {
		h.renderDropError(w, r, http.StatusGone, "drop_expired")
		return nil, false
	}
	if !linkCreatorAllows(r.Context(), h.ACL, h.Store, sh, h.Tenants.MultiTenant) {
		h.renderDropError(w, r, http.StatusNotFound, "drop_notfound")
		return nil, false
	}
	return sh, true
}

// ─────────────────── rendering ───────────────────

func (h *Drop) renderUploader(w http.ResponseWriter, r *http.Request, tok string, sh *model.Share, pin string) {
	lang, t, _, _ := h.pub(r)
	ds := parseDropSettings(sh.DropSettings)
	folderName := ""
	if node, err := h.Store.GetNode(r.Context(), sh.NodeID); err == nil && node != nil {
		folderName = node.Name
	}
	cfg := map[string]any{
		"token":         tok,
		"action":        basepath.Path(r.Context(), "/d/"+tok),
		"askName":       ds.AskName,
		"maxFiles":      ds.MaxFiles,
		"maxFileSizeMB": ds.MaxFileSizeMB,
		"allowedExt":    ds.AllowedExt,
		"pin":           pin,
		"folder":        folderName,
		"requiresPin":   sh.PinHash != "",
		// The script's own strings travel WITH the page, in the page's
		// language. Hard-coding them in the script is how this page stayed
		// Turkish for every visitor while its PIN gate rendered blank.
		"t": dropScriptStrings(t),
	}
	cfgJSON, _ := json.Marshal(cfg)
	title := t["drop_title"]
	if folderName != "" {
		title += " - " + leafname.Visible(folderName)
	}
	writePublicPage(w, r, pageTemplates(h.Templates, h.Branding), linkTarget(r, sh, lang), "page.file_request", http.StatusOK, title, map[string]any{
		"folder": map[string]any{"name": leafname.Visible(folderName)},
		"form":   map[string]any{"name_max": dropNameMax},
	}, &pageScript{Script: strings.Replace(dropUploaderScript, "__CONFIG__", string(cfgJSON), 1)})
}

// dropScriptStrings is the subset of the string table the uploader script
// needs at runtime (client-side validation, progress, the result screen).
func dropScriptStrings(t map[string]string) map[string]string {
	keys := []string{
		"drop_send", "drop_sending", "drop_remove_aria",
		"drop_limit_files", "drop_limit_size", "drop_limit_ext",
		"drop_done_heading", "drop_done_sub",
		"drop_err_too_many", "drop_err_too_large", "drop_err_ext",
		"drop_err_ext_any", "drop_err_large_any",
		"drop_err_bad_pin", "drop_err_expired", "drop_err_rate",
		"drop_err_no_files", "drop_err_not_allowed", "drop_err_storage", "drop_err_quota",
		"drop_err_bad_name", "drop_err_file_name_long",
		"drop_err_generic",
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		out[k] = t[k]
		// A sentence about a count travels with its plural forms — one per
		// CLDR category the page's language has (srvtext.Table lists them),
		// which the script picks with Intl.PluralRules (pl below).
		for _, c := range []string{"zero", "one", "two", "few", "many"} {
			if v, ok := t[k+"_"+c]; ok {
				out[k+"_"+c] = v
			}
		}
	}
	return out
}

// pinBusy is the PIN forms' errKey for a PIN nobody looked at because too many
// of the link's were being compared (share.ErrPinBusy).
const pinBusy = "pin_busy"

// renderDropPinForm renders the gate (page.pin) on a PIN-protected drop
// link. errKey is a string-table key ("pin_wrong") or empty — never a
// sentence, so the gate and the uploader behind it cannot end up in different
// languages. Action posts back to /d/{token}.
func (h *Drop) renderDropPinForm(w http.ResponseWriter, r *http.Request, sh *model.Share, token, errKey string) {
	lang, t, _, _ := h.pub(r)
	errMsg := ""
	status := http.StatusOK
	if errKey != "" {
		errMsg, status = t[errKey], http.StatusUnauthorized
	}
	if errKey == pinBusy {
		w.Header().Set("Retry-After", "3")
		errMsg, status = srvtext.Text(lang, "server.login.busy", nil), http.StatusServiceUnavailable
	}
	writePublicPage(w, r, pageTemplates(h.Templates, h.Branding), linkTarget(r, sh, lang), "page.pin", status, t["pin_title"], map[string]any{
		"form": map[string]any{"action": basepath.Path(r.Context(), "/d/"+path.Clean(token)), "error": errMsg},
		"link": map[string]any{"kind": "file_request"},
	}, nil)
}

// renderDropError shows a styled error page (page.error). It takes
// string-table KEYS, not sentences: the caller is a code path and the
// language belongs to the visitor. The address's template, as every
// "not available" page.
func (h *Drop) renderDropError(w http.ResponseWriter, r *http.Request, status int, key string) {
	renderPublicError(w, r, pageTemplates(h.Templates, h.Branding), h.DefaultLocale, h.Branding, status, key)
}

// dropNameMax is the longest name a file request's uploader may give, in
// characters. ONE number: the JavaScript page's box and the no-JavaScript
// form stop at it (`limits.name_max`, the uploader template), and handleDrop
// refuses a longer one (`name_too_long`) instead of cutting it short.
const dropNameMax = 40

// sanitizeSubName reduces a free-text uploader name to a safe folder segment:
// letters (any script), digits, combining marks, dash, underscore and space
// only, trimmed, at most dropNameMax characters (a longer name never gets
// here - handleDrop refuses it; the cap stays as the last guard on a folder
// name). The same name is what the owner reads in the notice, the mail and
// NOT.txt.
//
// ⚠ Letters of ANY script, not "ASCII plus the Turkish ones": the old list
// turned "Lucía" into "Luca", "François" into "Franois" and an Arabic name
// into nothing at all (the submission became "anon"). None of what is kept
// can form a path separator or `..`. ⚠ The cap counts characters: slicing the
// bytes cut a two-byte letter in half and wrote invalid UTF-8 into a folder
// name.
func sanitizeSubName(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), unicode.Is(unicode.M, r):
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ':
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	out = strings.Trim(out, "-_ ")
	if rs := []rune(out); len(rs) > dropNameMax {
		out = strings.TrimSpace(string(rs[:dropNameMax]))
	}
	return out
}

// ─────────────────── per-client rate limiter ───────────────────

// ipLimiter holds a client - an IPv4 address or an IPv6 /64, or an account
// where share_mail.go keys it so - to limit actions over the clock's current
// window and the one before it (internal/spancount): at most limit in any
// stretch one window long, and a client that reached it waits until the end
// of the next window (two windows at most). The file request's uploads, the
// bot check, upload tickets, deletion links and share mail all count here.
//
// ⚠⚠ Built to be flooded (#325). Before 0.60.1 every new client past 4,096
// swept the whole map under the lock, so a flood of fresh addresses was an
// O(n²) loop - the mistake the short-link limiter's first flood measurement
// found (2026-11-11). Now a request is O(1) under the lock: a window's map is
// replaced whole when the clock turns, and it holds at most
// spancount.MaxClients clients. A client a full map cannot hold is let
// through uncounted (a flood from more addresses than that is past what a
// per-address limit stops) rather than the map growing without end.
//
// ⚠ An IPv6 client is its /64 (shortlink.ClientKey, the short-link
// limiter's own key, #335): one subscriber holds a whole /64, so keyed by the
// full address one host was 2^64 fresh clients - past every limit, and able
// to fill the map so that every newcomer went uncounted.
type ipLimiter struct {
	mu    sync.Mutex
	w     spancount.Window
	limit int
	// now is the clock; nil = time.Now.
	now func() time.Time
}

func newIPLimiter(limit int, window time.Duration) *ipLimiter {
	return &ipLimiter{w: spancount.Window{Span: window}, limit: limit}
}

// allow reports whether the client at ip (its address, its /64 for IPv6) may
// perform another action within the window.
func (l *ipLimiter) allow(ip string) bool { return l.allowN(shortlink.ClientKey(ip), 1) }

// allowN reports whether key may perform n more actions within the window,
// and counts them when it may: all n fit in what is left, or none is counted
// (a share mail to twenty people is twenty mails — share_mail.go keys it by
// account rather than by address).
func (l *ipLimiter) allowN(key string, n int) bool {
	if key == "" || n <= 0 {
		return true
	}
	if n > l.limit {
		return false
	}
	now := time.Now()
	if l.now != nil {
		now = l.now()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.w.Count(now, key)+n > l.limit {
		return false
	}
	l.w.Add(now, key, n)
	return true
}

// clientIP is the address the request came from. The rule (the socket's peer is
// the truth; X-Forwarded-For only from a trusted proxy) lives in
// internal/clientip, shared with the access log, the audit trail and the
// sign-in throttle.
func clientIP(r *http.Request) string { return clientip.FromRequest(r) }

// dropUploaderScript is page.file_request's own script: drag-and-drop or pick,
// one or many files, optional name/note, live progress. All limits are echoed
// so the visitor sees them; the actual enforcement is server-side. Its hooks
// are the elements it reads (templates.Def.Hooks).
const dropUploaderScript = `var CFG = __CONFIG__;
var picked = [];
var el = function(id){ return document.getElementById(id); };
var drop = el('drop'), fileInput = el('file'), filesBox = el('files'), sendBtn = el('send'), msg = el('msg');

if (CFG.askName) el('nameField').style.display = 'block';
// fill() puts values into a table string's {name} placeholders - the server
// catalogue's grammar (internal/srvtext), so the script's messages come from
// the same table, in the same language, as the page around it. A name it is
// not given stays as written rather than vanishing from the sentence.
// pl() is the plural form for n: the CLDR category the browser's
// Intl.PluralRules gives for the page's language (<html lang>), whose form the
// server already resolved into the table (key_one, key_few…), else the plain
// form. ⚠ Not "n === 1": Arabic needs six forms, Russian four.
function fill(tpl, v){ v=v||{}; return String(tpl||'').replace(/\{([A-Za-z0-9_]+)\}/g, function(m,k){ return Object.prototype.hasOwnProperty.call(v,k) ? String(v[k]) : m; }); }
var PR = null; try { PR = new Intl.PluralRules(document.documentElement.lang || 'en'); } catch (_) {}
function pl(key, n){ var c = PR ? PR.select(n) : (n === 1 ? 'one' : 'other'); return (c !== 'other' && T[key+'_'+c]) ? T[key+'_'+c] : T[key]; }
var T = CFG.t || {};
var limitBits = [fill(pl('drop_limit_files', CFG.maxFiles), {count: CFG.maxFiles}), fill(T.drop_limit_size, {mb: CFG.maxFileSizeMB})];
if (CFG.allowedExt && CFG.allowedExt.length) limitBits.push(fill(T.drop_limit_ext, {types: CFG.allowedExt.join(', ')}));
el('foot').textContent = limitBits.join(' · ');
// Restrict the native file picker to the allowed extensions when set.
if (CFG.allowedExt && CFG.allowedExt.length) { fileInput.setAttribute('accept', CFG.allowedExt.map(function(e){ return '.' + e; }).join(',')); }

function human(b){ if(b<1024) return b+' B'; var u=['KB','MB','GB','TB'],i=-1; do{ b/=1024; i++; }while(b>=1024&&i<u.length-1); return b.toFixed(1)+' '+u[i]; }

function extOk(name){ if(!CFG.allowedExt||!CFG.allowedExt.length) return true; var m=name.toLowerCase().match(/\.([^.]+)$/); var e=m?m[1]:''; return CFG.allowedExt.indexOf(e)>=0; }

function render(){
  filesBox.innerHTML='';
  picked.forEach(function(f,idx){
    var row=document.createElement('div'); row.className='f';
    var nm=document.createElement('span'); nm.className='nm'; nm.textContent=f.name;
    var sz=document.createElement('span'); sz.className='sz'; sz.textContent=human(f.size);
    var x=document.createElement('button'); x.className='x'; x.type='button'; x.textContent='✕';
    x.setAttribute('aria-label', fill(T.drop_remove_aria, {name: f.name}));
    x.onclick=function(){ picked.splice(idx,1); render(); };
    row.appendChild(nm); row.appendChild(sz); row.appendChild(x); filesBox.appendChild(row);
  });
  sendBtn.disabled = picked.length===0;
}

function add(list){
  msg.className='msg'; msg.textContent='';
  for(var i=0;i<list.length;i++){
    var f=list[i];
    if(picked.length>=CFG.maxFiles){ msg.className='msg err'; msg.textContent=fill(pl('drop_err_too_many', CFG.maxFiles), {count: CFG.maxFiles}); break; }
    if(f.size > CFG.maxFileSizeMB*1024*1024){ msg.className='msg err'; msg.textContent=fill(T.drop_err_too_large, {name: f.name, mb: CFG.maxFileSizeMB}); continue; }
    if(!extOk(f.name)){ msg.className='msg err'; msg.textContent=fill(T.drop_err_ext, {name: f.name}); continue; }
    picked.push(f);
  }
  render();
}

drop.onclick=function(){ fileInput.click(); };
drop.onkeydown=function(e){ if(e.key==='Enter'||e.key===' '){ e.preventDefault(); fileInput.click(); } };
fileInput.onchange=function(){ add(fileInput.files); fileInput.value=''; };
['dragenter','dragover'].forEach(function(ev){ drop.addEventListener(ev,function(e){ e.preventDefault(); drop.classList.add('over'); }); });
['dragleave','drop'].forEach(function(ev){ drop.addEventListener(ev,function(e){ e.preventDefault(); drop.classList.remove('over'); }); });
drop.addEventListener('drop',function(e){ if(e.dataTransfer&&e.dataTransfer.files) add(e.dataTransfer.files); });

sendBtn.onclick=function(){
  if(!picked.length) return;
  var fd=new FormData();
  picked.forEach(function(f){ fd.append('file[]', f, f.name); fd.append('name[]', f.name); });
  if(CFG.pin) fd.append('pin', CFG.pin);
  var nm=el('uploaderName'); if(nm) fd.append('uploader_name', nm.value||'');
  fd.append('note', el('note').value||'');
  sendBtn.disabled=true; sendBtn.textContent=T.drop_sending;
  el('bar').style.display='block'; msg.className='msg'; msg.textContent='';
  var xhr=new XMLHttpRequest();
  xhr.open('POST', CFG.action, true);
  xhr.upload.onprogress=function(e){ if(e.lengthComputable){ el('barfill').style.width=(e.loaded/e.total*100).toFixed(0)+'%'; } };
  xhr.onload=function(){
    var ok = xhr.status>=200 && xhr.status<300;
    var res={}; try{ res=JSON.parse(xhr.responseText); }catch(_){}
    if(ok && res.ok){ success(res.count); }
    else { fail(res.error, res); }
  };
  xhr.onerror=function(){ fail('network'); };
  xhr.send(fd);
};

function success(n){
  var done=document.createElement('div'); done.className='done';
  var badge=document.createElement('div'); badge.className='icon-badge ok';
  badge.innerHTML='<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4.5 12.5l5 5 10-11"/></svg>';
  var h=document.createElement('h1'); h.textContent=T.drop_done_heading;
  var p=document.createElement('p'); p.className='sub'; p.style.marginBottom='0'; p.textContent=fill(pl('drop_done_sub', n), {count: n});
  done.appendChild(badge); done.appendChild(h); done.appendChild(p);
  var card=el('card'); card.innerHTML=''; card.appendChild(done);
}
function fail(code, res){
  sendBtn.disabled=false; sendBtn.textContent=T.drop_send; el('bar').style.display='none'; el('barfill').style.width='0';
  // storage_unavailable is deliberately NOT the generic "try again" line: the
  // link and the files are fine, the backing storage is down, and telling the
  // visitor that is the difference between waiting and retrying into a wall.
  var m={ too_many_files:fill(pl('drop_err_too_many', CFG.maxFiles), {count: CFG.maxFiles}), file_too_large:fill(T.drop_err_large_any, {mb: CFG.maxFileSizeMB}), ext_not_allowed:T.drop_err_ext_any, file_not_allowed:T.drop_err_not_allowed, bad_pin:T.drop_err_bad_pin, expired:T.drop_err_expired, rate_limited:T.drop_err_rate, no_files:T.drop_err_no_files, storage_unavailable:T.drop_err_storage, quota_exceeded:T.drop_err_quota, bad_name:T.drop_err_bad_name, file_name_too_long:T.drop_err_file_name_long };
  msg.className='msg err'; msg.textContent = (m[code]||T.drop_err_generic);
}
render();
`
