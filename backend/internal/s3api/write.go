package s3api

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/protoperm"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Writing and deleting objects.
//
// The bytes are the easy half. What makes a write correct is everything that
// has to happen around it — the node row, the parent chain, the search index,
// the thumbnail, the quota and the write hook — and all of that lives in
// internal/protocolsync, shared with /dav and with every protocol still to
// come. Reimplementing it here is the mistake this package is written to
// avoid.

// putObject stores an object.
func (h *Handler) putObject(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage, key string) {
	ctx := r.Context()
	if key == "" {
		WriteError(w, r, http.StatusBadRequest, "InvalidRequest", "a key may not be empty")
		return
	}
	if isDirKey(key) {
		// ⚠⚠ A key ending in "/" is a DIRECTORY MARKER — how every S3 client
		// that presents folders creates one, because S3 itself has no
		// directories. Refusing it means `mkdir` fails over the endpoint: s3fs
		// reported "Input/output error" and no folder could be created at all
		// (2026-08-16). Creating a FILE with a trailing separator would be
		// worse — every other filex surface shows that as a broken entry — so
		// the marker maps onto the thing filex actually has: a directory.
		h.putDirectoryMarker(w, r, p, st, key)
		return
	}
	if st.ReadOnly {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "this bucket is read-only")
		return
	}

	set, err := p.ACL(ctx, st)
	if err != nil {
		internalError(w, r, "permissions", err)
		return
	}
	// ⚠ AccessDenied here, unlike a read. A write that cannot happen must SAY
	// so: answering NoSuchKey would make a client retry forever against a
	// bucket it can see. The existence-oracle argument does not apply — the
	// caller already proved it can see this bucket to get here.
	if !h.writable(p, set, key, h.writeNeed(ctx, st, key)) {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "you do not have write access to this key")
		return
	}

	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "InternalError", "storage unavailable")
		return
	}
	writer, ok := drv.(storage.Writer)
	if !ok {
		// A backend that cannot write says so with the right code rather than
		// failing in a way a client reads as a transient error and retries.
		WriteError(w, r, http.StatusNotImplemented, "NotImplemented", "this storage does not support writes")
		return
	}
	// Who may encrypt, once the storage said it takes writes: under the
	// approval policy the question spends the approval.
	if h.refusesEncryption(w, r, st, key) {
		return
	}

	// ⚠⚠ aws-chunked framing. When a client signs the payload as it streams
	// the BODY IS NOT THE OBJECT: it is the object cut into length-prefixed,
	// individually signed chunks. Writing it through verbatim would store the
	// framing inside the file — silent corruption. See chunked.go.
	body, size, cerr := h.requestBody(r)
	if cerr != nil {
		writeBodyError(w, r, cerr)
		return
	}

	// The per-user ceiling, checked BEFORE the bytes land. Checking afterwards
	// means the disk already holds what the quota was meant to prevent.
	if u := auth.UserFrom(ctx); u != nil && h.cfg.Quota != nil {
		if err := h.cfg.Quota.CheckFileOn(ctx, u.ID, st.ID, size, size); err != nil {
			WriteError(w, r, http.StatusRequestEntityTooLarge, "EntityTooLarge", err.Error())
			return
		}
	}

	// The digest is computed as the bytes go past, so the ETag this returns is
	// the real MD5 and the read path never has to re-read the object to learn
	// it (see etag.go for why a synthesised value is not an option).
	began := time.Now()
	digest := md5.New()
	sums := newChecksumSet(r.Header)
	var hashed io.Reader = sums.Wrap(io.TeeReader(body, digest))

	// Into an encrypted folder only what is encrypted (internal/plaindoor).
	taken, err := h.door().Take(ctx, st.ID, key, hashed)
	if errors.Is(err, plaindoor.ErrBody) {
		if bodyMismatched(body) {
			err = ErrDecodedLength
		}
		writeBodyError(w, r, err)
		return
	}
	if h.refusesPlaintext(w, r, err) {
		return
	}
	hashed = taken

	// The last moment at which the bytes this PUT is about to replace still
	// exist -- see writehook/overwrite.go. Single-part only: anything above a
	// client's multipart threshold lands in completeMultipartUpload instead,
	// which carries its own guard.
	done, err := writehook.Overwrite(ctx, st.ID, key)
	defer done()
	if err != nil {
		logInternal(r, "preserve the existing object", err)
		WriteError(w, r, http.StatusServiceUnavailable, "ServiceUnavailable", preserveMessage)
		return
	}
	mimeType := mimeFor(r, key)
	ctx, err = filesum.WriteWithMime(ctx, writer, key, hashed, size, mimeType)
	if err != nil {
		if bodyMismatched(body) {
			// A driver that writes in place (local disk) has already put the
			// bytes before the refusal under the key: they are not the object
			// the client declared, so they go, as after a failed checksum.
			if del, ok := drv.(storage.Deleter); ok {
				_ = del.Delete(context.WithoutCancel(ctx), key)
			}
			writeBodyError(w, r, ErrDecodedLength)
			return
		}
		h.storageFailed(w, r, true, err)
		return
	}
	// ⚠ The size the quota and the per-file limit were asked with is the one
	// the client declared, so a chunked body has to be exactly that long. A
	// driver that took `size` bytes never looks for the end of the body; this
	// does, and an object whose body went on is removed rather than kept.
	if err := bodyFinish(body); err != nil {
		if del, ok := drv.(storage.Deleter); ok {
			_ = del.Delete(context.WithoutCancel(ctx), key)
		}
		writeBodyError(w, r, err)
		return
	}
	sum := hex.EncodeToString(digest.Sum(nil))

	// ⚠⚠ The integrity check the client asked for, before anything downstream
	// believes the object. On a mismatch the bytes are removed rather than
	// left: the object under this key is provably not what the caller sent, and
	// keeping it would publish corruption under a name somebody trusts. (The
	// overwrite is already destructive by then — every S3 PUT is — so the
	// choice is between corrupt bytes and no bytes, and no bytes is the one a
	// client can act on.)
	if err := sums.Verify(trailersOf(body)); err != nil {
		if del, ok := drv.(storage.Deleter); ok {
			_ = del.Delete(context.WithoutCancel(ctx), key)
		}
		status, code := checksumErrorCode(err)
		WriteError(w, r, status, code, err.Error())
		return
	}

	// ⚠ Bookkeeping on a WithoutCancel context: the bytes are already on the
	// driver, so a client that hangs up now must not leave the node row
	// missing — the file would be invisible in the UI until the next sync run.
	sctx := context.WithoutCancel(ctx)
	h.sync().Write(protocolsync.UploadBegan(sctx, began), st, key, size, mimeType)
	// The client's own timestamp, if it sent one — applied AFTER the write, or
	// the write would stamp it back to now. See meta.go for why this decides
	// whether a sync ever settles.
	h.applyMtime(sctx, drv, st, key, r.Header)
	if stat, serr := drv.Stat(sctx, key); serr == nil {
		h.etags.put(etagKey(st.ID, key, stat.Size, stat.Mtime), sum)
	}

	w.Header().Set("ETag", `"`+sum+`"`)
	w.Header().Set("x-amz-request-id", requestID(r))
	w.WriteHeader(http.StatusOK)
}

