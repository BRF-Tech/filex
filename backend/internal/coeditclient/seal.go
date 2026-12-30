package coeditclient

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// The sealing of a session, as packages/core lib/e2eoffice.ts does it: the
// same labels, the same authenticated data, the same reader's refusals. ⚠ Any
// change here is a change there (testdata/browser-log.json, go-log.json).

const (
	keyBytes = 32
	ivLen    = 12

	labelKey   = "filex-oo-sk-v1"
	labelEntry = "filex-oo-v1"
	labelBlob  = "filex-oo-blob-v1"
	infoLog    = "filex-oo-log"
	infoBlob   = "filex-oo-blob"

	baseBlob = "base"
)

// sessionKeys are what the session's key gives: one seals the log's entries,
// one the base document. (The third, for cursors, is not used here.)
type sessionKeys struct{ log, blob cipher.AEAD }

func newGCM(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func deriveKeys(raw []byte, sid string) (sessionKeys, error) {
	if len(raw) != keyBytes {
		return sessionKeys{}, fmt.Errorf("coeditclient: a session key is %d bytes", keyBytes)
	}
	one := func(info string) (cipher.AEAD, error) {
		k, err := hkdf.Key(sha256.New, raw, []byte(sid), info, keyBytes)
		if err != nil {
			return nil, err
		}
		defer clear(k)
		return newGCM(k)
	}
	log, err := one(infoLog)
	if err != nil {
		return sessionKeys{}, err
	}
	blob, err := one(infoBlob)
	return sessionKeys{log: log, blob: blob}, err
}

// bound is a sealed thing's authenticated data: its label and fields as a JSON
// array, spelled as JSON.stringify spells it.
func bound(label string, fields ...any) []byte {
	return plainJSON(append([]any{label}, fields...))
}

// plainJSON is v as JSON.stringify writes it (<, > and & as they are).
func plainJSON(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(err) // strings, numbers and textot.Op only
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

// seal is iv ‖ AES-GCM.
func seal(a cipher.AEAD, plain, data []byte) ([]byte, error) {
	iv := make([]byte, ivLen, ivLen+len(plain)+a.Overhead())
	if _, err := rand.Read(iv); err != nil {
		return nil, err
	}
	return a.Seal(iv, iv, plain, data), nil
}

func unseal(a cipher.AEAD, sealed, data []byte) ([]byte, bool) {
	if len(sealed) <= ivLen {
		return nil, false
	}
	plain, err := a.Open(nil, sealed[:ivLen], sealed[ivLen:], data)
	return plain, err == nil
}

// wrapKey seals a session's key with the folder key, for the server to keep.
func wrapKey(folderKey, raw []byte, sid, doc string) (string, error) {
	a, err := newGCM(folderKey)
	if err != nil {
		return "", err
	}
	b, err := seal(a, raw, bound(labelKey, sid, doc))
	return base64.StdEncoding.EncodeToString(b), err
}

// unwrapKey opens it, with the folder's key or the one before it.
func unwrapKey(folderKeys [][]byte, wrapped, sid, doc string) ([]byte, bool) {
	sealed, err := base64.StdEncoding.DecodeString(wrapped)
	if err != nil {
		return nil, false
	}
	for _, k := range folderKeys {
		if len(k) == 0 {
			continue
		}
		a, err := newGCM(k)
		if err != nil {
			continue
		}
		if raw, ok := unseal(a, sealed, bound(labelKey, sid, doc)); ok && len(raw) == keyBytes {
			return raw, true
		}
	}
	return nil, false
}

// header is where an entry stands and who wrote it: all of it is authenticated.
type header struct {
	sid    string
	seq    uint64
	client string
	ctr    uint64
	kind   string
}

func (h header) data() []byte { return bound(labelEntry, h.sid, h.seq, h.client, h.ctr, h.kind) }

func sealEntry(a cipher.AEAD, h header, prev string, body any) ([]byte, error) {
	return seal(a, plainJSON(struct {
		P string `json:"p"`
		B any    `json:"b"`
	}{prev, body}), h.data())
}

func openEntry(a cipher.AEAD, h header, ct []byte) (prev string, body json.RawMessage, ok bool) {
	plain, ok := unseal(a, ct, h.data())
	if !ok {
		return "", nil, false
	}
	// As the browser reads it: a byte order mark is passed over, broken UTF-8
	// is no entry, and a name counts only as it is spelled.
	plain = bytes.TrimPrefix(plain, []byte("\ufeff"))
	var v map[string]json.RawMessage
	if !utf8.Valid(plain) || json.Unmarshal(plain, &v) != nil || v == nil {
		return "", nil, false
	}
	if p := v["p"]; len(p) == 0 || p[0] != '"' || json.Unmarshal(p, &prev) != nil {
		return "", nil, false
	}
	return prev, v["b"], true
}

func digest(ct []byte) string {
	d := sha256.Sum256(ct)
	return hex.EncodeToString(d[:])
}

func sealBlob(a cipher.AEAD, sid, name string, b []byte) ([]byte, error) {
	return seal(a, b, bound(labelBlob, sid, name))
}

func openBlob(a cipher.AEAD, sid, name string, sealed []byte) ([]byte, bool) {
	return unseal(a, sealed, bound(labelBlob, sid, name))
}

// Problem is why a log was not taken.
type Problem string

const (
	// Gap: an entry is missing or repeated.
	Gap Problem = "gap"
	// Forged: a sealed entry does not open: another key, another place, or
	// altered.
	Forged Problem = "forged"
	// Chain: an entry does not name the sealed entry before it.
	Chain Problem = "chain"
	// Replay: a writer's counter went back.
	Replay Problem = "replay"
	// UnknownKind: a kind nobody writes in a text's session.
	UnknownKind Problem = "kind"
	// Unfit: the change does not fit the text, or is not one.
	Unfit Problem = "unfit"
)

// LogError says the session's log is not what its members wrote. Nothing after
// it is taken, sent or saved: the text would no longer be everybody's.
type LogError struct {
	Seq     uint64
	Problem Problem
}

func (e *LogError) Error() string {
	return fmt.Sprintf("the editing session's log is not what its members wrote (entry %d: %s)", e.Seq, e.Problem)
}

// The relay's entries as they come over the socket.
type wireEntry struct {
	Seq     uint64  `json:"seq"`
	Kind    string  `json:"kind"`
	Client  string  `json:"client"`
	At      int64   `json:"at"`
	Ctr     uint64  `json:"ctr"`
	CT      []byte  `json:"ct"`
	Member  *Member `json:"member"`
	Through uint64  `json:"through"`
}

const (
	kindText  = "text"
	kindJoin  = "join"
	kindLeave = "leave"
	kindSaved = "saved"
)

// logReader takes a session's entries in order and refuses the first that is
// not what its writer sealed, and everything after it (OfficeLogReader).
type logReader struct {
	key    cipher.AEAD
	sid    string
	head   uint64
	last   string // digest of the last sealed entry
	ctrs   map[string]uint64
	failed *LogError
}

func newLogReader(key cipher.AEAD, sid string) *logReader {
	return &logReader{key: key, sid: sid, ctrs: map[string]uint64{}}
}

// read answers a text entry's body, nil for the relay's own entries.
func (r *logReader) read(e wireEntry) (json.RawMessage, error) {
	if r.failed != nil {
		return nil, r.failed
	}
	refuse := func(p Problem) (json.RawMessage, error) {
		r.failed = &LogError{Seq: e.Seq, Problem: p}
		return nil, r.failed
	}
	if e.Seq != r.head+1 {
		return refuse(Gap)
	}
	switch e.Kind {
	case kindJoin, kindLeave, kindSaved:
		r.head = e.Seq
		return nil, nil
	case kindText:
	default:
		return refuse(UnknownKind)
	}
	if len(e.CT) == 0 || e.Ctr < 1 {
		return refuse(Forged)
	}
	prev, body, ok := openEntry(r.key, header{sid: r.sid, seq: e.Seq, client: e.Client, ctr: e.Ctr, kind: e.Kind}, e.CT)
	switch {
	case !ok:
		return refuse(Forged)
	case prev != r.last:
		return refuse(Chain)
	case e.Ctr <= r.ctrs[e.Client]:
		return refuse(Replay)
	}
	r.ctrs[e.Client] = e.Ctr
	r.last = digest(e.CT)
	r.head = e.Seq
	return body, nil
}
