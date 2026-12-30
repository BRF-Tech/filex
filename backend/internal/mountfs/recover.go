package mountfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/sealedspool"
	"github.com/brf-tech/filex/backend/internal/unsaved"
)

// What becomes of a file an earlier mount did not bring to the server.
//
// ⚠⚠ Nothing happens by itself. The file on the server may be another one by
// now, and the person may have done the work again: they choose, for each file,
// whether it is uploaded, uploaded beside the one that is there, written to
// this computer or thrown away. An upload replaces the version the file was
// made from and no other, the way a save does (save.go), and there is no way to
// have it do more than that.

// LeftFile is one of them.
type LeftFile struct {
	ID string `json:"id"`
	// Server and Account are whose it is, the account as a person calls it.
	Server  string `json:"server"`
	Account string `json:"account,omitempty"`
	// Remote is where on the server it belongs, "" while that is a secret of
	// the encrypted folder Folder; Path is the same in this mount, "" when it is
	// not in it.
	Remote string    `json:"remote,omitempty"`
	Path   string    `json:"path,omitempty"`
	Folder string    `json:"folder,omitempty"`
	Size   int64     `json:"size"`
	Since  time.Time `json:"since"`
	// Unfinished: the program had not saved it, and it may be half of itself.
	Unfinished bool `json:"unfinished,omitempty"`
	// File is the copy the person was told of, and Reason why there had to be
	// one. "" for a file that was on its way when the mount ended.
	File   string `json:"file,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Problem is why not everything can be done with it, "" for nothing.
	Problem LeftProblem     `json:"problem,omitempty"`
	Actions []RecoverAction `json:"actions"`
}

// LeftProblem is what stands in the way of an upload.
type LeftProblem string

const (
	// ProblemAccount: it is another account's, or another server's.
	ProblemAccount LeftProblem = "account"
	// ProblemLocked: its encrypted folder has to be unlocked first.
	ProblemLocked LeftProblem = "locked"
	// ProblemChanged: the server has another version by now.
	ProblemChanged LeftProblem = "changed"
	// ProblemEditing: somebody is editing it.
	ProblemEditing LeftProblem = "editing"
	// ProblemUnreadable: it was being written in an encrypted folder, and what
	// it could be read with was never on the disk.
	ProblemUnreadable LeftProblem = "unreadable"
	// ProblemUnknown: the server could not be asked, or refuses the question.
	ProblemUnknown LeftProblem = "unknown"
	// ProblemUnfinished: see LeftFile.Unfinished.
	ProblemUnfinished LeftProblem = "unfinished"
)

// RecoverAction is what can be done with one.
type RecoverAction string

const (
	// RecoverUpload puts it in the place it was written for.
	RecoverUpload RecoverAction = "upload"
	// RecoverCopy puts it beside that, under a name nobody has.
	RecoverCopy RecoverAction = "copy"
	// RecoverSave writes it to this computer.
	RecoverSave RecoverAction = "save"
	// RecoverDiscard deletes it.
	RecoverDiscard RecoverAction = "discard"
)

// Recovery is a decision.
type Recovery struct {
	ID     string
	Action RecoverAction
	// To is the file, or the folder it goes in, for RecoverSave.
	To string
	// Readable says that the person knows: what comes out of an encrypted folder
	// lies readable on this computer then.
	Readable bool
	// Password or RecoveryKey opens what an encrypted folder's former key
	// closed. Without them the folder has to be unlocked.
	Password, RecoveryKey string
}

// Recovered is what became of it.
type Recovered struct {
	// Remote is where it is on the server, File where on this computer.
	Remote string `json:"remote,omitempty"`
	File   string `json:"file,omitempty"`
	// Already: the server had it, the answer to its upload was lost.
	Already bool `json:"already,omitempty"`
}

// RecoverError is a refusal. Nothing was changed, and the file is still there.
type RecoverError struct {
	Code    string
	Folder  string // for "locked"
	Message string
}

func (e *RecoverError) Error() string { return e.Message }

const (
	RecoverNone    = "none"     // there is no such file any more
	RecoverBusy    = "busy"     // somebody else is deciding about it
	RecoverExists  = "exists"   // Recovery.To is taken
	RecoverPlainly = "readable" // Recovery.Readable is not set
	RecoverCannot  = "cannot"   // that action is not to be had for this file
)

func (f *FS) mine(e *unsaved.Entry) bool {
	return e.Server == f.cfg.Server && (e.Account == f.cfg.Account || e.Account == "" || f.cfg.Account == "")
}

// leftAsk bounds what is asked about one file.
const leftAsk = 30 * time.Second

// Left are the files of every mount of this computer that are not on the server
// and that no running mount will bring there. check asks the server what stands
// in the way of each, and forgets those it turns out to have.
func (f *FS) Left(ctx context.Context, check bool) []LeftFile {
	out := []LeftFile{}
	for _, e := range unsaved.Left(f.cfg.UnsavedDir) {
		l, arrived := f.leftOf(ctx, e, check)
		if arrived {
			if e, release, err := unsaved.Hold(f.cfg.UnsavedDir, e.ID); err == nil {
				e.Drop()
				release()
			}
			continue
		}
		out = append(out, l)
	}
	return out
}

func (f *FS) leftOf(ctx context.Context, e *unsaved.Entry, check bool) (l LeftFile, arrived bool) {
	l = LeftFile{
		ID: e.ID, Server: e.Server, Account: e.AccountName, Remote: e.Remote, Folder: e.Folder,
		Size: e.Size, Since: e.Since, Unfinished: !e.Whole, Reason: e.Reason,
		Actions: []RecoverAction{RecoverUpload, RecoverCopy, RecoverSave, RecoverDiscard},
	}
	if e.Kept {
		l.File = e.File
	}
	without := func(p LeftProblem, not ...RecoverAction) {
		l.Problem = p
		l.Actions = slices.DeleteFunc(l.Actions, func(a RecoverAction) bool { return slices.Contains(not, a) })
	}
	if !e.Whole {
		without(ProblemUnfinished, RecoverUpload)
		if e.Encrypted() {
			without(ProblemUnreadable, RecoverCopy, RecoverSave)
			l.Size = 0
		}
	}
	if !f.mine(e) {
		if l.Problem != ProblemUnreadable {
			without(ProblemAccount, RecoverUpload, RecoverCopy)
		}
		return l, false
	}
	if l.Problem != ProblemUnreadable && e.Encrypted() {
		s, err := f.secretOf(e, Recovery{})
		if err != nil {
			l.Problem = ProblemLocked
			return l, false
		}
		clear(s.Key)
		if l.Remote == "" {
			l.Remote = s.Remote
		}
	}
	if l.Remote != "" {
		if p := f.folderAt(l.Remote); f.Remote(p) == l.Remote {
			l.Path = p
		}
	}
	if !check || l.Problem != "" {
		return l, false
	}
	ctx, cancel := context.WithTimeout(ctx, leftAsk)
	defer cancel()
	c, err := f.contentOf(e, l.Remote, Recovery{})
	if err != nil {
		l.Problem = ProblemUnknown
		return l, false
	}
	defer c.spool.discard()
	if err := f.freeFor(ctx, l.Remote); err != nil {
		l.Problem = ProblemEditing
		return l, false
	}
	switch _, how, err := c.holdAgainst(ctx, l.Remote); {
	case err != nil:
		if _, locked := lockedFolder(err); locked {
			l.Problem = ProblemLocked
		} else {
			l.Problem = ProblemUnknown
		}
	case how == theirsIsOurs:
		return l, true
	case how == theirsIsNew:
		without(ProblemChanged, RecoverUpload)
	}
	return l, false
}

// secretOf opens what of an entry only its folder's key does.
func (f *FS) secretOf(e *unsaved.Entry, r Recovery) (s unsaved.Secret, err error) {
	var b strings.Builder
	if err := f.readKept(e, e.SecretDir(), r, &b); err != nil {
		return s, err
	}
	if err := json.Unmarshal([]byte(b.String()), &s); err != nil {
		return s, errors.New("the record of the file is damaged")
	}
	return s, nil
}

// readKept decrypts what Sealed.Keep wrote into dir.
func (f *FS) readKept(e *unsaved.Entry, dir string, r Recovery, w io.Writer) error {
	var err error
	folder := f.sealedAt(e.Folder)
	if folder != nil {
		if err = folder.ReadKept(dir, w); err == nil {
			return nil
		}
	}
	if (r.Password != "" || r.RecoveryKey != "") && f.cfg.ReadKept != nil {
		return f.cfg.ReadKept(dir, r.Password, r.RecoveryKey, w)
	}
	why := e.Folder + " is an encrypted folder and has to be unlocked first"
	if folder != nil {
		why = fmt.Sprintf("%s has another key now, and the file needs the password the folder had on %s (%v)", e.Folder, e.Since.Local().Format("2006-01-02"), err)
	}
	return &RecoverError{Code: string(ProblemLocked), Folder: e.Folder, Message: why}
}

func (f *FS) sealedAt(remote string) Sealed {
	if f.cfg.Sealed == nil {
		return nil
	}
	return f.cfg.Sealed(remote)
}

// contentOf is the entry as an open file has it, for save.go's questions. Its
// spool is the caller's to discard, which leaves the entry's bytes where they
// are.
func (f *FS) contentOf(e *unsaved.Entry, remote string, r Recovery) (*content, error) {
	c := &content{fs: f, path: f.folderAt(remote), ver: e.Base, there: e.There, size: e.Size, baseSum: e.BaseSum, dirty: true}
	if !e.Encrypted() {
		file, err := os.Open(e.File)
		if err != nil {
			return nil, err
		}
		c.spool = &spool{bytesAt: file, name: e.File, discard: func() { _ = file.Close() }}
		return c, nil
	}
	c.spool = &spool{folder: f.sealedAt(e.Folder)}
	if e.Kept {
		// Decrypted, but not on the disk.
		file, err := sealedspool.New(f.cfg.SpoolDir)
		if err != nil {
			return nil, err
		}
		if err := f.readKept(e, e.File, r, io.NewOffsetWriter(file, 0)); err != nil {
			file.Discard()
			return nil, err
		}
		c.size = file.Size()
		c.spool.bytesAt, c.spool.discard = file, file.Discard
		return c, nil
	}
	s, err := f.secretOf(e, r)
	if err != nil {
		return nil, err
	}
	index, err := e.Index()
	if err != nil {
		return nil, err
	}
	file, err := sealedspool.Open(e.File, s.Key, index)
	clear(s.Key)
	if err != nil {
		return nil, err
	}
	c.size = file.Size()
	c.spool.bytesAt, c.spool.discard = file, file.Discard
	return c, nil
}

// holdAgainst compares c with what the server has at remote now. expect is the
// precondition of an upload that replaces it.
func (c *content) holdAgainst(ctx context.Context, remote string) (expect string, how theirs, err error) {
	now, _, err := c.fs.version(ctx, remote)
	if Classify(err) == ErrNotFound && err != nil {
		return "none", theirsIsBase, nil
	}
	if err != nil {
		return "", theirsIsNew, err
	}
	if how, err = c.compare(ctx, remote, now); err != nil || how != theirsIsBase {
		return "", how, err
	}
	expect, err = c.fs.expect(ctx, remote, now)
	return expect, how, err
}

// freeFor is an error when somebody is editing the file at remote.
func (f *FS) freeFor(ctx context.Context, remote string) error {
	who, err := f.cfg.Client.FileLockOn(ctx, remote)
	if err != nil || who == nil || f.locks.ours(*who) {
		return nil
	}
	return &RecoverError{Code: string(ProblemEditing), Message: printable(editing(*who))}
}

// Recover does what the person chose. An error leaves the file where it is.
func (f *FS) Recover(ctx context.Context, r Recovery) (Recovered, error) {
	e, release, err := unsaved.Hold(f.cfg.UnsavedDir, r.ID)
	switch {
	case errors.Is(err, unsaved.ErrNone):
		return Recovered{}, &RecoverError{Code: RecoverNone, Message: err.Error()}
	case err != nil:
		return Recovered{}, &RecoverError{Code: RecoverBusy, Message: err.Error()}
	}
	defer release()
	if r.Action == RecoverDiscard {
		e.Drop()
		return Recovered{}, nil
	}
	l, _ := f.leftOf(ctx, e, false)
	if !slices.Contains(l.Actions, r.Action) {
		switch {
		case l.Problem == ProblemAccount:
			return Recovered{}, &RecoverError{Code: string(l.Problem), Message: fmt.Sprintf("the file belongs to the account %s at %s", l.Account, l.Server)}
		case l.Unfinished:
			return Recovered{}, &RecoverError{Code: string(l.Problem), Message: "the file was still being written, and is not whole"}
		}
		return Recovered{}, &RecoverError{Code: RecoverCannot, Message: "that cannot be done with this file"}
	}
	if l.Remote == "" { // of a folder that is locked, or has another key by now
		s, err := f.secretOf(e, r)
		if err != nil {
			return Recovered{}, err
		}
		clear(s.Key)
		l.Remote = s.Remote
	}
	if r.Action != RecoverSave && e.Encrypted() && f.sealedAt(e.Folder) == nil {
		return Recovered{}, &RecoverError{Code: string(ProblemLocked), Folder: e.Folder, Message: e.Folder + " is an encrypted folder and has to be unlocked first"}
	}
	if r.Action == RecoverSave && e.Encrypted() && !r.Readable {
		return Recovered{}, &RecoverError{Code: RecoverPlainly, Message: "the file belongs to an end-to-end encrypted folder, and would lie readable on this computer"}
	}
	c, err := f.contentOf(e, l.Remote, r)
	if err != nil {
		return Recovered{}, err
	}
	defer c.spool.discard()
	var done Recovered
	switch r.Action {
	case RecoverUpload:
		done, err = c.putBack(ctx, l.Remote)
	case RecoverCopy:
		done, err = c.putBeside(ctx, l.Remote)
	case RecoverSave:
		done, err = c.saveHere(l.Remote, r)
	default:
		err = &RecoverError{Code: RecoverCannot, Message: "that is nothing to be done with a file"}
	}
	if err != nil {
		return Recovered{}, err
	}
	c.spool.discard() // Windows deletes no open file
	e.Drop()
	if done.Remote != "" {
		if p := f.folderAt(done.Remote); f.Remote(p) == done.Remote {
			f.Forget(p)
			f.transferred(p, TransferUploaded, c.size)
		}
	}
	return done, nil
}

var errChangedSince = &RecoverError{Code: string(ProblemChanged), Message: "the server has another version of the file by now, and it was not replaced"}

// putBack uploads c to where it was written for, unless somebody else's version
// is there.
func (c *content) putBack(ctx context.Context, remote string) (Recovered, error) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return Recovered{}, err
	}
	if err := c.fs.freeFor(ctx, remote); err != nil {
		return Recovered{}, err
	}
	for range 3 {
		expect, how, err := c.holdAgainst(ctx, remote)
		switch {
		case err != nil:
			return Recovered{}, err
		case how == theirsIsOurs:
			return Recovered{Remote: remote, Already: true}, nil
		case how == theirsIsNew:
			return Recovered{}, errChangedSince
		case how == theirsMoved:
			continue
		}
		_, err = c.send(ctx, rp.Dir(), rp.Base(), expect, c.size)
		if errors.Is(err, cliclient.ErrPreconditionFailed) {
			continue
		}
		return Recovered{Remote: remote}, err
	}
	return Recovered{}, errChangedSince
}

func (c *content) putBeside(ctx context.Context, remote string) (Recovered, error) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return Recovered{}, err
	}
	name, _, err := c.sendBeside(ctx, rp, c.size)
	if err != nil {
		return Recovered{}, err
	}
	return Recovered{Remote: rp.Dir().Join(name).String()}, nil
}

// saveHere writes c to this computer, over nothing.
func (c *content) saveHere(remote string, r Recovery) (Recovered, error) {
	at := r.To
	if at == "" || !filepath.IsAbs(at) {
		return Recovered{}, &RecoverError{Code: RecoverCannot, Message: "a whole path on this computer is needed to save the file to"}
	}
	if st, err := os.Stat(at); err == nil && st.IsDir() {
		_, rel, _ := strings.Cut(remote, "://")
		at = filepath.Join(at, localname.Alias(path.Base(rel), runtime.GOOS))
	}
	made := false
	err := writeNew(at, func(w io.Writer) error {
		made = true
		_, err := io.Copy(w, io.NewSectionReader(c.spool, 0, c.size))
		return err
	})
	if errors.Is(err, fs.ErrExist) {
		return Recovered{}, &RecoverError{Code: RecoverExists, Message: at + " is there already, and was not replaced"}
	}
	if err != nil {
		if made {
			_ = os.Remove(at) // half of it
		}
		return Recovered{}, err
	}
	return Recovered{File: at}, nil
}
