package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/e2eview"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/textot"
)

// ─────────────────── the working file ───────────────────

// workFile is a text edited together as a file on this disk, for an editor that
// knows nothing of it.
//
// Whoever saves the file saves a version of it, and nobody says which: the one
// the editor read when it started, or one others' changes were written into
// since, if the editor looked again. So the file's texts since the last save
// are kept, and a save is taken for a change of the one it differs least from.
// What the others wrote since that one is then not in the save, and not taken
// back by it either.
type workFile struct {
	path  string
	texts []string    // since the last save, the last is what we know in the file
	ops   []textot.Op // ops[i] makes texts[i+1] of texts[i]
	ahead textot.Op   // makes the session's text of the last one; nil: the same
	// half is what the last look saw, and nobody can say yet whether its writer
	// is done.
	half *string
}

const (
	workTexts     = 64       // this many texts are kept,
	workTextBytes = 64 << 20 // or as many as fit
)

func newWorkFile(path, text string) (*workFile, error) {
	w := &workFile{path: path, texts: []string{text}}
	return w, os.WriteFile(path, []byte(text), 0o600)
}

func (w *workFile) last() string { return w.texts[len(w.texts)-1] }

// theirs adds a change others made to the session's text.
func (w *workFile) theirs(op textot.Op) error {
	if w.ahead == nil {
		w.ahead = op
		return nil
	}
	both, err := textot.Compose(w.ahead, op)
	if err == nil {
		w.ahead = both
	}
	return err
}

// errNotText: what is in the file is not UTF-8.
var errNotText = errors.New("the working file is not UTF-8 text any more; what is in it is not sent")

// look reads the file, and answers what the person changed in it as a change of
// the session's text, nil for nothing. A file that is only just being written
// waits for the next look, unless final.
func (w *workFile) look(final bool) (textot.Op, error) {
	b, err := os.ReadFile(w.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil // an editor is putting another in its place, or the person deleted it
		}
		return nil, err
	}
	now := string(b)
	if now == w.last() {
		w.half = nil
		return nil, nil
	}
	if !final && (w.half == nil || *w.half != now) {
		w.half = &now
		return nil, nil
	}
	w.half = nil
	if !utf8.Valid(b) {
		return nil, errNotText
	}
	return w.saved(now)
}

// saved takes now, which the editor has just written.
func (w *workFile) saved(now string) (textot.Op, error) {
	at, mine := 0, textot.Op(nil)
	for i := len(w.texts) - 1; i >= 0; i-- {
		if op := textot.Diff(w.texts[i], now); mine == nil || op.Cost() < mine.Cost() {
			at, mine = i, op
		}
	}
	theirs := w.ahead
	for i := len(w.ops) - 1; i >= at; i-- {
		if theirs == nil {
			theirs = w.ops[i]
			continue
		}
		var err error
		if theirs, err = textot.Compose(w.ops[i], theirs); err != nil {
			return nil, err
		}
	}
	if theirs != nil {
		var err error
		if theirs, mine, err = textot.Transform(theirs, mine); err != nil {
			return nil, err
		}
		if theirs.Noop() {
			theirs = nil
		}
	}
	w.texts, w.ops, w.ahead = []string{now}, nil, theirs
	if mine.Noop() {
		return nil, nil
	}
	return mine, nil
}

// write puts the session's text into the file, when the file has nothing in it
// that was not looked at.
func (w *workFile) write() error {
	if w.ahead == nil || w.half != nil {
		return nil
	}
	if w.ahead.Noop() {
		w.ahead = nil
		return nil
	}
	text, err := w.ahead.Apply(w.last())
	if err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(w.path), workNew)
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return err
	}
	// ⚠ Looked at once more right before: what the editor has saved meanwhile
	// is not written over.
	if b, err := os.ReadFile(w.path); err != nil || !bytes.Equal(b, []byte(w.last())) {
		_ = os.Remove(tmp)
		return nil
	}
	if err := os.Rename(tmp, w.path); err != nil {
		_ = os.Remove(tmp)
		return nil // the editor holds it open (Windows): at the next look
	}
	w.texts, w.ops, w.ahead = append(w.texts, text), append(w.ops, w.ahead), nil
	for len(w.texts) > 2 && (len(w.texts) > workTexts || len(w.texts)*len(text) > workTextBytes) {
		// Not the first: it is what an editor that never looks again has.
		both, err := textot.Compose(w.ops[0], w.ops[1])
		if err != nil {
			return err
		}
		w.texts = append(w.texts[:1], w.texts[2:]...)
		w.ops = append([]textot.Op{both}, w.ops[2:]...)
	}
	return nil
}

// ─────────────────── where it lies ───────────────────

// workDir is a folder of this user's alone with one working file in it. A lock
// beside it says that its process is there: what a killed one left behind is
// cleared away by the next (sweepWork).
type workDir struct {
	path    string
	release func()
	sent    string
}

// workFrom is where a working file comes from, kept beside it for whoever
// clears it away.
type workFrom struct {
	Name   string `json:"name"` // the working file's
	Server string `json:"server"`
	Remote string `json:"remote"`
	Root   string `json:"root,omitempty"` // the encrypted folder it is in
}

