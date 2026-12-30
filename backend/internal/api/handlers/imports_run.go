package handlers

// One run of an import from another cloud: what happens to each entry the
// transfer engine (ops.Transfer) walks past. The design is in package
// importer's comment.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/importer"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/webdav"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/tenant"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Why an entry was not brought: the code its record keeps, said to the person
// by server.import.reason.<code>.
const (
	importReasonName      = "name"       // a name filex or the storage does not take
	importReasonReserved  = "reserved"   // one of filex's own names
	importReasonTaken     = "taken"      // skip: something has the name here; failed: of the other kind
	importReasonForbidden = "forbidden"  // the person may not write there
	importReasonLocked    = "locked"     // an app holds what is there
	importReasonQuota     = "quota"      // no room
	importReasonTooLarge  = "too_large"  // over the per-file limit, theirs or the storage's
	importReasonEncrypted = "encrypted"  // it would land in an encrypted folder unencrypted
	importReasonGone      = "gone"       // listed, and not there when it was read
	importReasonRead      = "unreadable" // the source would not give it
	importReasonWrite     = "write"      // the storage would not take it
	importReasonSnapshot  = "snapshot"   // what is there could not be kept as a version first
	importReasonDeep      = "too_deep"   // more folders inside each other than filex follows
	importReasonMissed    = "missed"     // at the source, and the run did not come past it
	importReasonSize      = "size"       // it goes on past the size the source gave
	importReasonMany      = "too_many"   // a folder with more in it than filex lists
	importReasonUnknown   = "encryption_unknown"
	importReasonAside     = "aside" // here whole, under the name it was written as
)

// importReasonText is a reason as a sentence. here is the entry's place at the
// destination.
func importReasonText(lang, reason, here string) string {
	return srvtext.Text(lang, "server.import.reason."+reason, srvtext.Vars{"name": path.Base(here)})
}

// importReasons is every reason, for the catalogue's test.
var importReasons = []string{
	importReasonName, importReasonReserved, importReasonTaken, importReasonForbidden, importReasonLocked, importReasonQuota,
	importReasonTooLarge, importReasonEncrypted, importReasonGone, importReasonRead, importReasonWrite, importReasonSnapshot,
	importReasonDeep, importReasonMissed, importReasonSize, importReasonMany, importReasonAside,
	importReasonUnknown,
}

// importMaxEntries is how many files and folders one import goes through: what
// the source lists is its own word, and every entry costs a row and a request.
// server.error.import_too_many says the number.
var importMaxEntries atomic.Int64

func init() { importMaxEntries.Store(1_000_000) }

func tooManyEntries() error {
	return &importer.Refusal{Code: importer.CodeTooMany}
}

// importAskEvery is how long the person's rights and whether a folder is
// encrypted are taken as they were last read: a run lasts hours.
const importAskEvery = 3 * time.Second

var (
	// errImportLonger: the source sent more than the size it gave.
	errImportLonger = errors.New("the file is larger than its server said")
	// errImportSettled ends a file whose record says already what became of it.
	errImportSettled = errors.New("settled")
	// errImportOver answers a read that comes after the driver's own answer.
	errImportOver = errors.New("import: this file is over")
)

// importRefusal is a decision about one entry, already made: its reason.
type importRefusal struct {
	reason string
	err    error
}

func (e *importRefusal) Error() string { return "import: " + e.reason }
func (e *importRefusal) Unwrap() error { return e.err }

func refuseImport(reason string, err error) error { return &importRefusal{reason: reason, err: err} }

// importRun is one run.
type importRun struct {
	h   *Imports
	job *model.ImportJob
	run *ops.ImportRun
	st  *model.Storage
	dst storage.Driver
	src *importSourceReader
	sy  *protocolsync.Syncer

	// What the source was opened with, and why the run may not go on (allowed).
	from   *model.ImportSource
	secret string
	rules  importer.Rules
	open   importer.Source
	stop   error

	// mu is held by the file under way while its bytes are judged
	// (importBody.Read): a driver may read them on a goroutine of its own, and
	// go on after its Write has answered. The run takes it to end the file
	// (retire), and from then on everything here is the run's alone.
	mu sync.Mutex

	set    *acl.Set
	setAt  time.Time
	encDir string // the folder encrypted was last asked about
	encAt  time.Time
	encErr error

	entries int64 // come past, in the walk under way

	counts    model.ImportCounts
	seenFiles int64
	seenBytes int64
	savedAt   time.Time

	// The file under way (the walk carries one at a time).
	cur *importCarry
}

// importCarry is one file between Place and OnFile.
type importCarry struct {
	rec *model.ImportFile
	// was is the record as it is without this attempt: what is written back
	// when the attempt comes to nothing.
	was model.ImportFile
	// to is the file's own place and there what was at it when the bytes were
	// asked for, at the time at.
	to    string
	there *storage.Object
	at    time.Time
	// land is where the bytes are written: a name beside to, moved onto it once
	// they have all arrived. Only an object store is given to itself: it puts a
	// whole object or nothing, and checks what is at to just before the last
	// bytes are handed over (importBody.whole).
	land string
	// ours: what a failure leaves at land is this run's, and is removed.
	ours bool
	// aside is the file an earlier run could not give its name (replace).
	aside string
	o     storage.Object

	seen    int64 // bytes read
	granted int64 // bytes the quota has been asked for, of a file of unknown size
	refused error // why this side stopped reading
	settled bool  // the record is written; nothing is left to say
	over    bool  // the driver has answered: nothing that reads on counts

	// On an object store, from its last look at to (landing); where the file is
	// written over in place, its turn (turns).
	held importHold
}

// importHold keeps a hold (importRun.hold) from the goroutine that hands the
// last bytes over to the one that writes the file's row. One that comes when
// the file is over already, a request the driver gave up on, is let go at once.
type importHold struct {
	mu      sync.Mutex
	release func()
	over    bool
}

// put replaces what is held with release; nil only lets go.
func (h *importHold) put(release func()) {
	h.mu.Lock()
	old := h.release
	h.release = release
	if h.over && release != nil {
		h.release = nil
		defer release()
	}
	h.mu.Unlock()
	if old != nil {
		old()
	}
}

func (h *importHold) end() {
	h.mu.Lock()
	h.over = true
	h.mu.Unlock()
	h.put(nil)
}

func (c *importCarry) direct() bool { return c.land == c.to }

// importSourceReader is the source with its last read failure kept: a file
// whose bytes stopped coming fails as a WRITE of the destination, and the
// person is told which side it was. It holds the source to what it said: no
// more bytes than the size it listed.
type importSourceReader struct {
	storage.Driver
	run     *importRun
	readErr error
}

// Stat keeps its failure like Read.
func (s *importSourceReader) Stat(ctx context.Context, p string) (storage.Object, error) {
	o, err := s.Driver.Stat(ctx, p)
	s.readErr = err
	return o, err
}

