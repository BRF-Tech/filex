package handlers

/* wiring:d2 — public folder-share browse page + sub-file endpoint.

A folder share's plain GET /s/{token} now renders a browse page (see
internal/share/viewer.go for the layout rules + template): a gallery grid
when ≥60% of the folder's files are images/videos, a plain list
otherwise. The ZIP flow is untouched — it moved behind ?zip=… (the page's
"Tümünü indir" button), and ?zip=wait / ?zip=status keep their existing
contracts.

Sub-files are served by GET /s/{token}/f/{rel...}: PIN + expiry enforced
via the same share Resolve, the rel path is containment-checked under the
shared folder, and filex's own directories (syspath.Hidden, the one list)
stay invisible.
?thumb=1 marks a gallery <img> fetch: images stream inline and do NOT
count as downloads; everything else 404s (video tiles render a play badge
instead of a poster). A full file open counts one download. */

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/captcha"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"

	"github.com/brf-tech/filex/backend/internal/httpx"
)

// browseSkip reports the filex-internal entries never shown on (or served
// from) a public share: syspath.IsName, the one list — internal directories
// plus the keep marker.
//
// ⚠ This was a three-name map of its own (trash, thumbs, keepdir): it did not
// know `.versions` (the prior contents of every file ever overwritten) or
// `.filex-open` (the desktop's working copies), so wherever one of those sat
// inside a shared folder an anonymous visitor was shown it and
// `/s/<token>/f/<it>/…` served its bytes. The archive walk (sharezip) had
// already drifted from this list once; now neither carries its own.
func browseSkip(name string) bool { return syspath.IsName(name) }

