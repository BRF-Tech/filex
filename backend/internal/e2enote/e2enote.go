// Package e2enote seals and opens the notes the computers of one encrypted
// folder send each other over the realtime socket (#630): who is editing what,
// what was saved, renamed, deleted. The browser's half is packages/core
// lib/e2enote; both are held to testdata/note-vectors.json, which a third
// implementation writes (testdata/gen_note_vectors.mjs).
//
// The format, and what a reader refuses, is in docs/E2E-ENCRYPTION.md ("Live
// notes"); how the server passes a note on is in docs/REALTIME.md.
//
//	key    = HKDF-SHA-256(folder key, no salt, "filex-e2e-live-v1" ‖ sn), 32 bytes
//	nonce  = 4 zero bytes ‖ ctr (8 bytes, big-endian)
//	data   = "filex-e2e-live-v1" ‖ sn ‖ ctr (8 bytes, big-endian)
//	ct     = AES-256-GCM(key, nonce, JSON padded with spaces to n × 256, data)
//	key id = HKDF-SHA-256(folder key, no salt, "filex-e2e-keyid-v1"), 8 bytes
//
// sn is 16 random bytes a sender draws for each connection, so every key seals
// one connection's notes and the counter is a nonce that never repeats.
//
// ⚠ A note is news, never the truth. Whoever acts on one asks the server for
// the file's version. The seal says "somebody who knows the folder key wrote
// this"; WHO is the server's stamp beside it.
//
// ⚠ The server passes notes on and must never open one: nothing under
// internal/api or internal/realtime may import this package (imports_test.go).
package e2enote

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	liveLabel  = "filex-e2e-live-v1"
	keyIDLabel = "filex-e2e-keyid-v1"

	folderKeyLen = 32
	keyIDLen     = 8
	snLen        = 16
	tagLen       = 16

	// padTo is what a note's length is rounded up to before it is sealed, so
	// the server cannot read a file name's length off it.
	padTo = 256
	// maxSealed is the most the server passes on (realtime.E2ENoteMaxSealed).
	maxSealed = 4096
	// MaxAge is how old a note may be: a reader that has just joined cannot
	// tell an old one played back from a new one by its counter.
	MaxAge = 2 * time.Minute
	// maxCtr is the largest whole number a browser counts to exactly.
	maxCtr = 1<<53 - 1
)

// The actions a note can say.
const (
	Editing = "editing" // the sender has the file open and is changing it
	Saved   = "saved"   // sent AFTER the upload is done, with its version
	Renamed = "renamed" // Path is the old name, NewPath the new one
	Deleted = "deleted"
	Closed  = "closed"
	Rekeyed = "rekeyed" // the folder's key was changed: read the key file again
	Invite  = "invite"  // "let us edit this together"
	Invited = "invited" // the invitation for Path was shown to who has it open
)

func knownAction(a string) bool {
	switch a {
	case Editing, Saved, Renamed, Deleted, Closed, Rekeyed, Invite, Invited:
		return true
	}
	return false
}

// Note is what a sealed note says. Paths are inside the encrypted folder, with
// the REAL names (also where names are encrypted), "/" between them and none in
// front; the last part is the file's name. ⚠ Never a file's content, never a key.
type Note struct {
	Action  string `json:"action"`
	Path    string `json:"path,omitempty"`
	NewPath string `json:"new_path,omitempty"`
	// Version is the server's version of the file the note is about, as the
	// server spells it.
	Version string `json:"version,omitempty"`
	// Host is the sender's computer, as its owner named it.
	Host string `json:"host,omitempty"`
	// At is when it was sealed, in the server's time (Unix milliseconds). Seal
	// fills it in.
	At int64 `json:"at"`
}

// Sealed is a note as it travels, beside its folder's path.
type Sealed struct {
	Key string `json:"key"`
	SN  string `json:"sn"`
	Ctr uint64 `json:"ctr"`
	CT  string `json:"ct"`
}

// Why a note was not sealed or not taken.
var (
	ErrClosed   = errors.New("e2enote: the folder is locked (its key was dropped)")
	ErrTooLong  = errors.New("e2enote: the note is longer than the server passes on")
	ErrAction   = errors.New("e2enote: not something a note says")
	ErrOtherKey = errors.New("e2enote: sealed with another folder key; read the key file again")
	ErrForged   = errors.New("e2enote: the note does not open")
	ErrReplay   = errors.New("e2enote: this note, or a later one of its sender, was already read")
	ErrStale    = errors.New("e2enote: the note is not from the last two minutes")
)

// KeyID names a folder key without giving it away: 8 bytes derived from it, in
// base64url. Two computers with the same id have the same key.
func KeyID(folderKey []byte) (string, error) {
	if len(folderKey) != folderKeyLen {
		return "", errors.New("e2enote: a folder key is 32 bytes")
	}
	b, err := hkdf.Key(sha256.New, folderKey, nil, keyIDLabel, keyIDLen)
	if err != nil {
		return "", err
	}
	return b64(b), nil
}

// Channel seals and reads the notes of one encrypted folder for one program.
// It outlives reconnects: call Joined for every `e2e.joined`. Safe for
// concurrent use; notes are to be sent in the order Seal returned them.
type Channel struct {
	mu     sync.Mutex
	key    []byte // the folder key; nil once closed
	id     string
	now    func() time.Time
	offset time.Duration // the server's clock minus this one

	sn   [snLen]byte // this connection's
	aead cipher.AEAD
	ctr  uint64

	seen map[string]*sender // by sn
}

// sender is what is remembered of one sn.
type sender struct {
	conn int64
	ctr  uint64
	at   int64 // the newest time read from it
}