// List keeps its failure like Read. A file's type is read from its name: the
// source's word for it would be stored, and served, as filex's own.
func (s *importSourceReader) List(ctx context.Context, p string) ([]storage.Object, error) {
	objs, err := s.Driver.List(ctx, p)
	s.readErr = err
	for i := range objs {
		if objs[i].Kind != storage.KindFile {
			continue
		}
		objs[i].Mime = mimeByExt(objs[i].Name)
		if objs[i].SizeUnknown() {
			objs[i].Size = -1 // "I do not know", as a driver's Write takes it
		}
	}
	return objs, err
}

func (s *importSourceReader) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	c := s.run.cur
	if c == nil {
		return nil, errors.New("import: read without a place")
	}
	s.readErr = nil
	rc, err := s.Driver.Read(ctx, p)
	if err != nil {
		s.readErr = err
		return nil, err
	}
	b := &importBody{rc: rc, ctx: ctx, r: s.run, c: c}
	if c.o.Size == 0 {
		// An empty file's body may never be read.
		s.run.mu.Lock()
		err := b.whole(b.more())
		s.run.mu.Unlock()
		if err != nil {
			_ = rc.Close()
			return nil, err
		}
	}
	return b, nil
}

// importBody is a file's bytes on their way: exactly as many as the source
// said, or, when it did not say, as many as the person has room for.
type importBody struct {
	rc    io.ReadCloser
	ctx   context.Context
	r     *importRun
	c     *importCarry
	got   int64 // read so far; c.seen is what counts of it
	ended bool
	err   error
}

func (b *importBody) Close() error { return b.rc.Close() }

func (b *importBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	if b.ended {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	known := b.c.o.Size >= 0
	if known {
		p = p[:min(int64(len(p)), b.c.o.Size-b.got)]
	}
	n, err := b.rc.Read(p)
	b.got += int64(n)
	last := known && b.got == b.c.o.Size && (err == nil || errors.Is(err, io.EOF))
	var more error
	if last {
		more = b.more()
	}
	// Everything that waits for the source is above: retire waits for this.
	b.r.mu.Lock()
	defer b.r.mu.Unlock()
	if b.c.over {
		b.err = errImportOver
		return 0, b.err
	}
	b.c.seen = b.got
	// Asked once they are read: a read may have waited long for them.
	if err := b.r.allowed(b.ctx); err != nil {
		return 0, b.refuse(err)
	}
	switch {
	case err != nil && !errors.Is(err, io.EOF):
		return 0, b.broke(err)
	case last:
		// The last of it is handed over only when it is the last.
		if err := b.whole(more); err != nil {
			return 0, err
		}
		return n, nil
	case known && err != nil:
		return 0, b.broke(io.ErrUnexpectedEOF)
	case known:
		return n, nil
	}
	if rerr := b.room(); rerr != nil {
		return 0, b.refuse(rerr)
	}
	if err != nil {
		if lerr := b.landing(); lerr != nil {
			return 0, lerr
		}
		if n == 0 {
			return 0, io.EOF
		}
	}
	return n, nil
}

// broke is a failure of the source.
func (b *importBody) broke(err error) error {
	b.err, b.r.src.readErr = err, err
	return err
}

// refuse is a decision of this side.
func (b *importBody) refuse(err error) error {
	b.err, b.c.refused = err, err
	return err
}

// more is nil when the source has no more to give than it said.
func (b *importBody) more() error {
	var one [1]byte
	n, err := io.ReadFull(b.rc, one[:])
	switch {
	case n > 0:
		return errImportLonger
	case !errors.Is(err, io.EOF):
		return err
	}
	return nil
}

// whole lets the file take its place, given what more answered.
func (b *importBody) whole(more error) error {
	if more != nil {
		return b.broke(more)
	}
	return b.landing()
}

// landing is the last moment before an object store has the object: what is
// there is looked at, and kept, now. Everywhere else landedFile does it.
func (b *importBody) landing() error {
	b.ended = true
	if !b.c.direct() || !storage.ObjectByObject(b.r.dst) {
		return nil
	}
	// The name is this file's from here until its row is written.
	b.c.held.put(nil)
	release, err := b.r.hold(b.ctx, b.c.to, b.c.aside)
	if err != nil {
		return b.refuse(err)
	}
	b.c.held.put(release)
	to, _, settled, err := b.r.take(b.ctx, b.c)
	switch {
	case err != nil:
		return b.refuse(err)
	case settled:
		return b.refuse(errImportSettled)
	case to != b.c.to:
		// The object's name was given when it began. The next run numbers it.
		return b.refuse(refuseImport(importReasonTaken, nil))
	}
	return nil
}

// room asks the quota and the size limit for a file whose size nobody knows, a
// step ahead of the bytes read.
func (b *importBody) room() error {
	c := b.c
	if c.seen <= c.granted {
		return nil
	}
	var replacing int64
	if c.there != nil {
		replacing = c.there.Size
	}
	ask := func(n int64) error {
		if err := checkWriteQuota(b.ctx, b.r.h.ops.store, b.r.st.ID, n, replacing); err != nil {
			return err
		}
		c.granted = n
		return nil
	}
	if ask(c.seen+min(max(c.seen, 1<<20), 64<<20)) == nil {
		return nil
	}
	return ask(c.seen)
}

// RunImport implements ops.Importer.
func (h *Imports) RunImport(ctx context.Context, run *ops.ImportRun) (ops.ImportCounts, error) {
	r, closeSrc, err := h.newImportRun(ctx, run)
	if err != nil {
		return ops.ImportCounts{}, err
	}
	defer closeSrc()
	ctx = r.ctx(ctx)
	defer func() { _ = h.ops.store.SetImportCounts(context.WithoutCancel(ctx), r.job.ID, r.counts) }()

	// Counted first: the progress is out of something, and "done" is compared
	// with it below.
	foundFiles, foundBytes, err := r.count(ctx)
	if err != nil {
		return ops.ImportCounts{}, err
	}
	run.Found(ctx, int(foundFiles), foundBytes)
	// ⚠ A folder, and nothing else: ops.Transfer carries a single file
	// without asking Place.
	if o, err := r.src.Stat(ctx, r.job.SourcePath); err != nil || o.Kind != storage.KindDirectory {
		if stop := r.sourceDown(ctx); stop != nil {
			return ops.ImportCounts{}, importStop(stop)
		}
		return ops.ImportCounts{}, apierr.New("import_folder_gone", nil, nil)
	}

	hooks := ops.TransferHooks{
		Place:   r.place,
		Failed:  r.failed,
		OnDir:   func(_, dst string) { r.landedDir(ctx, dst) },
		OnFile:  func(_, _ string, size int64, sum string) { r.landedFile(ctx, size, sum) },
		OnBytes: run.Bytes,
	}
	skipped, err := ops.Transfer(ctx, r.src, r.dst, r.job.SourcePath, r.job.DestPath, hooks)
	r.dropHalf(ctx)
	if err != nil {
		if stop := importStop(err); stop != nil || ctx.Err() != nil {
			return r.opCounts(), errors.Join(stop, ctx.Err())
		}
		if stop := r.sourceDown(ctx); stop != nil {
			return r.opCounts(), importStop(stop)
		}
		return r.opCounts(), apierr.New("import_destination_refused", nil, err)
	}
	for _, s := range skipped {
		r.settle(ctx, r.record(ctx, s.Path, storage.Object{Kind: storage.KindDirectory}), model.ImportFileFailed, importReasonDeep)
	}
	if r.seenFiles != foundFiles || r.seenBytes != foundBytes {
		if err := r.reconcile(ctx); err != nil {
			return r.opCounts(), err
		}
	}
	run.Found(ctx, int(r.counts.Found), r.counts.FoundBytes)
	return r.opCounts(), nil
}

// importStop is why the whole run ends, as the operation's row keeps it: a
// code and its values, no address and no cause.
func importStop(err error) error {
	var ref *importer.Refusal
	if errors.As(err, &ref) {
		return apierr.New(ref.Code, ref.Params, nil)
	}
	return nil
}

func (h *Imports) newImportRun(ctx context.Context, run *ops.ImportRun) (*importRun, func(), error) {
	store := h.ops.store
	job, err := store.GetImportJobByOp(ctx, run.OpID)
	if err != nil {
		return nil, nil, fmt.Errorf("import: its row: %w", err)
	}
	if !h.switches.Enabled() {
		return nil, nil, apierr.New("import_disabled", nil, nil)
	}
	u, err := store.GetUser(ctx, job.UserID)
	if err != nil || u == nil || !u.Enabled {
		return nil, nil, apierr.New("import_destination_gone", nil, nil)
	}
	st, err := store.GetStorage(ctx, job.StorageID)
	if err != nil || st == nil || !st.Enabled || !db.StampStands(ctx, store, job.TenantID, job.StorageID) {
		return nil, nil, apierr.New("import_destination_gone", nil, nil)
	}
	if st.ReadOnly {
		return nil, nil, apierr.New("read_only", nil, nil)
	}
	dst, err := h.ops.resolver(st.ID)
	if err != nil {
		return nil, nil, apierr.New("import_destination_gone", nil, nil)
	}
	row, err := store.GetImportSource(ctx, job.SourceID)
	if err != nil {
		return nil, nil, apierr.New("import_source_not_found", nil, nil)
	}
	secret, err := h.secretOf(row)
	if err != nil {
		return nil, nil, importStop(err)
	}
	// Read before the source is opened with them: a change in between is one
	// allowed sees.
	rules := h.switches.Rules()
	src, err := importer.Open(ctx, row, secret, rules)
	if err != nil {
		if stop := importStop(err); stop != nil {
			return nil, nil, stop
		}
		return nil, nil, err
	}
	r := &importRun{
		h: h, job: job, run: run, st: st, dst: dst, sy: h.ops.sync(),
		src: &importSourceReader{Driver: src}, from: row, secret: secret, rules: rules, open: src,
	}
	r.src.run = r
	h.used(ctx, row.ID)
	return r, func() { r.open.CloseIdle() }, nil
}

// used says that the source's credential is in use (Sweep).
func (h *Imports) used(ctx context.Context, source int64) {
	if err := h.ops.store.TouchImportSource(context.WithoutCancel(ctx), source); err != nil {
		slog.Warn("import: write that a credential was used", slog.Int64("source", source), slog.String("err", err.Error()))
	}
}

// allowed asks the administrator's two switches again, before every entry and
// in the middle of a file: a run lasts hours. Switched off, it ends. Where the
// addresses that may be reached have changed, the source is opened again under
// the new rules, and the run ends unless it answers there too.
func (r *importRun) allowed(ctx context.Context) error {
	if r.stop != nil {
		return r.stop
	}
	if !r.h.switches.Enabled() {
		r.stop = &importer.Refusal{Code: "import_disabled"}
		return r.stop
	}
	rules := r.h.switches.Rules()
	if rules == r.rules {
		return nil
	}
	src, err := importer.Open(ctx, r.from, r.secret, rules)
	if err == nil {
		if _, err = src.Stat(ctx, r.job.SourcePath); importer.Classify(err) == nil {
			if ctx.Err() != nil {
				src.CloseIdle()
				return ctx.Err()
			}
			r.open.CloseIdle()
			r.src.Driver, r.open, r.rules = src, src, rules
			return nil
		}
		src.CloseIdle()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	ref := importer.Classify(err)
	if ref == nil {
		ref = &importer.Refusal{Code: importer.CodeUnreachable, Err: err}
	}
	r.stop = ref
	return r.stop
}

// next is asked before every entry: whether the run may go on, once it has a
// place to (ops.ImportRun.Turn).
func (r *importRun) next(ctx context.Context) error {
	if err := r.run.Turn(ctx); err != nil {
		return err
	}
	return r.allowed(ctx)
}

// turns waits until nobody else is writing to the files names, and keeps them
// so (writehook.Turn): what is kept as a version of a file is what the import
// then replaces. In one order, so that two that want the same ones do not wait
// for each other.
func (r *importRun) turns(ctx context.Context, names ...string) (release func(), err error) {
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "" })
	slices.Sort(names)
	var held []func()
	release = func() {
		for _, done := range slices.Backward(held) {
			done()
		}
	}
	for _, n := range slices.Compact(names) {
		done, err := writehook.Turn(ctx, r.st.ID, n)
		if err != nil {
			release()
			return nil, err
		}
		held = append(held, done)
	}
	return release, nil
}