// emptyMD5 is the ETag of zero bytes. A directory marker is a zero-byte
// object, and clients compare the value they get back.
const emptyMD5 = "d41d8cd98f00b204e9800998ecf8427e"

// isDirKey reports whether a key names a directory marker.
func isDirKey(key string) bool { return strings.HasSuffix(key, "/") }

// dirOf strips the marker's trailing slash.
func dirOf(key string) string { return strings.TrimSuffix(key, "/") }

// putDirectoryMarker creates the folder a client is asking for.
func (h *Handler) putDirectoryMarker(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage, key string) {
	ctx := r.Context()
	dir := dirOf(key)
	if dir == "" {
		WriteError(w, r, http.StatusBadRequest, "InvalidRequest", "a key may not be empty")
		return
	}
	// ⚠ A marker carries no bytes. Accepting a body here would silently throw
	// it away, so a client that meant to upload a file to a path ending in "/"
	// is told rather than left to discover an empty folder later.
	if r.ContentLength > 0 {
		WriteError(w, r, http.StatusBadRequest, "InvalidRequest",
			"a key ending in a slash names a folder and cannot carry content")
		return
	}
	if st.ReadOnly {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "this bucket is read-only")
		return
	}
	set, err := p.ACL(ctx, st)
	if err != nil {
		internalError(w, r, "permissions", err)
		return
	}
	if !h.writable(p, set, dir, perm.FilesCreate) {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "you do not have write access to this key")
		return
	}
	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "InternalError", "storage unavailable")
		return
	}
	if h.refusesPlaintext(w, r, h.door().Name(ctx, st.ID, dir)) {
		return
	}
	mk, ok := drv.(storage.Mkdirer)
	if !ok {
		WriteError(w, r, http.StatusNotImplemented, "NotImplemented", "this storage cannot create folders")
		return
	}
	if err := mk.Mkdir(ctx, dir); err != nil {
		h.storageFailed(w, r, true, err)
		return
	}
	h.sync().FolderMade(context.WithoutCancel(ctx), st, dir)

	w.Header().Set("ETag", `"`+emptyMD5+`"`)
	w.Header().Set("x-amz-request-id", requestID(r))
	w.WriteHeader(http.StatusOK)
}