const (
	workPrefix = "edit-"
	workLock   = ".lock"
	// workSent holds the hash of a text the server has: a working file that is
	// another one is not deleted when nobody is left to send it.
	workSent   = ".filex-sent"
	workOrigin = ".filex-from"
	workNew    = ".filex-new"
)

func newWorkDir(root string, from workFrom) (*workDir, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	d := &workDir{path: filepath.Join(root, workPrefix+hex.EncodeToString(id))}
	// ⚠ The lock is there before the folder: another filex that is clearing
	// away takes a folder without one for a dead one's.
	var err error
	if d.release, _, err = filesync.HoldFile(d.path + workLock); err != nil {
		return nil, err
	}
	if err = os.Mkdir(d.path, 0o700); err == nil {
		var b []byte
		if b, err = json.Marshal(from); err == nil {
			err = os.WriteFile(filepath.Join(d.path, workOrigin), b, 0o600)
		}
	}
	if err != nil {
		_ = d.Remove()
		return nil, err
	}
	return d, nil
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Sent says that the server has text.
func (d *workDir) Sent(text string) {
	if text == d.sent {
		return
	}
	if os.WriteFile(filepath.Join(d.path, workSent), []byte(hashOf([]byte(text))), 0o600) == nil {
		d.sent = text
	}
}

func (d *workDir) Remove() error {
	err := os.RemoveAll(d.path)
	d.release()
	_ = os.Remove(d.path + workLock)
	return err
}

// sweepWork deletes the working files nobody holds any more: they are readable
// copies. One with a text in it that was not sent goes to unsaved instead, and
// say is told.
//
// ⚠ Encrypted, when it comes from an encrypted folder. key answers that folder
// when it is unlocked, else nil: the text then stays where it is until somebody
// gives the password. It is never put anywhere else readable, and never deleted.
func sweepWork(root, unsaved string, key func(workFrom) e2eview.Sealed, say func(string)) {
	all, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range all {
		id, isLock := strings.CutSuffix(e.Name(), workLock)
		if !strings.HasPrefix(id, workPrefix) || e.IsDir() == isLock {
			continue
		}
		dir := filepath.Join(root, id)
		release, held, err := filesync.HoldFile(dir + workLock)
		if err != nil {
			continue // somebody is there
		}
		st, err := os.Stat(dir)
		// Where nothing can be locked, only a folder nobody touched for a week
		// is a dead one's.
		if (held || (err == nil && time.Since(st.ModTime()) > 7*24*time.Hour)) && rescueWork(dir, unsaved, key, say) {
			_ = os.RemoveAll(dir)
			release()
			_ = os.Remove(dir + workLock)
			continue
		}
		release()
	}
}

// rescueWork puts the text of a dead run aside, if the server does not have it,
// and reports whether the folder may go.
func rescueWork(dir, unsaved string, key func(workFrom) e2eview.Sealed, say func(string)) bool {
	b, err := os.ReadFile(filepath.Join(dir, workOrigin))
	if errors.Is(err, os.ErrNotExist) {
		return true // it was killed before there was a working file
	}
	var from workFrom
	if err == nil {
		err = json.Unmarshal(b, &from)
	}
	if err != nil || from.Name != filepath.Base(from.Name) {
		// Whether it is from an encrypted folder is not known: nothing is done.
		say("what an earlier `filex coedit edit` left in " + dir + " cannot be told apart; look at it, and delete the folder")
		return false
	}
	at := filepath.Join(dir, from.Name)
	text, err := os.ReadFile(at)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		say(fmt.Sprintf("%s: %v", at, err))
		return false
	}
	if sent, _ := os.ReadFile(filepath.Join(dir, workSent)); len(text) == 0 || hashOf(text) == string(sent) {
		return true
	}
	early := "an earlier `filex coedit edit " + from.Remote + "` was stopped before it had sent everything"
	var sealed e2eview.Sealed
	if from.Root != "" {
		if sealed = key(from); sealed == nil {
			say(early + "; its text stays, readable, in " + at + " until the next `filex coedit edit` in " + from.Root + ", which encrypts it")
			return false
		}
	}
	kept, err := putAside(unsaved, from.Name, sealed, text)
	if err != nil {
		say(fmt.Sprintf("%s; its text, readable, is in %s and could not be put aside: %v", early, at, err))
		return false
	}
	say(early + "; its text is in " + kept)
	return true
}

// putAside keeps a text the server did not get in a folder of its own in
// unsaved: encrypted and with its key file for a folder that is (sealed), as a
// mount keeps what it could not save. at is what to tell the person.
func putAside(unsaved, name string, sealed e2eview.Sealed, text []byte) (at string, err error) {
	if err := os.MkdirAll(unsaved, 0o700); err != nil {
		return "", err
	}
	// ⚠ A folder that encrypts its names does not have one said here either.
	about := strings.ReplaceAll(name, "*", "_") + " "
	if sealed != nil && sealed.HidesNames() {
		about = ""
	}
	dir, err := os.MkdirTemp(unsaved, time.Now().Format("2006-01-02 150405 ")+about)
	if err != nil {
		return "", err
	}
	if sealed == nil {
		at = filepath.Join(dir, name)
		err = os.WriteFile(at, text, 0o600)
	} else {
		at = dir + " (encrypted; `filex decrypt` opens it)"
		err = sealed.Keep(dir, name, bytes.NewReader(text), int64(len(text)))
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return at, nil
}