// hold keeps everybody else away while a file takes its place: nobody writes to
// it (turns), and enter. In this order, as everywhere.
func (r *importRun) hold(ctx context.Context, names ...string) (release func(), err error) {
	written, err := r.turns(ctx, names...)
	if err != nil {
		return nil, err
	}
	in, err := r.enter(ctx, names...)
	if err != nil {
		written()
		return nil, err
	}
	return func() {
		in()
		written()
	}, nil
}

// enter is hold for a run that has the files' turns: the names are nobody
// else's to give or to take (writehook.Names), and no scan of the storage judges
// between the bytes and the row (rowgate).
func (r *importRun) enter(ctx context.Context, names ...string) (release func(), err error) {
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "" })
	turn, err := writehook.Names(ctx, writehook.TurnWait, r.st.ID, names...)
	if err != nil {
		return nil, err
	}
	gate, err := rowgate.MoveCtx(ctx, r.st.ID)
	if err != nil {
		turn()
		return nil, err
	}
	return func() {
		gate()
		turn()
	}, nil
}

// ctx is the run's context as the person who asked: every rule below reads
// the caller there. The account is read now, not as it was when they asked.
func (r *importRun) ctx(ctx context.Context) context.Context {
	u, err := r.h.ops.store.GetUser(ctx, r.job.UserID)
	if err != nil || u == nil {
		return ctx // newImportRun has just read it; without one every rule refuses
	}
	ctx = auth.WithUser(ctx, u)
	if r.h.MultiTenant {
		ctx = tenant.WithScope(ctx, auth.ScopeForUser(ctx, r.h.ops.store, u))
	}
	return ctx
}

func (r *importRun) opCounts() ops.ImportCounts {
	c := r.counts
	return ops.ImportCounts{Done: int(c.Copied + c.Unchanged + c.Skipped + c.Failed), Failed: int(c.Failed), Skipped: int(c.Skipped)}
}

func (r *importRun) step(ctx context.Context) {
	r.run.Step(ctx, r.opCounts())
	if time.Since(r.savedAt) > 2*time.Second {
		r.savedAt = time.Now()
		_ = r.h.ops.store.SetImportCounts(context.WithoutCancel(ctx), r.job.ID, r.counts)
	}
}