// deleteObject moves an object to the trash.
//
// ⚠ To the TRASH, not to oblivion — the owner's decision, and the same rule on
// every protocol (2026-08-15). S3 clients delete in bulk, so this is also the
// path that fills the trash fastest; the retention policy and its sweeper are
// what keep that bounded.
func (h *Handler) deleteObject(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage, key string) {
	ctx := r.Context()
	// A client removing a folder deletes its marker. The slash is the client's
	// spelling of the same path, so it is dropped below; whether the folder
	// goes is deletesNothing's to say - only an EMPTY one does.
	named := key
	key = strings.TrimSuffix(key, "/")
	if key == "" {
		WriteError(w, r, http.StatusBadRequest, "InvalidRequest", "a key may not be empty")
		return
	}
	if st.ReadOnly {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "this bucket is read-only")
		return
	}
	set, err := p.ACL(ctx, st)
	if err != nil {
		internalError(w, r, "permissions", err)
		return
	}
	if !h.writable(p, set, key, perm.FilesDelete) {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "you do not have write access to this key")
		return
	}

	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "InternalError", "storage unavailable")
		return
	}
	// S3 deletes at most the one object named, never what is under a prefix
	// (deletesNothing): a folder that still holds anything stays, and so does
	// a directory asked for without its slash. The answer is the success S3
	// gives a delete of a key it does not hold.
	if deletesNothing(ctx, drv, named) {
		w.Header().Set("x-amz-request-id", requestID(r))
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// The bytes and the rows under the storage's row gate (Syncer.Discard,
	// Purge; issue #201): a storage scan never judges the catalogue between
	// the two. The gate is waited for on the request; once it is held, the
	// bytes and the rows go on a context the client cannot cancel (sec055).
	out, terr := h.sync().Discard(ctx, st, drv, key)
	switch {
	case terr == nil && out.Trashed:
	case terr == nil && out.Missing:
		// ⚠ Deleting something that is not there is a SUCCESS in S3, not a
		// 404. Clients delete optimistically and treat an error as a failed
		// operation to retry; answering 404 turns a no-op into a retry loop.
		// (Discard dropped whatever rows were left.)
	case errors.Is(terr, trash.ErrUnsupported):
		// No trash on this storage: the delete is for good — files.purge.
		if !set.Can(key, perm.FilesPurge) {
			WriteError(w, r, http.StatusForbidden, "AccessDenied", "permission denied: your account lacks the files.purge permission")
			return
		}
		del, ok := drv.(storage.Deleter)
		if !ok {
			WriteError(w, r, http.StatusNotImplemented, "NotImplemented", "this storage cannot delete")
			return
		}
		// The bytes are gone for good, so the rows go too rather than sitting
		// in the trash behind a Restore that could never work.
		if derr := h.sync().Purge(ctx, st, key, func(ctx context.Context) error {
			if derr := del.Delete(ctx, key); derr != nil && !storage.Gone(derr) {
				return derr
			}
			return nil
		}); derr != nil {
			h.storageFailed(w, r, true, derr)
			return
		}
	default:
		h.storageFailed(w, r, true, terr)
		return
	}

	w.Header().Set("x-amz-request-id", requestID(r))
	w.WriteHeader(http.StatusNoContent)
}

