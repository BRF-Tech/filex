package handlers

import (
	"errors"
	"mime/multipart"
	"net/http"

	"github.com/brf-tech/filex/backend/internal/filesum"
)

// What an uploader declares about its bytes, and the one answer when they are
// not those (docs/UPLOADS.md → "Checksums").

// uploadHashField is the optional form field that carries the digest of each
// `file[]` part, in the same order; "" for a file that declares none.
const uploadHashField = "hash[]"

const (
	codeChecksumMismatch = "CHECKSUM_MISMATCH"
	codeChecksumInvalid  = "CHECKSUM_INVALID"
)

// declaredBody is what a one-file upload declares: the form's `hash` field,
// else the `hash` query parameter or the Content-Digest header. The form is
// read only when the caller has parsed one.
func declaredBody(r *http.Request) (filesum.Declared, error) {
	if r.MultipartForm != nil {
		if v := r.MultipartForm.Value["hash"]; len(v) > 0 {
			return filesum.Parse(v[0])
		}
	}
	return filesum.FromRequest(r)
}

// verifyDeclaredParts checks every part of a multipart upload that declares a
// digest, before any of them is written: a batch is refused whole. It answers
// the SHA-256 of each checked part, "" for one that declared nothing.
func verifyDeclaredParts(form *multipart.Form, files []*multipart.FileHeader) ([]string, error) {
	sums := make([]string, len(files))
	if form == nil {
		return sums, nil
	}
	given := form.Value[uploadHashField]
	if len(given) == 0 {
		return sums, nil
	}
	if len(given) != len(files) {
		return nil, filesum.ErrBadDeclared
	}
	for i, fh := range files {
		d, err := filesum.Parse(given[i])
		if err != nil {
			return nil, err
		}
		if d.None() {
			continue
		}
		part, err := fh.Open()
		if err != nil {
			return nil, err
		}
		sums[i], err = filesum.Verify(d, part)
		_ = part.Close()
		if err != nil {
			return nil, err
		}
	}
	return sums, nil
}

// refuseChecksum answers an upload refused for its declared digest and reports
// whether it did: 400 for a declaration that is not one, status for bytes that
// are not the declared ones (422 for a file; 400 for a part of one, which the
// client sends again).
func refuseChecksum(w http.ResponseWriter, r *http.Request, status int, err error) bool {
	var mismatch *filesum.MismatchError
	switch {
	case errors.As(err, &mismatch):
		writeError(w, r, status, "checksum_mismatch", nil,
			"code", codeChecksumMismatch, "declared", mismatch.Declared.String(), "received", mismatch.Got)
	case errors.Is(err, filesum.ErrBadDeclared):
		writeError(w, r, http.StatusBadRequest, "checksum_invalid", nil, "code", codeChecksumInvalid, "detail", err.Error())
	default:
		return false
	}
	return true
}