// rel is a source path as the records name it: inside the import's folder.
func (r *importRun) rel(src string) string {
	return strings.Trim(strings.TrimPrefix(strings.Trim(src, "/"), strings.Trim(r.job.SourcePath, "/")), "/")
}

// walk lists the source from dir down, calling fn for every entry; fn answers
// whether to go into a folder. A folder that cannot be listed goes to
// unlisted. It only counts and compares: carrying is ops.Transfer's.
func (r *importRun) walk(ctx context.Context, dir string, depth int, guard *storage.CycleGuard, fn func(p string, o storage.Object) bool) error {
	if err := r.next(ctx); err != nil {
		return errors.Join(importStop(err), ctx.Err())
	}
	objs, err := r.src.List(ctx, dir)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if stop := r.sourceDown(ctx); stop != nil {
			return importStop(stop)
		}
		if depth == 0 {
			if errors.Is(err, storage.ErrNotFound) {
				return apierr.New("import_folder_gone", nil, nil)
			}
			if errors.Is(err, webdav.ErrAnswerTooLarge) {
				return importStop(tooManyEntries())
			}
			return apierr.New("import_folder_unreadable", nil, nil)
		}
		return nil // the transfer meets it again, and says so
	}
	for _, o := range objs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if r.entries++; r.entries > importMaxEntries.Load() {
			return importStop(tooManyEntries())
		}
		p := path.Join(dir, o.Name)
		into := fn(p, o)
		if o.Kind == storage.KindDirectory && into && !syspath.IsDirName(o.Name) && guard.Enter(o, depth+1) {
			if err := r.walk(ctx, p, depth+1, guard, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *importRun) count(ctx context.Context) (files, bytes int64, err error) {
	defer func() { r.entries = 0 }()
	err = r.walk(ctx, r.job.SourcePath, 0, storage.NewCycleGuard(), func(_ string, o storage.Object) bool {
		if o.Kind == storage.KindFile {
			files++
			bytes += max(o.Size, 0)
		}
		return true
	})
	return files, bytes, err
}

// reconcile runs when the transfer did not come past what was counted: it
// walks the source once more and accounts for every file that has no record
// of this run, by name. That is a file that appeared, moved or was changed
// meanwhile, or one below a folder that could not be opened.
func (r *importRun) reconcile(ctx context.Context) error {
	var failedDir string
	r.entries = 0
	return r.walk(ctx, r.job.SourcePath, 0, storage.NewCycleGuard(), func(p string, o storage.Object) bool {
		rel := r.rel(p)
		under := failedDir != "" && strings.HasPrefix(rel, failedDir+"/")
		if !under {
			failedDir = ""
		}
		rec := r.lookup(ctx, rel)
		here := rec != nil && rec.Run == r.job.Run
		if o.Kind == storage.KindDirectory {
			if here && rec.State == model.ImportFileFailed && !under {
				failedDir = rel
			}
			return true
		}
		switch {
		case under:
			// Its folder's record says why; the count says how many.
			r.found(o)
			r.counts.Failed++
		case !here:
			r.found(o)
			r.settle(ctx, r.record(ctx, p, o), model.ImportFileFailed, importReasonMissed)
		}
		return true
	})
}

func (r *importRun) found(o storage.Object) {
	r.counts.Found++
	r.counts.FoundBytes += max(o.Size, 0)
}

// lookup is the record of rel, nil without one.
func (r *importRun) lookup(ctx context.Context, rel string) *model.ImportFile {
	rec, err := r.h.ops.store.GetImportFile(ctx, r.job.ID, rel)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("import: read a record", slog.Int64("import", r.job.ID), slog.String("err", err.Error()))
		}
		return nil
	}
	return rec
}

// record is the entry's record, a new one when it has none.
func (r *importRun) record(ctx context.Context, src string, o storage.Object) *model.ImportFile {
	rel := r.rel(src)
	rec := r.lookup(ctx, rel)
	if rec == nil {
		rec = &model.ImportFile{ImportID: r.job.ID, SrcPath: rel}
	}
	rec.IsDir = o.Kind == storage.KindDirectory
	return rec
}

func (r *importRun) save(ctx context.Context, rec *model.ImportFile) {
	rec.Run = r.job.Run
	if err := r.h.ops.store.SaveImportFile(context.WithoutCancel(ctx), rec); err != nil {
		slog.Warn("import: write a record", slog.Int64("import", r.job.ID), slog.String("err", err.Error()))
	}
}

// settle ends an entry skipped or failed, with why.
func (r *importRun) settle(ctx context.Context, rec *model.ImportFile, state, reason string) {
	if rec.IsDir {
		// A folder that could not be opened counts as one.
		r.counts.Found++
	}
	if state == model.ImportFileSkipped {
		r.counts.Skipped++
	} else {
		r.counts.Failed++
	}
	if state == model.ImportFileFailed && isImportPart(rec.DstPath) {
		// Whatever stopped this attempt, the file an earlier one brought is
		// still under the name it was written as: that is what to say.
		if _, err := r.dst.Stat(context.WithoutCancel(ctx), rec.DstPath); err == nil {
			reason = importReasonAside
		}
	}
	// ⚠ What an earlier run brought stays recorded at its place: the file is
	// still there, and the next run must not take it for somebody else's.
	rec.State, rec.Reason = state, reason
	r.save(ctx, rec)
	r.step(ctx)
}

func sameImportSource(rec *model.ImportFile, o storage.Object) bool {
	if rec.SrcSize != o.Size || rec.SrcMtime != unixOf(o.Mtime) {
		return false
	}
	return rec.SrcEtag == "" || o.Etag == "" || len(o.Etag) > 255 || rec.SrcEtag == o.Etag
}

func unixOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// place is ops.TransferHooks.Place: where the entry goes, or that it is
// settled already.
func (r *importRun) place(ctx context.Context, src, dst string, o storage.Object) (string, bool, error) {
	r.src.readErr = nil
	if err := r.next(ctx); err != nil {
		return "", false, err
	}
	// The source may list something else than what was counted.
	if r.entries++; r.entries > importMaxEntries.Load() {
		return "", false, tooManyEntries()
	}
	if o.Kind == storage.KindDirectory {
		if err := leafname.Check(o.Name); err != nil {
			return "", false, err
		}
		to, err := r.placeDir(ctx, src, dst, o)
		return to, err == nil, err
	}
	r.seenFiles++
	r.seenBytes += max(o.Size, 0)
	r.found(o)
	// Whatever is there already: the name is another server's word, and it
	// becomes a path here.
	if err := leafname.Check(o.Name); err != nil {
		return "", false, err
	}
	rec := r.record(ctx, src, o)

	if rec.State == model.ImportFileCopying {
		// A run that ended without a word was at this file.
		if done, err := r.resume(ctx, rec, o); done || err != nil {
			return "", false, err
		}
	}
	if rec.DstPath != "" {
		got, err := r.brought(ctx, rec)
		here := rec.State == model.ImportFileDone && sameImportSource(rec, o)
		switch {
		case here && err == nil && got.Kind == storage.KindFile:
			// Here, and unchanged there. Whatever the person did to it here
			// since is theirs.
			if rec.Run == r.job.Run {
				r.counts.Copied++ // by this run, before a restart
			} else {
				r.counts.Unchanged++
			}
			r.counts.HereBytes += got.Size
			r.save(ctx, rec)
			r.bytes(o)
			r.step(ctx)
			return "", false, nil
		case here && err != nil && !errors.Is(err, storage.ErrNotFound):
			return "", false, err
		}
	}
	c := &importCarry{rec: rec, was: *rec, o: o, at: time.Now()}
	if isImportPart(rec.DstPath) {
		// was goes on naming it: this attempt may come to nothing as well.
		c.aside, rec.DstPath = rec.DstPath, ""
	}
	to := dst
	if rec.DstPath != "" && path.Dir(rec.DstPath) == path.Dir(dst) {
		to = rec.DstPath // where this import put it before, `name (2)` included
	}
	var settled bool
	var err error
	if c.to, c.there, settled, err = r.target(ctx, &c.was, to, o); err != nil {
		return "", false, err
	}
	if settled {
		r.bytes(o)
		return "", false, nil
	}
	if err := r.mayWrite(ctx, c.to, o.Size, c.there); err != nil {
		return "", false, err
	}
	rec.SrcEtag, rec.SrcSize, rec.SrcMtime = o.Etag, o.Size, unixOf(o.Mtime)
	rec.DstPath, rec.State, rec.Reason = c.to, model.ImportFileCopying, ""
	// Written before the first byte: a run that stops here is found again.
	rec.Run = r.job.Run
	if err := r.h.ops.store.SaveImportFile(ctx, rec); err != nil {
		return "", false, err
	}
	c.was.ID = rec.ID
	switch _, moves := r.dst.(storage.Mover); {
	case storage.ObjectByObject(r.dst):
		c.land = c.to
	case moves:
		c.land, c.ours = importPartName(rec), true
		if c.land == c.aside {
			c.land = strings.TrimSuffix(c.land, ".part") + "-2.part"
		}
	default:
		// It writes over the file from the first byte on.
		// The file's turn is the import's until its row is written: another
		// write in between would be in no version.
		c.land = c.to
		written, err := r.turns(ctx, c.to)
		if err != nil {
			return "", false, r.putBack(ctx, c, err)
		}
		c.held.put(written)
		switch _, err := r.dst.Stat(ctx, c.to); {
		case storage.Absent(err):
			c.ours = true
		case err != nil:
			return "", false, r.putBack(ctx, c, err)
		case c.there == nil:
			// Somebody's, since target looked. The next run asks the rule.
			return "", false, r.putBack(ctx, c, refuseImport(importReasonTaken, nil))
		default:
			if err := writehook.BeforeOverwrite(ctx, r.st.ID, c.to); err != nil {
				return "", false, r.putBack(ctx, c, refuseImport(importReasonSnapshot, err))
			}
		}
	}
	r.cur = c
	return c.land, true, nil
}

// asHeld is p as the storage spells it, and what is there: somebody may have
// changed the case of its name, or of a folder above it, on a storage that finds
// it either way. The error is ErrHeldOtherwise when the storage does not say how.
func (r *importRun) asHeld(ctx context.Context, p string) (at string, got storage.Object, err error) {
	at = p
	// One part of the path at a time (storage.AsHeld).
	for range strings.Count(p, "/") + 2 {
		got, err = r.dst.Stat(ctx, at)
		as, _ := storage.HeldAs(err)
		if as = strings.Trim(as, "/"); as == "" {
			break
		}
		at = as
	}
	return at, got, err
}

// brought is what is where rec's file was brought, and has rec follow it to its
// present spelling. Not to a file another record of this import names: that is
// another file, whose name is the same one here.
func (r *importRun) brought(ctx context.Context, rec *model.ImportFile) (storage.Object, error) {
	at, got, err := r.asHeld(ctx, rec.DstPath)
	if at == rec.DstPath {
		return got, err
	}
	if other, oerr := r.h.ops.store.GetImportFileAt(ctx, r.job.ID, at, rec.SrcPath); oerr == nil && other != nil {
		return storage.Object{}, storage.ErrHeldOtherwise
	}
	if err == nil && got.Kind == storage.KindFile || storage.Absent(err) {
		rec.DstPath = at
	}
	return got, err
}

// putBack ends a file whose copy has not begun, and answers why.
func (r *importRun) putBack(ctx context.Context, c *importCarry, why error) error {
	c.ours = false
	r.undo(ctx, c)
	return why
}

// bytes counts a file that is not read towards the progress.
func (r *importRun) bytes(o storage.Object) { r.run.Bytes(max(o.Size, 0)) }

// importPartName is the name rec's file is written under in its run, beside
// its own.
func importPartName(rec *model.ImportFile) string {
	return path.Join(path.Dir(rec.DstPath), syspath.ImportPart(rec.ID, rec.Run))
}

func isImportPart(p string) bool { return syspath.IsImportPart(path.Base(p)) }

// resume clears up after a run that ended while it carried rec's file: what it
// had written goes, and the record is as if it had not begun. done means that
// the file had taken its place, and only the word of it was missing.
//
// ⚠ What is at the destination is this import's only when it is the source's
// file to the byte count and the second. Anything else is somebody's, and the
// person's rule decides about it: half a file never has the file's own name.
// What is there under another spelling is not looked into: the rule decides.
func (r *importRun) resume(ctx context.Context, rec *model.ImportFile, o storage.Object) (done bool, err error) {
	part, _, _ := r.asHeld(ctx, importPartName(rec))
	r.remove(ctx, part)
	release, err := r.hold(ctx, rec.DstPath)
	if err != nil {
		return false, err
	}
	defer release()
	got, err := r.dst.Stat(ctx, rec.DstPath)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return false, err
	}
	if err == nil && got.Kind == storage.KindFile && sameImportSource(rec, o) &&
		o.Size >= 0 && got.Size == o.Size && !o.Mtime.IsZero() && unixOf(got.Mtime) == unixOf(o.Mtime) {
		r.bytes(o)
		r.arrived(ctx, rec, got.Size)
		return true, nil
	}
	rec.State, rec.Reason = "", ""
	return false, nil
}