// writable applies the confinement, the grant and — when need is set — the
// per-user permission (internal/perm) for a mutation. need == "" keeps the
// plain ≥editor level (aborting or listing a multipart upload already
// authorised when it was created).
func (h *Handler) writable(p *protocolauth.Principal, set *acl.Set, key string, need perm.Perm) bool {
	// Internal trees are not writable through the gateway either: a caller who
	// could PUT over .versions/42/1 could destroy the very history the
	// overwrite guard exists to keep, and the guard skips internal paths so
	// nothing would snapshot it first.
	//
	// writegate: filex's own directories (syspath.Mounted — InDir; the keep
	// marker is an ordinary object here) and app locks, the question every
	// write door asks. The set is this request's own, so a freeze taken a
	// second ago counts.
	if writegate.Check(set, 0, writegate.Writes(key).As(syspath.Mounted)) != nil {
		return false
	}
	if c := p.Confine; c != nil && c.Rel != "" {
		if key != c.Rel && !strings.HasPrefix(key, c.Rel+"/") {
			return false
		}
	}
	if set.Effective(key) < acl.LevelEditor {
		return false
	}
	return need == "" || set.Can(key, need)
}

// writeNeed is what writing key's bytes is: files.modify when an object is
// there to replace, files.create when not.
func (h *Handler) writeNeed(ctx context.Context, st *model.Storage, key string) perm.Perm {
	drv, err := h.cfg.Resolver(st.ID)
	return protoperm.WriteNeed(ctx, drv, err, key)
}

// refusesEncryption is who may encrypt (internal/e2epolicy) at an S3 write
// that puts an object at key on st (PUT, the start of a multipart upload, a
// CopyObject's destination): CREATING an encrypted folder's key file or a
// `.fxe` needs the policy and files.encrypt, and under the approval policy
// spends an approval. A replace of an object that is there is never asked; a
// "folder" with the name — a prefix, which the object would sit beside — is
// not one (protoperm.EncryptionAllowed, the question every protocol shares).
//
// It answers the request itself and reports whether it did: AccessDenied for
// the rule's no, InternalError for a rule that could not be decided — a
// failed lookup is not a refusal.
func (h *Handler) refusesEncryption(w http.ResponseWriter, r *http.Request, st *model.Storage, key string) bool {
	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		drv = nil // nothing to look at: counted as a create
	}
	switch protoperm.EncryptionAllowed(r.Context(), h.cfg.E2EPolicy, drv, st, key) {
	case protoperm.EncryptionRefused:
		WriteError(w, r, http.StatusForbidden, "AccessDenied", encryptionRefusedMsg)
	case protoperm.EncryptionUndecided:
		WriteError(w, r, http.StatusInternalServerError, "InternalError", protoperm.ErrEncryptionUndecided.Error())
	default:
		return false
	}
	return true
}

// door is the rule that nothing readable is put into an end-to-end encrypted
// folder, the one every protocol asks (internal/plaindoor).
func (h *Handler) door() plaindoor.Door {
	return plaindoor.Door{Store: h.cfg.Store, Resolve: h.cfg.Resolver}
}