// cleanShareRel normalizes a client-supplied rel path under the shared
// root. Returns ok=false on traversal attempts ("..", absolute) or
// internal segments. "" (share root) is valid.
func cleanShareRel(rel string) (string, bool) {
	// A backslash separates only on a host whose separator it is (the local
	// driver's toSlash, issue #34): on Linux `a\b.txt` is one name, and
	// folding it made a file the shared folder lists unopenable (task #238).
	if os.IsPathSeparator('\\') {
		rel = strings.ReplaceAll(rel, "\\", "/")
	}
	rel = strings.Trim(rel, "/")
	if rel == "" {
		return "", true
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	// Whatever the storage reads as a separator: no way out of the shared
	// folder, and none into filex's own directories inside it.
	if leafname.LeavesByBackslash(cleaned) {
		return "", false
	}
	for _, seg := range strings.FieldsFunc(cleaned, func(r rune) bool { return r == '/' || r == '\\' }) {
		if browseSkip(seg) {
			return "", false
		}
	}
	return cleaned, true
}

// joinShareRel joins the shared node's storage path with a clean rel.
func joinShareRel(root, rel string) string {
	root = strings.Trim(root, "/")
	if rel == "" {
		return root
	}
	if root == "" {
		return rel
	}
	return root + "/" + rel
}

// escapePathSegments percent-encodes each path segment, keeping "/".
func escapePathSegments(rel string) string {
	if rel == "" {
		return ""
	}
	segs := strings.Split(rel, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// renderFolderBrowse lists ONE level of the shared folder (optionally a
// ?dir= subfolder) and renders the public browse page. The page chrome
// (style + footer) is passed into the share package template so the
// --px-* tokens and the "filex ile paylaşıldı" footer stay single-source.
func (h *Share) renderFolderBrowse(ctx context.Context, w http.ResponseWriter, r *http.Request, drv storage.Driver, node *model.Node, sh *model.Share, pin string) {
	rel, ok := cleanShareRel(r.URL.Query().Get("dir"))
	if !ok {
		h.renderErrorPage(w, r, http.StatusNotFound, "folder")
		return
	}
	dirPath := joinShareRel(node.Path, rel)
	objs, err := drv.List(ctx, dirPath)
	if err != nil {
		h.renderErrorPage(w, r, http.StatusNotFound, "folder")
		return
	}
	// A file the link's creator may not download is not listed: the link
	// would not serve it (LinkMembers).
	keep := LinkMembers(ctx, h.ACL, h.Store, sh, node.StorageID)

	entries := make([]share.FolderEntry, 0, len(objs))
	for _, o := range objs {
		if browseSkip(o.Name) {
			continue
		}
		childRel := o.Name
		if rel != "" {
			childRel = rel + "/" + o.Name
		}
		if o.Kind != storage.KindDirectory && !linkMemberServed(keep, joinShareRel(node.Path, childRel)) {
			continue
		}
		entries = append(entries, share.FolderEntry{
			Name:    o.Name,
			RelPath: childRel,
			Kind:    share.ClassifyEntry(o.Name, o.Kind == storage.KindDirectory),
			Size:    o.Size,
			Mtime:   o.Mtime,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		di, dj := entries[i].Kind == share.EntryDir, entries[j].Kind == share.EntryDir
		if di != dj {
			return di
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	pinAmp := ""
	if pin != "" {
		pinAmp = "&pin=" + url.QueryEscape(pin)
	}
	base := shareURLPath(r, sh.Token)

	gallery := share.GalleryEligible(entries)
	lang, t, _ := h.pub(r)
	folder := map[string]any{
		"name": leafname.Visible(node.Name), "path": rel, "up_url": "", "zip_url": base + "?zip=1" + pinAmp, "gallery": gallery,
	}
	if rel != "" {
		up := path.Dir(rel)
		if up == "." || up == "/" {
			up = ""
		}
		switch {
		case up != "":
			folder["up_url"] = base + "?dir=" + url.QueryEscape(up) + pinAmp
		case pin != "":
			folder["up_url"] = base + "?pin=" + url.QueryEscape(pin)
		default:
			folder["up_url"] = base
		}
	}
	dirs, filesN := 0, 0
	rows := make([]any, 0, len(entries))
	for _, e := range entries {
		row := map[string]any{"name": leafname.Visible(e.Name), "kind": string(e.Kind), "url": "", "size": "", "date": "", "thumb": ""}
		if e.Kind == share.EntryDir {
			dirs++
			row["url"] = base + "?dir=" + url.QueryEscape(e.RelPath) + pinAmp
		} else {
			filesN++
			q := ""
			if pin != "" {
				q = "?pin=" + url.QueryEscape(pin)
			}
			href := base + "/f/" + escapePathSegments(e.RelPath) + q
			row["url"] = href
			row["size"] = srvtext.Bytes(lang, e.Size)
			if !e.Mtime.IsZero() {
				row["date"] = e.Mtime.Format("02.01.2006 15:04")
			}
			if gallery && e.Kind == share.EntryImage {
				sep := "?"
				if q != "" {
					sep = "&"
				}
				row["thumb"] = href + sep + "thumb=1"
			}
		}
		rows = append(rows, row)
	}
	// "3 klasör · 12 dosya" and "3 folders · 12 files" do not share a word
	// order, so the counts come whole from the catalogue.
	folder["counts"] = publicCount(lang, "folder_count", dirs) + " · " + publicCount(lang, "file_count", filesN)
	writePublicPage(w, r, pageTemplates(h.Templates, h.Branding), linkTarget(r, sh, lang), "page.folder", http.StatusOK,
		leafname.Visible(node.Name)+" - "+t["folder_title_suffix"], map[string]any{"folder": folder, "entries": rows}, nil)
}

// HandleBrowseFile streams a single file UNDER a shared folder:
// GET /s/{token}/f/{rel...}. Media endpoint → plain-text errors (the
// browse page is the human-facing surface).
func (h *Share) HandleBrowseFile(w http.ResponseWriter, r *http.Request) {
	tok := pathParam(r, "token")
	pin := h.extractPIN(r)

	// A read door: a file request is a blind drop and lists nothing (linkAt).
	resolved, err := linkAt(r.Context(), h.Store, tok, model.DoorRead)
	if err == nil {
		r = r.WithContext(shareActivity(r.Context(), resolved))
	}
	if err != nil || resolved.IsExpired(time.Now()) ||
		!linkCreatorAllows(r.Context(), h.ACL, h.Store, resolved, h.Tenants.MultiTenant) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	// ⚠⚠ Only a FOLDER SHARE is browsed. An app page's node is the ANCHOR its
	// state and follow-up job hang on, never a download (HandleDownload says
	// so).
	if resolved.IsApp() {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	// ⚠⚠ The ONE PIN gate, with its five-strikes lock — the gate
	// HandleDownload uses (Service.Resolve compares the hash and counts
	// nothing). The unlock cookie the gate mints counts as an answer, as it
	// does there.
	if resolved.PinHash != "" && !shareUnlocked(h.Service, r, resolved) {
		// A PIN in the address cannot carry the bot check (HandleDownload).
		if h.Captcha.Protected(r.Context(), captcha.FormSharePassword) {
			http.Error(w, "this link's PIN is protected by a bot check: open the link in a browser", http.StatusUnprocessableEntity)
			return
		}
		if pin == "" {
			http.Error(w, "pin required", http.StatusUnauthorized)
			return
		}
		switch err := h.Service.CheckPIN(r.Context(), resolved, pin); {
		case errors.Is(err, share.ErrLocked):
			http.Error(w, "pin locked, try again later", http.StatusTooManyRequests)
			return
		case errors.Is(err, share.ErrPinBusy):
			w.Header().Set("Retry-After", "3")
			http.Error(w, "too many PINs at this moment, try again in a few seconds", http.StatusServiceUnavailable)
			return
		case err != nil:
			http.Error(w, "pin required", http.StatusUnauthorized)
			return
		}
	}

	node, err := h.Store.GetNode(r.Context(), resolved.NodeID)
	if err != nil || node.Type != model.NodeTypeDirectory {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	rel, ok := cleanShareRel(pathParam(r, "*"))
	if !ok || rel == "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	full := joinShareRel(node.Path, rel)
	// Nothing inside filex's own trees is served, whichever row the link
	// names (see HandleDownload).
	if syspath.Hidden(node.Path) || syspath.Hidden(full) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	// Nor a file the link's creator may not download (LinkMembers) - its
	// tile included: it answers like a file that is not there.
	if !linkMemberServed(LinkMembers(r.Context(), h.ACL, h.Store, resolved, node.StorageID), full) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	// A file in (or below) an entry the storage could not answer for (#104):
	// the page that says so, as HandleDownload answers for the shared row.
	if linkTargetUnavailable(r.Context(), h.Store, node.StorageID, full) {
		h.renderErrorPage(w, r, http.StatusConflict, "unavailable")
		return
	}
	drv, err := h.StorageResolver(node.StorageID)
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	// Where the child's bytes are: the driver, or filex's staging area while a
	// staged upload into this folder is still transferring. Resolved before the
	// download claim below, so a vanished staging answers an error rather than
	// spending one of the link's downloads.
	src, err := h.Body.Resolve(r.Context(), drv, node.StorageID, full, nil)
	if err != nil {
		h.writeStagingGone(w, r, err)
		return
	}
	obj, err := src.Stat(r.Context())
	if err != nil || obj.Kind != storage.KindFile {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	kind := share.ClassifyEntry(obj.Name, false)
	thumb := r.URL.Query().Get("thumb") == "1"
	if thumb && kind != share.EntryImage {
		// Gallery tiles only inline images; a video/other "thumb" would
		// stream the full payload into an <img> — refuse instead.
		http.Error(w, "no thumb", http.StatusNotFound)
		return
	}

	// ⭐ A gallery tile is a couple of hundred pixels wide; streaming the
	// ORIGINAL into it — which is what this endpoint did — means a folder of
	// 5 MB photos ships tens of megabytes to paint one screen, and the page
	// crawls until it settles. Serve the same cached thumbnail the app itself
	// uses, and only fall through to the original when there is none to be had
	// (storage not indexed, a format the pipeline skips, generation failed).
	if thumb && h.serveSharedThumb(w, r, node.StorageID, full, obj.Size) {
		return
	}

	// A real file download off the browse page counts against the link's cap,
	// so it claims its slot BEFORE streaming — same reason as the single-file
	// and ZIP paths: a check that reads a counter bumped only after the bytes
	// leave lets every overlapping request through. Thumbnails are page
	// furniture and never counted.
	if !thumb && !h.claimDownloadSlot(r, resolved.ID) {
		http.Error(w, "download limit reached", http.StatusGone)
		return
	}

	rc, err := src.Open(r.Context())
	if err != nil {
		if !thumb {
			_ = h.Service.ReleaseDownload(r.Context(), resolved.ID)
		}
		h.writeStagingGone(w, r, err)
		return
	}
	defer rc.Close()

	disposition := "attachment"
	if kind == share.EntryImage || kind == share.EntryVideo || r.URL.Query().Get("inline") == "1" {
		disposition = "inline"
	}
	httpx.ProtectServedFile(w.Header(), share.MimeForName(obj.Name))
	w.Header().Set("Content-Disposition", httpx.ContentDisposition(disposition, obj.Name))
	if obj.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(obj.Size, 10))
	}
	if thumb {
		w.Header().Set("Cache-Control", "private, max-age=3600")
	} else if disposition == "attachment" {
		var done func()
		w, done = trackDownload(w, r, node.StorageID, full, func() int64 { return obj.Size })
		defer done()
	}
	// A picture and a video are always answered inline, so what tells a file
	// that is TAKEN from one that is shown is the request: the page's own
	// links ask with ?download=1.
	if !thumb && (disposition == "attachment" || r.URL.Query().Get("download") == "1") {
		h.tellDownloaded(r, resolved, node)
	}
	// Slot already claimed above; a half-finished transfer still counts.
	_, _ = io.Copy(w, rc)
}