// target settles a taken name. It answers the path to write and what is there
// now (nil for nothing), or settled when the person's rule leaves the file.
func (r *importRun) target(ctx context.Context, rec *model.ImportFile, to string, o storage.Object) (string, *storage.Object, bool, error) {
	got, err := r.dst.Stat(ctx, to)
	if as, otherwise := storage.HeldAs(err); otherwise {
		return r.besideAnother(ctx, rec, to, as)
	}
	if errors.Is(err, storage.ErrNotFound) {
		return to, nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	rule := r.job.Conflict
	if got.Kind == storage.KindFile && rec.DstPath == to {
		if (rec.DstMtime != 0 || rec.DstEtag != "") &&
			rec.DstSize == got.Size && rec.DstMtime == unixOf(got.Mtime) && rec.DstEtag == got.Etag {
			// This import's own copy, as it left it: the source is newer.
			return to, &got, false, nil
		}
	} else if other, err := r.h.ops.store.GetImportFileAt(ctx, r.job.ID, to, rec.SrcPath); err == nil && other != nil {
		// ⚠ Another file of this same import holds the name: two names that
		// are one here (`Notes.txt` and `notes.txt` on a storage that does
		// not tell them apart). Neither rule may lose one of them.
		rule = model.ImportConflictKeepBoth
	}
	switch {
	case rule == model.ImportConflictKeepBoth:
		free, err := ops.UniqueDestNumbered(ctx, r.dst, to)
		return free, nil, false, err
	case rule == model.ImportConflictSkip:
		r.settle(ctx, rec, model.ImportFileSkipped, importReasonTaken)
		return "", nil, true, nil
	case got.Kind != storage.KindFile:
		return "", nil, false, refuseImport(importReasonTaken, nil)
	}
	return to, &got, false, nil
}

// besideAnother is target for a name the storage has under another spelling, as
// ("" when it does not say): `Notes.txt` where `notes.txt` is to go, on a
// storage that does not tell them apart. That file is another one, and is not
// replaced whatever the rule.
func (r *importRun) besideAnother(ctx context.Context, rec *model.ImportFile, to, as string) (string, *storage.Object, bool, error) {
	if r.job.Conflict == model.ImportConflictSkip && as != "" {
		other, err := r.h.ops.store.GetImportFileAt(ctx, r.job.ID, strings.Trim(as, "/"), rec.SrcPath)
		if err != nil || other == nil {
			r.settle(ctx, rec, model.ImportFileSkipped, importReasonTaken)
			return "", nil, true, nil
		}
	}
	free, err := ops.UniqueDestNumbered(ctx, r.dst, to)
	return free, nil, false, err
}

// claim is take with the name held (hold) by the time it answers: what take
// saw is what the file is then moved onto. release is never nil.
func (r *importRun) claim(ctx context.Context, c *importCarry) (to string, there *storage.Object, settled bool, release func(), err error) {
	names := []string{c.to, c.aside}
	for range 8 {
		if release, err = r.hold(ctx, names...); err != nil {
			return "", nil, false, func() {}, err
		}
		to, there, settled, err = r.take(ctx, c)
		if err != nil || settled || slices.Contains(names, to) {
			return to, there, settled, release, err
		}
		// "Keep both" found another name: that one is held as well, and
		// looked at again.
		release()
		names = append(names, to)
	}
	return "", nil, false, func() {}, refuseImport(importReasonTaken, nil)
}

// take is asked when a file's bytes are all here and only its place is left:
// the destination may have changed since place looked at it, hours ago for a
// large file. What was put or edited there meanwhile is held to the person's
// rule like anything else, and what is about to be replaced is kept as a
// version now, not then: an edit in between would be in neither.
func (r *importRun) take(ctx context.Context, c *importCarry) (to string, there *storage.Object, settled bool, err error) {
	for range 4 {
		if to, there, settled, err = r.target(ctx, &c.was, c.to, c.o); err != nil {
			return "", nil, false, err
		}
		if settled {
			c.settled = true
			return "", nil, true, nil
		}
		if to != c.to || (there == nil) != (c.there == nil) || time.Since(c.at) > importAskEvery {
			if err := r.mayWrite(ctx, to, max(c.seen, c.o.Size), there); err != nil {
				return "", nil, false, err
			}
		}
		if there == nil {
			return to, nil, false, nil
		}
		if err := writehook.BeforeOverwrite(ctx, r.st.ID, to); err != nil {
			return "", nil, false, refuseImport(importReasonSnapshot, err)
		}
		now, err := r.dst.Stat(ctx, to)
		if err == nil && now.Size == there.Size && now.Mtime.Equal(there.Mtime) && now.Etag == there.Etag {
			return to, there, false, nil
		}
		if err != nil && !storage.Absent(err) {
			return "", nil, false, err
		}
	}
	return "", nil, false, refuseImport(importReasonSnapshot, errors.New("it is being written to"))
}

// placeDir is place for a folder: into the one that is there, or a new one.
func (r *importRun) placeDir(ctx context.Context, src, dst string, o storage.Object) (string, error) {
	rec := r.lookup(ctx, r.rel(src))
	to := dst
	if rec != nil && rec.IsDir && rec.DstPath != "" && path.Dir(rec.DstPath) == path.Dir(dst) {
		to = rec.DstPath
	}
	got, err := r.dst.Stat(ctx, to)
	as, otherwise := storage.HeldAs(err)
	if otherwise && as != "" {
		// Into the folder that is there, whatever the case of its name.
		if held, herr := r.dst.Stat(ctx, as); herr == nil && held.Kind == storage.KindDirectory {
			to, got, err = strings.Trim(as, "/"), held, nil
		}
	}
	switch {
	case err == nil && got.Kind == storage.KindDirectory:
		return to, r.encrypted(ctx, to)
	case err == nil, otherwise:
		// A file has the folder's name. Everything in the folder hangs on
		// it, so only "keep both" has an answer.
		if r.job.Conflict != model.ImportConflictKeepBoth {
			return "", refuseImport(importReasonTaken, nil)
		}
		if to, err = ops.UniqueDestNumbered(ctx, r.dst, to); err != nil {
			return "", err
		}
	case !errors.Is(err, storage.ErrNotFound):
		return "", err
	}
	if err := r.mayCreate(ctx, to); err != nil {
		return "", err
	}
	if err := r.encrypted(ctx, to); err != nil {
		return "", err
	}
	if to != dst {
		rec = r.record(ctx, src, o)
		rec.DstPath, rec.State, rec.Reason = to, model.ImportFileDone, ""
		r.save(ctx, rec)
	}
	return to, nil
}

// caller is the person's rights and the storage's app locks, read again every
// few seconds: a run lasts hours and thousands of files, and a right taken
// away meanwhile holds from then on. An account that is gone ends the run.
func (r *importRun) caller(ctx context.Context) (*acl.Set, error) {
	if !r.setAt.IsZero() && time.Since(r.setAt) < importAskEvery {
		return r.set, nil
	}
	u, err := r.h.ops.store.GetUser(ctx, r.job.UserID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (u == nil || !u.Enabled)) {
		return nil, &importer.Refusal{Code: "import_destination_gone"}
	}
	if err != nil {
		return nil, err
	}
	var set *acl.Set
	if r.h.ops.acl != nil {
		if set, err = r.h.ops.acl.LoadSet(ctx, u, r.st); err != nil || set == nil {
			return nil, refuseImport(importReasonForbidden, err)
		}
	}
	r.set, r.setAt = set, time.Now()
	return set, nil
}

// may asks the names, the locks and the person's right for a write at to.
func (r *importRun) may(ctx context.Context, to string, need perm.Perm) error {
	if need == perm.FilesCreate {
		if err := leafname.Check(path.Base(to)); err != nil {
			return err
		}
	}
	set, err := r.caller(ctx)
	if err != nil {
		return err
	}
	var locks writegate.Locks
	if set != nil {
		locks = set
	}
	if err := writegate.Check(locks, 0, keyless(writegate.Writes(to))); err != nil {
		return err
	}
	if set != nil && !set.Can(to, need) {
		return refuseImport(importReasonForbidden, nil)
	}
	return nil
}

func (r *importRun) mayCreate(ctx context.Context, to string) error {
	return r.may(ctx, to, perm.FilesCreate)
}

// mayWrite asks everything an upload to `to` is asked, before a byte is read.
func (r *importRun) mayWrite(ctx context.Context, to string, size int64, there *storage.Object) error {
	need, replacing := perm.FilesCreate, int64(0)
	if there != nil {
		need, replacing = perm.FilesModify, there.Size
	}
	if err := r.may(ctx, to, need); err != nil {
		return err
	}
	if err := r.h.ops.checkE2E(ctx, r.st, to); err != nil {
		var no *e2epolicy.RefusedError
		if errors.As(err, &no) {
			return refuseImport(importReasonEncrypted, err)
		}
		return refuseImport(importReasonUnknown, err)
	}
	if err := r.encrypted(ctx, path.Dir(to)); err != nil {
		return err
	}
	if size < 0 {
		return nil // asked as the bytes come (importBody.room)
	}
	return checkWriteQuota(ctx, r.h.ops.store, r.st.ID, size, replacing)
}

// encrypted refuses a folder inside an end-to-end encrypted one: what filex
// writes there it writes unencrypted. The answer is kept for a few seconds: a
// folder may be encrypted while an import is writing into it.
func (r *importRun) encrypted(ctx context.Context, dir string) error {
	if dir == "." || dir == "/" {
		dir = ""
	}
	if dir == r.encDir && !r.encAt.IsZero() && time.Since(r.encAt) < importAskEvery {
		return r.encErr
	}
	r.encDir, r.encAt, r.encErr = dir, time.Now(), nil
	err := r.h.ops.plaintextRefusal(ctx, r.st, dir)
	switch {
	case errors.Is(err, errE2EPlaintext):
		r.encErr = refuseImport(importReasonEncrypted, err)
	case err != nil:
		// Not known: nothing is written, and the next file asks again.
		r.encAt = time.Time{}
		return refuseImport(importReasonUnknown, err)
	}
	return r.encErr
}

func (r *importRun) landedDir(ctx context.Context, dst string) {
	r.counts.Folders++
	if strings.Trim(dst, "/") != "" {
		r.sy.Mkdir(ctx, r.st, dst)
	}
}

// landedFile is OnFile: the bytes are at the destination and verified.
// sum is their SHA-256.
func (r *importRun) landedFile(ctx context.Context, size int64, sum string) {
	c := r.retire()
	if c == nil {
		return
	}
	// From here on it finishes, whoever cancels: a file that is there has its
	// row and its record.
	ctx = context.WithoutCancel(ctx)
	defer c.held.end()
	fail := func(err error) {
		reason := r.reasonOf(err)
		slog.Info("import: a file that arrived did not take its place", slog.Int64("import", r.job.ID),
			slog.String("reason", reason), slog.String("why", errKind(err)))
		if reason != importReasonAside {
			r.undo(ctx, c)
		}
		r.settle(ctx, &c.was, model.ImportFileFailed, reason)
	}
	if size != c.seen {
		// ops checks it only against a size the source gave.
		fail(fmt.Errorf("%d bytes arrived of %d read", size, c.seen))
		return
	}
	if !c.direct() {
		to, there, settled, release, err := r.claim(ctx, c)
		defer release()
		if settled {
			r.remove(ctx, c.land)
			return
		}
		if err == nil {
			err = r.replace(ctx, c.land, to, there != nil, size)
		}
		if err != nil {
			if r.reasonOf(err) == importReasonAside {
				// It is the only copy here now: catalogued, and named to the person.
				at, etag, mtime := storage.Landed(ctx, r.dst, c.land, size)
				r.sy.WriteWithoutNotification(db.WithWrittenDigest(ctx, c.land, size, sum), r.st, c.land, at, mimeByExt(to))
				c.was.DstPath, c.was.DstSize, c.was.DstEtag, c.was.DstMtime = c.land, at, etag, unixOf(mtime)
			}
			fail(err)
			return
		}
		c.rec.DstPath = to
	} else if !storage.ObjectByObject(r.dst) {
		// Written over the file itself, in its turn; its row follows undisturbed.
		release, err := r.enter(ctx, c.to, c.aside)
		if err != nil {
			fail(err)
			return
		}
		defer release()
	}
	r.arrived(db.WithWrittenDigest(ctx, c.rec.DstPath, size, sum), c.rec, size)
	if c.aside != "" {
		// The one an earlier run could not name, unless somebody changed it.
		if got, err := r.dst.Stat(ctx, c.aside); err == nil && got.Size == c.was.DstSize && unixOf(got.Mtime) == c.was.DstMtime {
			r.remove(ctx, c.aside)
			r.sy.Delete(ctx, r.st, c.aside)
		}
	}
}

// arrived records rec's file as brought to its place.
func (r *importRun) arrived(ctx context.Context, rec *model.ImportFile, size int64) {
	to := rec.DstPath
	gotSize, etag, mtime := storage.Landed(ctx, r.dst, to, size)
	r.sy.WriteWithoutNotification(ctx, r.st, to, gotSize, mimeByExt(to))
	rec.State, rec.Reason = model.ImportFileDone, ""
	rec.DstSize, rec.DstEtag, rec.DstMtime = gotSize, etag, unixOf(mtime)
	r.save(ctx, rec)
	r.counts.Copied++
	r.counts.HereBytes += gotSize
	r.step(ctx)
}

// replace moves the arrived file, size bytes, to its place, onto the file that
// is there (taken) or not.
//
// ⚠ A move that answers an error may have been made: the answer is what got
// lost. Nothing is deleted before the arrived file is seen where it was.
func (r *importRun) replace(ctx context.Context, from, to string, taken bool, size int64) error {
	mv := r.dst.(storage.Mover) // place asked
	err := mv.Move(ctx, from, to)
	if err == nil {
		return nil
	}
	if moved, still, serr := r.moved(ctx, from, to, size); moved {
		return nil
	} else if !still || !taken {
		return errors.Join(err, serr)
	}
	// Some servers do not rename onto a name that is taken. What is there
	// has been kept as a version.
	del, ok := r.dst.(storage.Deleter)
	if !ok {
		return err
	}
	if derr := del.Delete(ctx, to); derr != nil {
		return errors.Join(err, derr)
	}
	if err := mv.Move(ctx, from, to); err != nil {
		if moved, _, _ := r.moved(ctx, from, to, size); moved {
			return nil
		}
		// ⚠ Nothing has the name now, and what arrived is all there is: it
		// stays where it is.
		return refuseImport(importReasonAside, err)
	}
	return nil
}

// moved looks at both ends of a move that answered an error: it was made after
// all, or what was to be moved is still there. Neither: err says what the
// storage answered, if it was that.
func (r *importRun) moved(ctx context.Context, from, to string, size int64) (moved, still bool, err error) {
	if _, err = r.dst.Stat(ctx, from); err == nil {
		return false, true, nil
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return false, false, err
	}
	got, err := r.dst.Stat(ctx, to)
	return err == nil && got.Kind == storage.KindFile && got.Size == size, false, err
}

// remove deletes something this import wrote itself.
func (r *importRun) remove(ctx context.Context, p string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if _, err := r.dst.Stat(ctx, p); err != nil {
		return
	}
	if del, ok := r.dst.(storage.Deleter); ok {
		_ = del.Delete(ctx, p)
	}
}

// undo removes what an unfinished file left at the destination, and puts its
// record back: a record that went on saying "being copied" would have the next
// run take whatever is at the name by then for its own.
func (r *importRun) undo(ctx context.Context, c *importCarry) {
	defer c.held.end()
	if c.ours {
		r.remove(ctx, c.land)
	}
	if c.settled {
		return
	}
	if err := r.h.ops.store.SaveImportFile(context.WithoutCancel(ctx), &c.was); err != nil {
		slog.Warn("import: write a record back", slog.Int64("import", r.job.ID), slog.String("err", err.Error()))
	}
}

// retire ends the file under way, if there is one, and answers it: the driver
// has answered, and whatever still reads the file's bytes for it is told that
// they are over.
func (r *importRun) retire() *importCarry {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.cur
	r.cur = nil
	if c != nil {
		c.over = true
	}
	return c
}

// dropHalf is undo for the file under way, if there is one.
func (r *importRun) dropHalf(ctx context.Context) {
	if c := r.retire(); c != nil {
		r.undo(ctx, c)
	}
}

// failed is ops.TransferHooks.Failed: the entry is recorded and the walk goes
// on, unless one of the two ends is gone.
func (r *importRun) failed(ctx context.Context, src, dst string, o storage.Object, err error) error {
	var rec *model.ImportFile
	if c := r.retire(); c != nil {
		rec = &c.was
		if c.refused != nil {
			err = c.refused
		}
		if c.settled {
			err = errImportSettled
		}
		r.undo(ctx, c)
	}
	defer func() { r.src.readErr = nil }()
	if errors.Is(err, errImportSettled) {
		return nil
	}
	if r.stop != nil {
		return r.stop
	}
	var end *importer.Refusal
	if errors.As(err, &end) && (end.Code == importer.CodeTooMany || end.Code == "import_destination_gone") {
		return end
	}
	if stop := r.sourceDown(ctx); stop != nil {
		return stop
	}
	if stop := r.destinationDown(ctx, err); stop != nil {
		return stop
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if rec == nil {
		rec = r.record(ctx, src, o)
	}
	reason := r.reasonOf(err)
	// The cause is the operator's to read, and the path is the person's: the
	// line names the import, whose list has the path.
	slog.Info("import: an entry was not brought", slog.Int64("import", r.job.ID),
		slog.String("reason", reason), slog.String("why", errKind(err)))
	if o.Kind != storage.KindDirectory {
		r.bytes(o)
	}
	r.settle(ctx, rec, model.ImportFileFailed, reason)
	return nil
}

// errKind is err's innermost text: the wrapping names paths.
func errKind(err error) string {
	for {
		in := errors.Unwrap(err)
		if in == nil {
			break
		}
		err = in
	}
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return msg
}

// sourceDown answers why the run ends when the source's last failure means
// that it is gone itself, nil when it is about one entry (or there was none). ⚠ A server answers 503 for one file
// too (it is locked, or on an external storage that is not mounted), so an
// unavailable entry ends the run only when the import's folder does not
// answer either.
func (r *importRun) sourceDown(ctx context.Context) error {
	ref := importer.Classify(r.src.readErr)
	if ref == nil || ctx.Err() != nil {
		return nil
	}
	if ref.Code == importer.CodeUnreachable || ref.Code == importer.CodeRedirected {
		if _, serr := r.src.Driver.Stat(ctx, r.job.SourcePath); serr == nil || ctx.Err() != nil {
			return nil
		} else if again := importer.Classify(serr); again != nil {
			ref = again
		}
	}
	return ref
}

// destinationDown is sourceDown for the storage the files go to.
func (r *importRun) destinationDown(ctx context.Context, err error) error {
	if !errors.Is(err, storage.ErrUnavailable) || r.src.readErr != nil || ctx.Err() != nil {
		return nil
	}
	if _, serr := r.dst.Stat(ctx, r.job.DestPath); errors.Is(serr, storage.ErrUnavailable) {
		return &importer.Refusal{Code: "import_destination_unreachable", Err: serr}
	}
	return nil
}

// reasonOf is the code a failed entry's record keeps.
func (r *importRun) reasonOf(err error) string {
	var ref *importRefusal
	switch {
	case errors.As(err, &ref):
		return ref.reason
	case errors.Is(err, writehook.ErrBusy):
		return importReasonSnapshot
	case r.src.readErr != nil && errors.Is(r.src.readErr, storage.ErrNotFound):
		return importReasonGone
	case errors.Is(r.src.readErr, errImportLonger):
		return importReasonSize
	case errors.Is(r.src.readErr, webdav.ErrAnswerTooLarge):
		return importReasonMany
	case r.src.readErr != nil:
		return importReasonRead
	case errors.Is(err, ops.ErrReservedName), errors.Is(err, syspath.ErrReserved):
		return importReasonReserved
	case errors.Is(err, leafname.ErrRefused), storage.IsNameTooLong(err):
		return importReasonName
	case errors.Is(err, writegate.ErrLocked):
		return importReasonLocked
	case errors.Is(err, writegate.ErrVaultPath), errors.Is(err, writegate.ErrVaultKeyFile):
		return importReasonEncrypted
	case errors.Is(err, quota.ErrFileTooLarge), storage.IsTooLarge(err):
		return importReasonTooLarge
	case errors.Is(err, quota.ErrQuotaExceeded):
		return importReasonQuota
	}
	return importReasonWrite
}

// Lane implements ops.Importer: the tenant of the person who asked. Without
// tenants everybody is one, and there is nobody to keep a place for.
func (h *Imports) Lane(ctx context.Context, op *ops.Op) string {
	if !h.MultiTenant || op.ActorID == nil {
		return ""
	}
	u, err := h.ops.store.GetUser(ctx, *op.ActorID)
	if err != nil || u == nil || u.ProviderID == nil {
		return ""
	}
	return strconv.FormatInt(*u.ProviderID, 10)
}

// ImportEnded implements ops.Importer: the import's own row keeps how it
// ended, and a credential with nothing left to do is let go.
func (h *Imports) ImportEnded(ctx context.Context, opID int64, status string, _ ops.ImportCounts, err error) {
	store := h.ops.store
	code, _ := apierr.CodeOf(err)
	if e := store.EndImportRun(ctx, opID, status, code); e != nil {
		slog.Warn("import: write how it ended", slog.Int64("op", opID), slog.String("err", e.Error()))
	}
	job, e := store.GetImportJobByOp(ctx, opID)
	if e != nil {
		return
	}
	h.used(ctx, job.SourceID)
	h.revokeSpent(ctx, job.SourceID)
	if status != ops.StatusOK {
		return
	}
	src, e := store.GetImportSource(ctx, job.SourceID)
	if e != nil || src.Keep || src.Secret == "" {
		return
	}
	h.forget(ctx, src)
}