// refusedDrain is how much of a refused body is still read.
const refusedDrain = 64 << 20

// refusesPlaintext answers the door's verdict, and reports whether there was
// anything to answer.
func (h *Handler) refusesPlaintext(w http.ResponseWriter, r *http.Request, err error) bool {
	if err == nil {
		return false
	}
	status, code, msg := plaintextAnswer(r, err)
	// A client still sending when the connection closes sees a broken pipe and
	// tries again, not the answer: the body is read out first, up to a bound.
	_, _ = io.CopyN(io.Discard, r.Body, refusedDrain)
	WriteError(w, r, status, code, msg)
	return true
}

// plaintextAnswer is AccessDenied for a refusal and ServiceUnavailable, which a
// client tries again, when nobody could tell; the message is the reason, in the
// account's language.
func plaintextAnswer(r *http.Request, err error) (int, string, string) {
	if plaindoor.Refused(err) {
		return http.StatusForbidden, "AccessDenied", plaindoor.Say(r.Context(), err)
	}
	logInternal(r, "encrypted folder lookup", err)
	return http.StatusServiceUnavailable, "ServiceUnavailable", plaindoor.Say(r.Context(), err)
}

// encryptionRefusedMsg is the AccessDenied sentence of refusesEncryption.
const encryptionRefusedMsg = "creating an encrypted folder or file is not allowed here"

// mimeFor picks the content type to record: what the client declared, else a
// guess from the extension. The declared value wins because the client knows
// what it uploaded and the extension is only a hint.
func mimeFor(r *http.Request, key string) string {
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" && ct != "application/octet-stream" {
		return ct
	}
	if ext := path.Ext(key); ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	return "application/octet-stream"
}

// ─────────────────────────── bulk delete ───────────────────────────

// DeleteObjectsRequest is the body of a bulk delete (POST /bucket?delete).
type DeleteObjectsRequest struct {
	XMLName xml.Name `xml:"Delete"`
	// Quiet suppresses the per-key success entries, which is what rclone and
	// mc ask for — a thousand <Deleted> elements per batch is a lot of XML
	// nobody reads.
	Quiet   bool                 `xml:"Quiet"`
	Objects []DeleteObjectsEntry `xml:"Object"`
}

// DeleteObjectsEntry is one key to delete.
type DeleteObjectsEntry struct {
	Key string `xml:"Key"`
}

// DeleteResult is the response.
type DeleteResult struct {
	XMLName xml.Name           `xml:"http://s3.amazonaws.com/doc/2006-03-01/ DeleteResult"`
	Deleted []DeletedEntry     `xml:"Deleted,omitempty"`
	Errors  []DeleteErrorEntry `xml:"Error,omitempty"`
}

// DeletedEntry reports one success.
type DeletedEntry struct {
	Key string `xml:"Key"`
}