// New opens the channel of the folder whose key is folderKey (copied; Close
// wipes the copy).
func New(folderKey []byte) (*Channel, error) {
	id, err := KeyID(folderKey)
	if err != nil {
		return nil, err
	}
	c := &Channel{key: append([]byte(nil), folderKey...), id: id, now: time.Now, seen: map[string]*sender{}}
	if err := c.newConnection(); err != nil {
		return nil, err
	}
	return c, nil
}

// KeyID is the id of the key this channel seals with.
func (c *Channel) KeyID() string { return c.id }

// Joined starts a new connection: what is sealed from here on has its own
// random bytes and counts from 1, and times are the server's, whatever this
// computer's clock says. serverNow is `now` of the `e2e.joined` frame. What was
// read before stays remembered.
func (c *Channel) Joined(serverNow int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == nil {
		return ErrClosed
	}
	c.offset = time.UnixMilli(serverNow).Sub(c.now())
	return c.newConnection()
}

func (c *Channel) newConnection() error {
	var sn [snLen]byte
	if _, err := rand.Read(sn[:]); err != nil {
		return err
	}
	aead, err := noteAEAD(c.key, sn[:])
	if err != nil {
		return err
	}
	c.sn, c.aead, c.ctr = sn, aead, 0
	return nil
}

// Close wipes the folder key: the folder was locked.
func (c *Channel) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.key)
	c.key, c.aead, c.seen = nil, nil, map[string]*sender{}
}

func (c *Channel) serverNow() int64 { return c.now().Add(c.offset).UnixMilli() }

// Seal seals n, stamped with the time now.
func (c *Channel) Seal(n Note) (Sealed, error) {
	if !knownAction(n.Action) {
		return Sealed{}, ErrAction
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == nil {
		return Sealed{}, ErrClosed
	}
	n.At = c.serverNow()
	plain, err := json.Marshal(n)
	if err != nil {
		return Sealed{}, err
	}
	if plain, err = pad(plain); err != nil {
		return Sealed{}, err
	}
	c.ctr++
	return Sealed{Key: c.id, SN: b64(c.sn[:]), Ctr: c.ctr, CT: b64(sealWith(c.aead, c.sn[:], c.ctr, plain))}, nil
}

// Open reads a note another member sent. conn is the connection the server
// stamped on it (`from.conn`).
//
// missed says notes of this sender did not arrive in between: ask the server
// what changed in the folder. It can be true beside an error.
//
// On ErrOtherKey the folder's key file is to be read again; every other error
// means the note is to be ignored.
func (c *Channel) Open(conn int64, s Sealed) (n Note, missed bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == nil {
		return Note{}, false, ErrClosed
	}
	if s.Key != c.id {
		return Note{}, false, ErrOtherKey
	}
	sn, ok := unb64(s.SN)
	ct, ok2 := unb64(s.CT)
	if !ok || !ok2 || len(sn) != snLen || len(ct) <= tagLen || len(ct) > maxSealed || s.Ctr < 1 || s.Ctr > maxCtr {
		return Note{}, false, ErrForged
	}
	from := c.seen[s.SN]
	// An sn belongs to the connection it was first read from: somebody else
	// who knows the key could otherwise run its counter up and silence it.
	if from != nil && (from.conn != conn || s.Ctr <= from.ctr) {
		return Note{}, false, ErrReplay
	}
	aead, err := noteAEAD(c.key, sn)
	if err != nil {
		return Note{}, false, err
	}
	plain, err := aead.Open(nil, nonce(s.Ctr), ct, additional(sn, s.Ctr))
	if err != nil {
		return Note{}, false, ErrForged
	}
	// Sealed by a member. Its counter counts from here on, whatever it says.
	c.forgetOld()
	if from == nil {
		from = &sender{conn: conn}
		c.seen[s.SN] = from
	} else {
		missed = s.Ctr != from.ctr+1
	}
	from.ctr = s.Ctr
	if len(plain)%padTo != 0 || json.Unmarshal(plain, &n) != nil {
		from.at = max(from.at, c.serverNow())
		return Note{}, missed, ErrForged
	}
	from.at = max(from.at, n.At)
	if age := c.serverNow() - n.At; age > MaxAge.Milliseconds() || age < -MaxAge.Milliseconds() {
		return Note{}, missed, ErrStale
	}
	if !knownAction(n.Action) {
		// A newer filex says something this one does not know.
		return Note{}, missed, ErrAction
	}
	return n, missed, nil
}

// forgetOld drops senders silent for so long that every note they sent is
// refused by its age: a channel stays open for days and every reconnect of
// every member is a new sn.
func (c *Channel) forgetOld() {
	old := c.serverNow() - 2*MaxAge.Milliseconds()
	for sn, s := range c.seen {
		if s.at < old {
			delete(c.seen, sn)
		}
	}
}

func pad(plain []byte) ([]byte, error) {
	n := (len(plain) + padTo - 1) / padTo * padTo
	if n+tagLen > maxSealed {
		return nil, ErrTooLong
	}
	return append(plain, strings.Repeat(" ", n-len(plain))...), nil
}

func noteAEAD(folderKey, sn []byte) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, folderKey, nil, liveLabel+string(sn), 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sealWith(aead cipher.AEAD, sn []byte, ctr uint64, plain []byte) []byte {
	return aead.Seal(nil, nonce(ctr), plain, additional(sn, ctr))
}

func nonce(ctr uint64) []byte {
	return binary.BigEndian.AppendUint64(make([]byte, 4, 12), ctr)
}

func additional(sn []byte, ctr uint64) []byte {
	return binary.BigEndian.AppendUint64(append([]byte(liveLabel), sn...), ctr)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// unb64 reads the one spelling b64 writes: a second one of the same sn would
// be a second counter for it.
func unb64(s string) ([]byte, bool) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return b, err == nil && b64(b) == s
}