// DeleteErrorEntry reports one failure.
type DeleteErrorEntry struct {
	Key     string `xml:"Key"`
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

// maxBulkDelete is S3's own per-request ceiling. Beyond it a client is told to
// split the batch rather than being served a request that could tie up the
// handler for minutes.
const maxBulkDelete = 1000

// deleteObjects handles a bulk delete.
//
// ⚠ The response is 200 with PER-KEY results, not a single status: a batch
// where nine keys succeed and one fails is neither a success nor a failure,
// and collapsing it either way loses what the client needs to retry. This is
// the one place in the protocol where partial failure is normal.
func (h *Handler) deleteObjects(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage) {
	ctx := r.Context()
	if st.ReadOnly {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "this bucket is read-only")
		return
	}

	var req DeleteObjectsRequest
	body := http.MaxBytesReader(w, r.Body, 8<<20)
	if err := xml.NewDecoder(body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "MalformedXML", "the delete request body could not be parsed")
		return
	}
	if len(req.Objects) == 0 {
		WriteError(w, r, http.StatusBadRequest, "MalformedXML", "no keys in the delete request")
		return
	}
	if len(req.Objects) > maxBulkDelete {
		WriteError(w, r, http.StatusBadRequest, "MalformedXML", "too many keys in one request")
		return
	}

	set, err := p.ACL(ctx, st)
	if err != nil {
		internalError(w, r, "permissions", err)
		return
	}
	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "InternalError", "storage unavailable")
		return
	}

	out := DeleteResult{}
	for _, o := range req.Objects {
		key := strings.TrimPrefix(o.Key, "/")
		if key == "" {
			out.Errors = append(out.Errors, DeleteErrorEntry{Key: o.Key, Code: "InvalidRequest", Message: "empty key"})
			continue
		}
		// The same rule as a single DeleteObject (keyError): a key that is a
		// second spelling of another path names nothing here.
		if kerr := keyError(key); kerr != nil {
			code, msg := keyErrorCode(kerr)
			out.Errors = append(out.Errors, DeleteErrorEntry{Key: o.Key, Code: code, Message: msg})
			continue
		}
		// Chrooted callers name each object as they see it; the answer echoes
		// o.Key untouched, so the client reads its own spelling back.
		if c := chrootOf(p); c != nil {
			key = chrootJoin(c, key)
		}
		rel := strings.TrimSuffix(key, "/")
		if rel == "" {
			out.Errors = append(out.Errors, DeleteErrorEntry{Key: o.Key, Code: "InvalidRequest", Message: "empty key"})
			continue
		}
		if !h.writable(p, set, rel, perm.FilesDelete) {
			out.Errors = append(out.Errors, DeleteErrorEntry{Key: o.Key, Code: "AccessDenied", Message: "no write access to this key"})
			continue
		}
		// The one object named, as a single DeleteObject (deletesNothing): a
		// folder that still holds anything is not deleted, and the entry is
		// reported Deleted all the same - S3 reports success for a key it
		// does not hold.
		if deletesNothing(ctx, drv, key) {
			if !req.Quiet {
				out.Deleted = append(out.Deleted, DeletedEntry{Key: o.Key})
			}
			continue
		}
		// Each key's bytes and rows under the storage's row gate
		// (Syncer.Discard, issue #201) - one key at a time, so a scan waits
		// for one object, not for the whole batch.
		res, terr := h.sync().Discard(ctx, st, drv, rel)
		switch {
		case terr == nil && res.Trashed:
		case terr == nil && res.Missing:
			// Already gone counts as deleted — see deleteObject.
		default:
			_, code, msg := storageAnswer(terr)
			if code == "InternalError" {
				slog.Warn("s3api: bulk delete", slog.String("key", key), slog.Any("err", terr))
			}
			out.Errors = append(out.Errors, DeleteErrorEntry{Key: o.Key, Code: code, Message: msg})
			continue
		}
		if !req.Quiet {
			out.Deleted = append(out.Deleted, DeletedEntry{Key: o.Key})
		}
	}
	WriteXML(w, r, http.StatusOK, out)
}

// requestBody returns the object's real bytes and its real size, unwrapping
// aws-chunked framing when the client used it.
//
// ⚠ Two lengths are in play and confusing them is a quiet bug: Content-Length
// describes the FRAMED body, x-amz-decoded-content-length the object. Handing
// the first to the driver records the framing overhead as part of the file.
//
// ⚠ A chunked body is held to its declared decoded length (exactBody): the
// caller decides the quota and the per-file limit on that number before a
// byte is read. A plain body needs no wrapper: net/http already holds it to
// its Content-Length.
func (h *Handler) requestBody(r *http.Request) (io.Reader, int64, error) {
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	if !IsChunked(payloadHash) {
		if r.ContentLength < 0 {
			// The driver contract wants a size, and guessing truncates the
			// object. Refuse rather than write a partial file that looks whole.
			return nil, 0, errNoContentLength
		}
		return r.Body, r.ContentLength, nil
	}
	if !chunkedSupported(payloadHash) {
		return nil, 0, fmt.Errorf("%w: %s", errUnsupportedStreaming, payloadHash)
	}

	size, err := decodedLength(r.Header.Get("X-Amz-Decoded-Content-Length"))
	if err != nil {
		return nil, 0, err
	}

	sr, err := Parse(r)
	if err != nil {
		return nil, 0, ErrChunkFraming
	}
	verify := payloadHash == streamingSigned || payloadHash == streamingSignedTrailer
	secret := ""
	if verify {
		// The chunk chain is keyed by the same secret the request was signed
		// with, and the request has already been verified by the time a
		// handler runs — so looking it up again is a lookup, not a second
		// authentication.
		if _, s, lerr := h.cfg.Auth.AccessKey(r.Context(), sr.AccessKeyID); lerr == nil {
			secret = s
		} else if errors.Is(lerr, protocolauth.ErrUnavailable) {
			return nil, 0, lerr
		} else {
			return nil, 0, ErrChunkSignature
		}
	}
	return newExactBody(newChunkedReader(r.Body, sr, secret, sr.Signature, verify), size), size, nil
}

// bodyFinish checks, after a successful write, that a chunked body ended
// exactly where it said it would (exactBody.finish). A plain body: nil.
func bodyFinish(body io.Reader) error {
	if eb, ok := body.(*exactBody); ok {
		return eb.finish()
	}
	return nil
}

// bodyMismatched reports whether a chunked body was already caught not
// matching its declared length, so a failed write is answered as the
// client's mistake rather than the storage's.
func bodyMismatched(body io.Reader) bool {
	eb, ok := body.(*exactBody)
	return ok && eb.mismatched()
}

// trailersOf returns the trailing headers of a chunked body, or nil.
//
// ⚠ Only meaningful once the body has been read to EOF — the trailer is at the
// end, which is the whole reason a client uses one.
func trailersOf(body io.Reader) map[string]string {
	if eb, ok := body.(*exactBody); ok {
		return eb.cr.Trailers()
	}
	if cr, ok := body.(*chunkedReader); ok {
		return cr.Trailers()
	}
	return nil
}

var (
	errNoContentLength      = errors.New("Content-Length is required")
	errUnsupportedStreaming = errors.New("this streaming payload variant is not supported")
)

// writeBodyError answers a body that could not be read, in the words of the
// failure's kind: what it wraps is for the log.
func writeBodyError(w http.ResponseWriter, r *http.Request, err error) {
	status, code := chunkedError(err)
	message := "the request body could not be read"
	for _, kind := range []error{errNoContentLength, errUnsupportedStreaming, ErrChunkSignature, ErrDecodedLength, ErrChunkFraming} {
		if errors.Is(err, kind) {
			message = kind.Error()
			break
		}
	}
	if status >= http.StatusInternalServerError && status != http.StatusNotImplemented {
		message = internalMessage
		logInternal(r, "read the request body", err)
	}
	WriteError(w, r, status, code, message)
}

// chunkedError maps a body-decoding failure onto an S3 code.
func chunkedError(err error) (int, string) {
	switch {
	case errors.Is(err, protocolauth.ErrUnavailable):
		return http.StatusInternalServerError, "InternalError"
	case errors.Is(err, errNoContentLength):
		return http.StatusLengthRequired, "MissingContentLength"
	case errors.Is(err, errUnsupportedStreaming):
		return http.StatusNotImplemented, "NotImplemented"
	case errors.Is(err, ErrChunkSignature):
		return http.StatusForbidden, "SignatureDoesNotMatch"
	case errors.Is(err, ErrDecodedLength):
		// S3's own word for a body that is not the length it declared.
		return http.StatusBadRequest, "IncompleteBody"
	case errors.Is(err, ErrChunkFraming):
		return http.StatusBadRequest, "InvalidRequest"
	default:
		return http.StatusBadRequest, "InvalidRequest"
	}
}
