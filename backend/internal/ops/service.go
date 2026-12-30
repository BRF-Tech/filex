// Package ops manages the async queue of long-running file operations
// (copy/move/delete) so the HTTP request can return promptly while the
// actual byte movement happens in a worker goroutine.
//
// Persistence is in the pending_ops table — restart-safe so a server crash
// doesn't lose in-flight work. The single goroutine in Run() polls every
// few seconds, picks the oldest queued row, and executes it via the
// configured storage driver.
package ops

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Op kinds.
const (
	OpCopy   = "copy"
	OpMove   = "move"
	OpDelete = "delete"
	// OpArchiveCreate materializes and compresses an archive through a handler-
	// supplied in-memory job. The persisted row intentionally contains only
	// safe metadata; archive passwords must never be written to pending_ops.
	OpArchiveCreate = "archive-create"
	// OpArchiveExtract expands an archive through a handler-supplied in-memory
	// job. As with creation, credentials stay in the closure and are never
	// persisted in pending_ops.
	OpArchiveExtract = "archive-extract"
	// OpUploadCommit streams a staged upload from filex's staging area into the
	// storage driver. Its single "source" is the staged upload id, not a path —
	// the work is done by the injected UploadCommitter, because the DB mirror,
	// the search index, thumbnails and the writehook all live in the handler
	// layer (same reason DBSync is injected rather than reimplemented here).
	OpUploadCommit = "upload-commit"
	// OpPluginAction runs one app-plugin action (internal/wasmplugin). The
	// row's Dest carries the job id (app_plugin_jobs) and Sources the input
	// paths; the work is done by the injected PluginRunner, which owns the
	// sandbox, the output commit and the job row. One op = one job, so
	// Done/Failed move as a unit rather than per source.
	OpPluginAction = "plugin-action"
)

// Status values.
const (
	StatusPaused     = "paused"
	StatusPausing    = "pausing"
	StatusPending    = "pending"
	StatusRunning    = "running"
	StatusOK         = "ok"
	StatusFailed     = "failed"
	StatusPartial    = "partial"
	StatusCancelling = "cancelling"
	// StatusCancelled is a row Cancel ended: a pending row that never ran,
	// or a running one whose context was cancelled.
	StatusCancelled = "cancelled"
)

// Op is a queued file operation row.
type Op struct {
	transfer *transferRun
	// mayTransfer is the encryption boundary for this run (guardTransfers).
	mayTransfer func(src string) error
	// mayChange is the account's permissions for this run (guardPermissions).
	mayChange func(src, dst string) error

	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	StorageID int64  `json:"storage_id"`
	// DestStorageID is the storage the destination lives in. It equals
	// StorageID for the ordinary same-storage copy/move; a different value is
	// what makes an op CROSS-STORAGE (paste from one depo into another),
	// which the worker serves by streaming bytes between the two drivers.
	// Zero means "same as StorageID" — the shape every row written before
	// this column existed has.
	DestStorageID int64    `json:"dest_storage_id,omitempty"`
	Sources       []string `json:"sources"`
	Dest          string   `json:"dest,omitempty"`
	Total         int      `json:"total"`
	Done          int      `json:"done"`
	// BytesTotal / BytesDone are a running cross-storage transfer's byte
	// counters (issue #27), and a running upload commit's (the staged file
	// copied into its storage, issue #144), merged in from memory by Get/List,
	// never stored. BytesTotal 0 with BytesDone > 0 means the total is not
	// known (yet).
	BytesTotal int64 `json:"bytes_total,omitempty"`
	BytesDone  int64 `json:"bytes_done,omitempty"`
	// ObjectsTotal / ObjectsDone count the objects a running same-storage
	// copy, move or delete has found and finished inside its sources: one
	// folder on an object store is one source and minutes of objects, which
	// the source counts above cannot show. From the storage driver's tally
	// (storage.Tally); live counters like the bytes, never stored.
	ObjectsTotal int64 `json:"objects_total,omitempty"`
	ObjectsDone  int64 `json:"objects_done,omitempty"`
	Failed       int   `json:"failed"`
	// Skipped counts items the op deliberately left alone (migration 00075):
	// a thumbnail repair's files no engine draws, or end-to-end encrypted.
	Skipped int    `json:"skipped,omitempty"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
	// ErrorCode / ErrorEngine classify a failed APP job for the client, which
	// says it in the person's language (lib/errorWords `jobFailure`) and keeps
	// `Error` — English, sometimes plumbing — for an administrator's second
	// line. Filled by the plugin Decorator, never stored.
	ErrorCode   string `json:"error_code,omitempty"`
	ErrorEngine string `json:"error_engine,omitempty"`
	// ErrorParams are the values ErrorCode's sentence takes, kept on the row
	// with the code (errcode.go); ErrorText is that sentence in the reader's
	// language, made when the row is read (sayErrors) - what every client
	// prints. Error stays the English detail.
	ErrorParams map[string]string `json:"error_params,omitempty"`
	ErrorText   string            `json:"error_text,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	StartedAt   *time.Time        `json:"started_at,omitempty"`
	FinishedAt  *time.Time        `json:"finished_at,omitempty"`
	// Plugin fields are filled by the Decorator for OpPluginAction rows and
	// never stored here: which plugin/action ran, the action's label in the
	// caller's locale, the last progress message, and the committed outputs.
	Plugin  string     `json:"plugin,omitempty"`
	Action  string     `json:"action,omitempty"`
	Label   string     `json:"label,omitempty"`
	Message string     `json:"message,omitempty"`
	Outputs []OpOutput `json:"outputs,omitempty"`
	// Open is where a FINISHED plugin job sends the person who queued it: one
	// of its outputs (adapter-qualified) and the app's own screen to start
	// there - the job result's `surface.open` (wasmplugin openAfter). The
	// client that queued the job follows it; nobody else's does. Filled by the
	// Decorator, never stored here.
	Open *OpOpen `json:"open,omitempty"`
	// ActorID is who asked for this op. The worker runs on a server-lifetime
	// context long after the request that queued the work is gone, so the only
	// way a pasted file can be attributed to the person who pasted it is for
	// the queue row to carry them (migration 00038). nil is SYSTEM — a row
	// queued before the column existed, or by something that is not a person.
	ActorID *int64 `json:"actor_id,omitempty"`
	// Cancellable is advertised rather than inferred from the operation kind.
	Cancellable bool `json:"cancellable"`
	// Summary is where a trash job stands, said in the reader's language
	// (say.go): a restore, a permanent delete or "empty the trash". Filled by
	// Get/List for those kinds, never stored.
	Summary string `json:"summary,omitempty"`
	// WaitReason says why a queued row has not started yet: WaitStorageScan
	// while its job waits for its turn at its storage's row gate, which a
	// scan holds (gate_lane.go). WaitText is that in the reader's language
	// (say.go) - what the tray shows instead of a bare "Queued" - and
	// WaitingSince when the job was first put back for it. Live, from the
	// worker's memory, never stored; only on a pending row.
	WaitReason   string     `json:"wait_reason,omitempty"`
	WaitText     string     `json:"wait_text,omitempty"`
	WaitingSince *time.Time `json:"waiting_since,omitempty"`

	// An OpTrashEmpty row's request (trash_empty.go): kept out of the
	// answers, which carry its counts only.
	trash  trashParams
	tenant string
	// An OpThumbRepair row's request and outcome (thumb_repair.go).
	thumb thumbParams
	// An OpRenameBatch row's pairs, and the items it has parked so far
	// (rename_batch.go).
	renames []RenamePair
	parked  int
	// resumed is a row claimed once before, by a process that stopped before
	// it ended (claimWhere): a rename carries on what it had started
	// (runRename).
	resumed bool
	// hold is the claim this run has on the row (lease.go).
	hold *hold
	// putBack: execute returned the row to the queue with the items it had
	// not reached (putBackFrom), so its lane leaves the storage for the round.
	putBack bool
	// item is the place in Sources of the item being run (itemKey).
	item int
}

// shape finishes a scanned row. An OpTrashEmpty row stores its request where
// the other kinds store paths; that is read into the private fields and
// taken out of the public ones.
func shape(op *Op) {
	decodeFailure(op)
	if op.DestStorageID == 0 {
		op.DestStorageID = op.StorageID
	}
	if op.Kind == OpThumbRepair {
		p, err := decodeThumbParams(op.Sources)
		if err != nil {
			slog.Warn("ops: thumb-repair row unreadable; it reaches nothing", slog.Int64("op", op.ID), slog.String("err", err.Error()))
		}
		op.thumb, op.tenant = p, op.Dest
		op.Sources, op.Dest = nil, ""
		return
	}
	if op.Kind == OpRenameBatch {
		shapeRenameBatch(op)
		return
	}
	if op.Kind != OpTrashEmpty {
		return
	}
	p, err := decodeTrashParams(op.Sources)
	if err != nil {
		slog.Warn("ops: trash-empty row unreadable; it reaches nothing", slog.Int64("op", op.ID), slog.String("err", err.Error()))
	}
	op.trash, op.tenant = p, op.Dest
	op.Sources, op.Dest = nil, ""
}

// Service is the queue + worker bundle.
type Service struct {
	transferWake    chan struct{}
	transferWorkers int
	transferQuota   func(context.Context, int64, int64, int64) error

	db *sql.DB
	// dialect is the engine `db` speaks. Every statement in this file is
	// written in the SQLite/MySQL `?` form and passed through q(), which is
	// the only thing that makes them legal on PostgreSQL. Empty means sqlite.
	dialect         string
	storageResolver func(int64) (storage.Driver, error)
	dbsync          DBSync
	// locks is the live app-lock table of a storage (acl.Resolver.Locks),
	// wired by the router; nil judges names only (writegate.Check).
	locks func(ctx context.Context, storageID int64) writegate.Locks
	// transferGuard is the encryption boundary (SetTransferGuard).
	transferGuard func(ctx context.Context, srcStorageID, dstStorageID int64) func(src, dstDir string) error
	// permissionGuard is the account's permissions (SetPermissionGuard).
	permissionGuard func(ctx context.Context, op *Op) func(src, dst string) error
	uploadCommitter UploadCommitter
	pluginRunner    PluginRunner
	decorator       func(ctx context.Context, rows []*Op)
	// reaches answers whether the account an op runs for still reaches a
	// storage (SetTenantGuard); nil asks nothing.
	reaches func(ctx context.Context, actorID, storageID int64) bool

	// cancels holds the cancel handle of every running op (Cancel).
	cancels sync.Map
	// claimed holds every row a lane has claimed and not yet started or put
	// back, and whether a Cancel came for it meanwhile (Cancel, begin,
	// putBack). Under claimMu, which Cancel holds while it looks at both
	// this and cancels.
	claimMu sync.Mutex
	claimed map[int64]bool
	// owed holds, by op id, a write to a row that failed and is tried again
	// at every claim until it lands (owe), and unread the rows a lane claimed
	// and could not read back (unreadable). Under claimMu.
	owed map[int64]func(context.Context) error
	// proc names this Service in the tokens of its claims (newToken, claims
	// counts them); holds is the claims it has, by op id; lease is how long
	// one lasts unheard of, 0: defaultLease (lease.go).
	proc   string
	claims atomic.Int64
	holds  sync.Map
	lease  time.Duration
	// untold holds the jobs that ended without the upload committer or the
	// app runner knowing (tellEnded). Under claimMu.
	untold []int64
	unread map[int64]unreadRow
	// readPatience is how long a row that cannot be read is tried before the
	// job is failed (0: defaultReadPatience).
	readPatience time.Duration
	jobsMu       sync.Mutex
	jobs         map[int64]queuedJob

	// settled is, per queued rename, move or copy, the sources its handler
	// settled with the encryption rule (encryption.go), by op id.
	settledMu sync.Mutex
	settled   map[int64]map[string]bool

	// live holds the byte counters of running cross-storage ops (progress.go).
	live sync.Map

	// turns holds, by op id, the turn of each job put back for a judgement
	// holding its storage's row gate (gate_lane.go announce), and heldSince
	// when each such job was first put back (WaitingSince).
	turns     sync.Map
	heldSince sync.Map

	// deleteWorkers bounds how many items of ONE delete job are trashed at
	// the same time (SetDeleteWorkers; delete_pool.go).
	deleteWorkers int

	// "Empty the trash now" (trash_empty.go): the purge, the lock that makes
	// a tenant's second press see its first, and the runs in flight.
	trashEmptier TrashEmptier
	trashMu      sync.Mutex
	trashDone    sync.Map // op id -> chan struct{}, closed when the run ends

	// "Repair thumbnails" (thumb_repair.go): the same three, for its runs.
	thumbRepairer ThumbRepairer
	thumbMu       sync.Mutex
	thumbDone     sync.Map

	// Imports from another cloud (import_run.go).
	imports importLane
	// rewinds go back to an earlier moment (rewind_run.go).
	rewinds rewindLane

	// restorer brings a trash entry back for an OpRestore (rename_restore.go).
	restorer Restorer
	// purger takes a trash entry out for good for an OpPurge (rename_restore.go).
	purger Purger

	// life is what background runs live in; Stop ends it and waits (bg).
	lifeMu     sync.Mutex
	life       context.Context
	lifeCancel context.CancelFunc
	bg         sync.WaitGroup

	wakeup chan struct{}
	// archiveWake pokes the archive lane (runArchiveLane): archive jobs are
	// claimed there, never by the queue's single worker.
	archiveWake chan struct{}
	// finishWake pokes the finishing lane (runFinishingLane): renames,
	// restores and purges are claimed there, never by the single worker.
	finishWake chan struct{}
	// finishMu admits one finishing job at a time, across a Stop and a Run
	// too: a lane started by the next Run waits for the job the previous one
	// is still finishing.
	finishMu sync.Mutex
	// finishWg is the finishing lane, which Stop waits for at most
	// finishGrace (0: defaultFinishGrace) — see Stop, SetFinishGrace.
	finishWg    sync.WaitGroup
	finishGrace time.Duration

	stopMu sync.Mutex
	// begun: Run was entered, so stopWg has something to wait for (stopMu).
	begun  bool
	stop   chan struct{}
	stopWg sync.WaitGroup
}

// Job is handler-owned background work. progress reports completed units;
// callers choose the units when submitting (archive creation uses one per
// staged member plus one for compression and the destination write).
type Job func(ctx context.Context, progress func(done int)) error

type queuedJob struct {
	run     Job
	cleanup func()
	// hold keeps the waiting row this server's (archiveLaneCond).
	hold *hold
}

// DBSync mirrors a completed filesystem operation into the DB node index.
// Implemented by the manager HTTP handler and injected via SetSync once both
// are constructed.
//
// Without it the worker moves/deletes bytes on disk but leaves the DB cache
// stale. Directory listings read the DB (Store.ListNodesByParent), so a move
// would keep showing the file in its old folder and a delete would keep
// showing the file at all — the exact "move/delete doesn't work" bug. It also
// lets delete go through the trash (soft-delete) instead of hard-deleting.
type DBSync interface {
	// SyncMove updates the moved node's path/parent in the DB.
	SyncMove(ctx context.Context, storageID int64, src, dst string)
	// SyncSoftDelete flags the node deleted and retags it to the trash path
	// (storage_key keeps the original path so Restore works).
	SyncSoftDelete(ctx context.Context, storageID int64, src, trashRel string)
	// SyncLeft lists in the trash what a failed delete left there
	// (trash.Undo).
	SyncLeft(ctx context.Context, storageID int64, left []trash.Stray)
	// SyncHardDelete drops the node's rows (and everything below a folder)
	// when its bytes are gone for good: the driver could not move it to the
	// trash and deleted it outright, it was already missing, or a move across
	// storages took it away. Nothing of it is listed in the trash.
	SyncHardDelete(ctx context.Context, storageID int64, src string)
	// SyncCopy inserts a DB node for the freshly written copy.
	SyncCopy(ctx context.Context, storageID int64, src, dst string)
	// SyncCopyAcross inserts a DB node for a copy whose two ends live in
	// DIFFERENT storages. SyncCopy cannot serve this: it reads the source
	// node and writes the new one under ONE storage id, so a cross-storage
	// paste mirrored through it would either find no source node or attach
	// the copy to the wrong depo — the listing would then show the file
	// where it is not.
	SyncCopyAcross(ctx context.Context, srcStorageID int64, src string, dstStorageID int64, dst string)
}

// SecondRowSync is a DBSync that knows an item catalogued twice: a delete of
// the row the storage does not take the name of, which failed with cause, drops
// that row and touches nothing else (protocolsync.SecondRow).
type SecondRowSync interface {
	SecondRow(ctx context.Context, storageID int64, drv storage.Driver, src string, cause error) bool
}

// SetSync wires the DB-sync hook. Call once at boot, before Run.
func (s *Service) SetSync(d DBSync) { s.dbsync = d }

// SetLocks wires the app-lock lookup SubmitTo judges every operation
// against (see Targets).
func (s *Service) SetLocks(fn func(ctx context.Context, storageID int64) writegate.Locks) {
	s.locks = fn
}

// SetTenantGuard wires the question every op with an account behind it is
// asked when it STARTS (tenantRefusal): does that account still reach the
// op's storages? The router wires db.AccountReaches.
//
// ⚠⚠ An op is judged at the submit and run later - a queued copy waits behind
// a scan, a row put back waits for its turn, a plugin action for a worker -
// with no request and no tenant scope behind it. Before 0.59 nothing asked
// again, so an op queued by a member of one tenant ran, and wrote, after the
// platform operator had moved the storage to another tenant.
func (s *Service) SetTenantGuard(fn func(ctx context.Context, actorID, storageID int64) bool) {
	s.reaches = fn
}

// tenantRefusal is the op's refusal when the account it runs for no longer
// reaches its storage or its destination storage, "" when it does (or when
// nobody is asked: no guard wired, no account behind the op).
func (s *Service) tenantRefusal(ctx context.Context, op *Op) string {
	if s.reaches == nil || op == nil || op.ActorID == nil || *op.ActorID <= 0 {
		return ""
	}
	for _, id := range []int64{op.StorageID, op.DestStorageID} {
		if id != 0 && !s.reaches(ctx, *op.ActorID, id) {
			return "the storage is no longer in the tenant of the account this operation runs for"
		}
	}
	return ""
}

// SetTransferGuard wires the encryption boundary (e2e.GuardTransfer): fn is
// called once for every run of a copy or a move, and what it returns answers
// whether src may go into dstDir.
//
// ⚠ The handler asks it before it queues the work; it is asked again for every
// source as its turn comes. Meanwhile, behind other work or across a restart,
// the folder may have been encrypted, and the server has no key to encrypt
// what it carries there.
func (s *Service) SetTransferGuard(fn func(ctx context.Context, srcStorageID, dstStorageID int64) func(src, dstDir string) error) {
	s.transferGuard = fn
}

// guardTransfers sets op.mayTransfer for this run of op.
func (s *Service) guardTransfers(ctx context.Context, op *Op) {
	op.mayTransfer = nil
	if s.transferGuard == nil || (op.Kind != OpCopy && op.Kind != OpMove) {
		return
	}
	dst := op.StorageID
	if op.DestStorageID != 0 {
		dst = op.DestStorageID
	}
	ask := s.transferGuard(ctx, op.StorageID, dst)
	op.mayTransfer = func(src string) error {
		return ask(opRel(src), path.Dir("/"+opRel(joinIntoDir(op.Dest, src))))
	}
}

// refuseTransfer is SetTransferGuard's answer for one source of op.
func refuseTransfer(op *Op, src string) error {
	if op.mayTransfer == nil {
		return nil
	}
	return op.mayTransfer(src)
}

// SetPermissionGuard wires what the account a job runs for may do (its role,
// the parts of it for some folders or names): fn is called once for every run
// of a copy, a move, a delete, a rename or a restore, and what it returns
// answers whether src may be changed that way; dst is where it lands ("" for a
// delete or a restore, whose src is the entry's id). It may be asked from
// several goroutines at once.
//
// ⚠ The door asks it before it queues the work; it is asked again for every
// item as its turn comes. Meanwhile a file may have been put into the folder
// where the account may not take it from, or into a place it may not write.
func (s *Service) SetPermissionGuard(fn func(ctx context.Context, op *Op) func(src, dst string) error) {
	s.permissionGuard = fn
}

// guardPermissions sets op.mayChange for this run of op. A job without an
// account behind it (a schedule's, a boot's) is asked nothing.
func (s *Service) guardPermissions(ctx context.Context, op *Op) {
	op.mayChange = nil
	if s.permissionGuard == nil || op.ActorID == nil || *op.ActorID <= 0 {
		return
	}
	switch op.Kind {
	case OpCopy, OpMove, OpDelete, OpRename, OpRenameBatch, OpRestore:
		op.mayChange = s.permissionGuard(ctx, op)
	}
}

// refuseChange is SetPermissionGuard's answer for one item of op.
//
// ⚠ Not for an item an earlier run had begun: an object store changes a folder
// one object at a time, and refusing the rest would leave it in two places.
func (s *Service) refuseChange(ctx context.Context, drv storage.Driver, op *Op, src string) error {
	if op.mayChange == nil {
		return nil
	}
	dst, begun := "", false
	switch op.Kind {
	case OpRename:
		dst = normOpPath(op.Dest)
		begun = op.resumed && storage.Exists(ctx, drv, dst)
	case OpRestore:
		if p, ok := s.restorer.(RestorePlacer); ok && op.resumed {
			if ids, err := trashIDs([]string{src}); err == nil {
				place := p.RestorePlace(ctx, op.StorageID, ids[0])
				begun = place != "" && storage.Exists(ctx, drv, place)
			}
		}
	default:
		key := trashKey(src)
		if op.Kind != OpDelete {
			dst, key = joinIntoDir(op.Dest, src), itemKey(op.item)
		}
		var step string
		var err error
		if s.isCross(op) && op.Kind != OpDelete {
			step, err = (&journal{s: s, op: op}).get(ctx, "root:"+src)
		} else {
			step, err = s.itemStep(ctx, op, key)
		}
		if err != nil {
			return err
		}
		begun = step != ""
	}
	if begun {
		return nil
	}
	return op.mayChange(src, dst)
}

func (s *Service) lockView(ctx context.Context, storageID int64) writegate.Locks {
	if s.locks == nil {
		return nil
	}
	return s.locks(ctx, storageID)
}

// UploadCommitter transfers one staged upload's bytes to the storage driver
// and runs the post-write side effects (node update, search index, thumbnail,
// writehook). Implemented by the staged-upload HTTP handler and injected via
// SetUploadCommitter once both are constructed.
//
// Without it an OpUploadCommit op fails loudly rather than silently doing
// nothing: a staged upload whose bytes never move is data the user believes
// is saved.
//
// progress receives the bytes copied so far and the file's size, as often as
// the committer likes (issue #144). The worker keeps them as the op's live
// byte counters (progress.go): Get and List answer them while the commit
// runs, which is what the client's "Saving" phase draws. It may be nil.
type UploadCommitter interface {
	CommitUpload(ctx context.Context, uploadID string, progress func(done, total int64)) error
}

// SetUploadCommitter wires the staged-upload transfer hook. Call once at boot,
// before Run.
func (s *Service) SetUploadCommitter(c UploadCommitter) { s.uploadCommitter = c }

// OpOutput is one file a plugin job produced.
type OpOutput struct {
	Path string `json:"path"`
}

// OpOpen is "go to this file, and start that screen on it", for the person
// whose job produced the file - the same request a screen's `open` makes
// (wire.OpenRequest). Action and View are the app's own; naming neither just
// opens the file.
type OpOpen struct {
	Path   string `json:"path"`
	Action string `json:"action,omitempty"`
	View   string `json:"view,omitempty"`
}

// PluginRunner executes an OpPluginAction row: reads the job behind op.Dest,
// runs the plugin in its sandbox, commits the outputs and records the job's
// outcome. live receives progress the plugin reports (done/total), which the
// tray draws through the same byte counters a cross-storage copy uses.
// Implemented by wasmplugin.Registry, injected via SetPluginRunner.
type PluginRunner interface {
	RunPluginAction(ctx context.Context, op *Op, live func(done, total int64)) error
}

// SetPluginRunner wires the app-plugin executor. Without it an
// OpPluginAction row fails loudly.
func (s *Service) SetPluginRunner(r PluginRunner) { s.pluginRunner = r }

// SetDecorator installs the hook Get/List call to fill the plugin fields of
// rows (Op.Plugin, Label, Outputs, …) from the job table.
func (s *Service) SetDecorator(fn func(ctx context.Context, rows []*Op)) { s.decorator = fn }

// Cancel ends an op. A pending row is marked cancelled without running; a
// running row has its context cancelled, which tears down the plugin
// instance (or stops the transfer loop), and is marked cancelled when the
// worker returns. Unknown or finished rows are a no-op with ok=false.
//
// ⚠ A row a lane has just claimed is `running` with no cancel handle yet,
// until the lane starts it or puts it back for its storage's gate. Up to
// 0.57.5 Cancel answered false for that instant, and the tray's cancel button
// said "could not be cancelled" (#282). Now the cancel is noted (claimed), and
// the lane ends the row instead of starting it (begin) or putting it back
// (putBack). claimMu keeps the lane from slipping between the looks below.
//
// A job another server is working on ends there within seconds
// (cancelElsewhere).
func (s *Service) Cancel(ctx context.Context, id int64) (bool, error) {
	defer s.tellEnded(ctx)
	if on, err := s.puttingBack(ctx, id); on || err != nil {
		return on, err
	}
	if ok, err := s.cancelQueued(ctx, id); ok || err != nil {
		if ok {
			s.tell(ctx, id)
		}
		return ok, err
	}
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	if v, ok := s.cancels.Load(id); ok {
		v.(*cancelHandle).cancel()
		return true, nil
	}
	if _, ok := s.claimed[id]; ok {
		s.claimed[id] = true
		return true, nil
	}
	// The lane may have put the row back since the first look.
	ok, err := s.cancelQueued(ctx, id)
	if ok {
		s.untold = append(s.untold, id)
	}
	if ok || err != nil {
		return ok, err
	}
	return s.cancelElsewhere(ctx, id)
}

// puttingBack reports whether job id is a cancelled delete that is putting its
// items back (cancelKey). It is being cancelled already and ends as soon as they
// are back: ended here, while it waits for its next try (errPutBackLater), it
// left the rest in the trash with no row to restore it by. One that was put on
// hold goes on with it.
func (s *Service) puttingBack(ctx context.Context, id int64) (bool, error) {
	var status string
	err := s.db.QueryRowContext(ctx, s.q(
		`SELECT status FROM pending_ops WHERE id=? AND status IN (?,?,?) AND EXISTS (`+stepOf+`)`),
		id, StatusPending, StatusRunning, StatusPaused, stepKey(cancelKey)).Scan(&status)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	}
	if status == StatusPaused {
		_, err = s.ResumeHeld(ctx, id)
	}
	return true, err
}

// putBackFirst is for a Cancel that would end job id's row, which held (SQL)
// describes, without a run of it: a delete an earlier run was cut off in has
// items partly in the trash, with no row to restore them by. It is noted as
// cancelled (cancelKey) and waits for a run, which puts them back and ends it.
// set and args are more to write on the row then. False: the row is not such a
// one, and nothing was written. ⚠ Only once a Cancel has come: a delete that
// waits already is noted too, whatever held says.
//
// ⚠ One transaction, the row first: a lane that claims the row, in this server
// or another, has done so before the note, and then this finds nothing, or
// reads the note when it runs.
func (s *Service) putBackFirst(ctx context.Context, id int64, set string, args []any, held string, by ...any) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, s.q(`UPDATE pending_ops SET status='pending', error='', started_at=NULL`+progressed+released+set+` WHERE id=? AND kind='`+OpDelete+`' AND `+held),
		slices.Concat(args, []any{id}, by)...); err != nil {
		return false, err
	}
	// Asked, not counted (renew). An item's step holds its key in the trash until
	// the item is there whole (trashItem, noteTrashed); the other steps of a
	// delete are named here.
	var half int
	if err := tx.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM op_transfer_steps WHERE op_id=? AND payload<>? AND step_key NOT IN (?,?,?) AND EXISTS (SELECT 1 FROM pending_ops WHERE id=? AND kind='`+OpDelete+`' AND status='pending')`),
		id, trashedMark, stepKey(cancelKey), stepKey(baseKey), stepKey(failureKey), id).Scan(&half); err != nil || half == 0 {
		return false, err
	}
	if err := (&journal{s: s, op: &Op{ID: id}}).putIn(ctx, tx, cancelKey, trashedMark); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	s.poke()
	return true, nil
}

// stepOf finds a step (stepKey) of a row of pending_ops.
const stepOf = `SELECT 1 FROM op_transfer_steps WHERE op_transfer_steps.op_id=pending_ops.id AND op_transfer_steps.step_key=?`

// cancelQueued marks a pending row cancelled, and reports whether it was
// pending. Never one that is putting its items back (puttingBack); a delete that
// has items to put back waits on for that (putBackFirst).
func (s *Service) cancelQueued(ctx context.Context, id int64) (bool, error) {
	if waits, err := s.putBackFirst(ctx, id, "", nil, `status IN ('pending','paused')`); waits || err != nil {
		return waits, err
	}
	res, err := s.db.ExecContext(ctx, s.q(
		`UPDATE pending_ops SET status=?, finished_at=CURRENT_TIMESTAMP WHERE id=? AND status IN (?,?) AND NOT EXISTS (`+stepOf+`)`),
		StatusCancelled, id, StatusPending, StatusPaused, stepKey(cancelKey))
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	// The jobs it held back on its paths look again (path_order.go).
	s.pokeOthers(true)
	s.pokeOthers(false)
	// A queued trash empty already has its goroutine, waiting for its
	// turn: tell it to stop waiting.
	if v, ok := s.cancels.Load(id); ok {
		v.(*cancelHandle).cancel()
	}
	s.dropCancelled(id)
	return true, nil
}

// endClaimed ends a row its lane claimed and a Cancel came for before it
// started (Cancel): cancelled, nothing of it run.
func (s *Service) endClaimed(ctx context.Context, op *Op) {
	defer s.tellEnded(ctx)
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	s.claimed[op.ID] = true
	s.putBackLocked(ctx, op)
}

// dropCancelled lets go of what a job cancelled before it started kept: its
// queued job (and what that holds), what its submission settled, and its turn
// at its storage's gate.
func (s *Service) dropCancelled(id int64) {
	s.jobsMu.Lock()
	queued := s.jobs[id]
	delete(s.jobs, id)
	s.jobsMu.Unlock()
	s.quit(queued.hold)
	if queued.cleanup != nil {
		queued.cleanup()
	}
	s.forgetSettled(id)
	// A job waiting for its turn at its storage's gate will not run: its
	// announcement goes now, not when it runs out (gate_lane.go).
	s.forgetHeld(id)
}

// begin starts a claimed row: it reports whether a Cancel came for the row
// while it was claimed (the caller ends it: endClaimed), and otherwise
// registers ch, so Cancel ends the job from here on - a rename, a restore
// and a purge excepted, which cannot be cancelled once running.
func (s *Service) begin(op *Op, ch *cancelHandle) (cancelled bool) {
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	cancelled = s.claimed[op.ID]
	delete(s.claimed, op.ID)
	if !cancelled {
		op.hold.steer(ch)
		if !finishesOnceStarted(op.Kind) {
			s.cancels.Store(op.ID, ch)
		}
	}
	return cancelled
}

type cancelHandle struct {
	cancel func()
	// cut ends the job's context without it being a Cancel: the job's row may
	// be another server's (lease.go).
	cut       func()
	cancelled atomic.Bool
	pausing   atomic.Bool
	// said is closed by the first Cancel. A job's context cannot say it once
	// the server's stop has ended it (Outlast). nil where nobody listens.
	said chan struct{}
	once sync.Once
}

// newCancelHandle is the handle of a job whose context end ends.
func newCancelHandle(end context.CancelCauseFunc) *cancelHandle {
	ch := &cancelHandle{said: make(chan struct{})}
	ch.cut = func() { end(errLeaseLost) }
	ch.cancel = func() {
		ch.cancelled.Store(true)
		ch.once.Do(func() { close(ch.said) })
		end(ErrCancelled)
	}
	return ch
}

// TrashPrefix is the in-storage dir soft-deleted files are moved into.
// Re-exported from the trash package so there is exactly one definition of
// where the trash lives — the key minting itself is trash.Put's job now.
const TrashPrefix = trash.Prefix

// New returns a Service that talks to the given *sql.DB, assuming SQLite.
//
// Callers must invoke Migrate before Submit/Status. Run starts the worker
// goroutine.
func New(database *sql.DB, resolver func(int64) (storage.Driver, error)) *Service {
	return NewForDialect(database, "sqlite", resolver)
}

// NewForDialect is New for a server whose database is not SQLite.
//
// ⚠ Pass the real driver name. This queue is raw SQL on the application's own
// connection, not a db.Store, so nothing else in the process knows which
// dialect it is talking to: on PostgreSQL a Service built with the wrong
// dialect accepts every copy, move and delete and then fails each one at the
// first placeholder — which is precisely how issue #19's install behaved.
func NewForDialect(database *sql.DB, dialect string, resolver func(int64) (storage.Driver, error)) *Service {
	if dialect == "" {
		dialect = "sqlite"
	}
	return &Service{
		proc:            newProc(),
		db:              database,
		dialect:         dialect,
		storageResolver: resolver,
		deleteWorkers:   DefaultDeleteWorkers,
		transferWake:    make(chan struct{}, 1),
		transferWorkers: DefaultTransferWorkers,
		wakeup:          make(chan struct{}, 1),
		archiveWake:     make(chan struct{}, 1),
		finishWake:      make(chan struct{}, 1),
		stop:            make(chan struct{}),
	}
}

// q rewrites the `?` placeholders these statements are written with into the
// `$1..$n` PostgreSQL insists on. A no-op on SQLite and MySQL.
//
// The statements here contain no string literal holding a `?`, which is what
// makes a plain scan safe; keep it that way.
func (s *Service) q(query string) string {
	if s.dialect != "postgres" {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteString("$")
			b.WriteString(strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Migrate checks that the queue's table is there as this version needs it.
//
// ⚠ It no longer creates pending_ops. The table is a goose migration like
// every other (db/migrations/*/00036_pending_ops.sql), because the hand-rolled
// CREATE TABLE that used to live here was SQLite DDL — INTEGER PRIMARY KEY
// AUTOINCREMENT — executed against whatever engine the operator had. On
// PostgreSQL it failed on every boot, the table never existed, and every
// copy, move and delete died on "relation pending_ops does not exist" while
// the server reported itself healthy (issue #19).
//
// It changes no row. Up to 0.74.1 it put every row left `running` back in the
// queue, and it is called by whatever opens the server's parts: another server
// started beside this one, or `filex thumb backfill`, took over the jobs this
// one was working on. A running queue takes up the jobs whose server is gone
// (reclaim).
func (s *Service) Migrate(ctx context.Context) error {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM pending_ops WHERE owner='' AND lease_until IS NULL AND crashes=0 AND furthest=0 LIMIT 1`).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("ops: read the queue: %w", err)
	}
	return nil
}

// Submit enqueues a same-storage op and pokes the worker.
//
// Kept as the narrow form because most callers (delete, upload-commit, and
// every copy/move that stays inside one storage) have nothing to say about a
// destination storage. It delegates to SubmitTo with dest == source.
func (s *Service) Submit(ctx context.Context, kind string, storageID int64, sources []string, dest string) (*Op, error) {
	return s.SubmitTo(ctx, kind, storageID, storageID, sources, dest)
}

// SubmitJob queues handler-owned work without persisting its executable
// payload. This is important for encrypted archives: sources and destination
// are useful durable operation metadata, but the password stays exclusively
// in the closure and therefore in process memory.
func (s *Service) SubmitJob(ctx context.Context, kind string, storageID int64, sources []string, dest string, total int, job Job) (*Op, error) {
	return s.SubmitJobWithCleanup(ctx, kind, storageID, sources, dest, total, job, nil)
}

// SubmitJobWithCleanup is SubmitJob with an idempotent cleanup callback. The
// callback is also invoked when a still-pending job is cancelled, which is
// essential for request-prepared temporary inputs that the job never gets a
// chance to defer-remove itself.
func (s *Service) SubmitJobWithCleanup(ctx context.Context, kind string, storageID int64, sources []string, dest string, total int, job Job, cleanup func()) (*Op, error) {
	if kind != OpArchiveCreate && kind != OpArchiveExtract {
		return nil, fmt.Errorf("ops: unsupported job kind %q", kind)
	}
	if storageID == 0 {
		return nil, errors.New("ops: missing storage_id")
	}
	if len(sources) == 0 {
		return nil, errors.New("ops: no sources")
	}
	if dest == "" {
		return nil, errors.New("ops: dest required")
	}
	if total <= 0 || job == nil {
		return nil, errors.New("ops: invalid job")
	}
	srcJSON, _ := json.Marshal(sources)

	// Hold the same lock the worker uses to take the closure. That closes the
	// small timer-driven race between INSERT and registering the in-memory job.
	token, asked := s.newToken(), time.Now()
	s.jobsMu.Lock()
	id, err := s.insertOp(ctx, token, kind, storageID, storageID, string(srcJSON), dest, total)
	if err == nil {
		if s.jobs == nil {
			s.jobs = make(map[int64]queuedJob)
		}
		s.jobs[id] = queuedJob{run: job, cleanup: cleanup, hold: s.take(id, kind, token, asked)}
	}
	s.jobsMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("ops: insert job: %w", err)
	}
	s.pokeArchive()
	return s.Get(ctx, id)
}

// SubmitTo enqueues an op whose destination may live in ANOTHER storage.
//
// destStorageID == storageID (or 0) is the ordinary same-storage op. A
// different id makes the worker stream the bytes from one driver to the other
// — the "copy from one depo, paste into the next" gesture, which used to be
// accepted and then silently written into the SOURCE storage because the
// queue had nowhere to put the target's storage.
func (s *Service) SubmitTo(ctx context.Context, kind string, storageID, destStorageID int64, sources []string, dest string) (*Op, error) {
	switch kind {
	case OpCopy, OpMove, OpDelete, OpUploadCommit, OpPluginAction, OpRename, OpRestore, OpPurge:
	default:
		return nil, fmt.Errorf("ops: unknown kind %q", kind)
	}
	if storageID == 0 {
		return nil, errors.New("ops: missing storage_id")
	}
	if len(sources) == 0 {
		return nil, errors.New("ops: no sources")
	}
	if (kind == OpCopy || kind == OpMove || kind == OpPluginAction) && dest == "" {
		return nil, errors.New("ops: dest required")
	}
	if kind == OpRename {
		if err := checkRename(sources, dest); err != nil {
			return nil, err
		}
	}
	if kind == OpRestore || kind == OpPurge {
		if _, err := trashIDs(sources); err != nil {
			return nil, err
		}
	}
	if destStorageID == 0 {
		destStorageID = storageID
	}
	srcT, dstT := Targets(kind, sources, dest)
	if err := writegate.Check(s.lockView(ctx, storageID), 0, srcT...); err != nil {
		return nil, err
	}
	if err := writegate.Check(s.lockView(ctx, destStorageID), 0, dstT...); err != nil {
		return nil, err
	}
	if kind == OpCopy || kind == OpMove {
		if err := refuseSelfDescendant(storageID, destStorageID, sources, dest); err != nil {
			return nil, err
		}
	}
	if kind == OpDelete || kind == OpUploadCommit || kind == OpPluginAction || kind == OpRename || kind == OpRestore || kind == OpPurge {
		// None of these has a destination storage; a stray id here would only
		// be able to lie.
		destStorageID = storageID
	}
	srcJSON, _ := json.Marshal(sources)
	settled, told := settledFrom(ctx)
	if told {
		// Held across the insert, as SubmitJob holds jobsMu: the worker reads
		// what it was told under this lock, so it cannot reach the row first.
		s.settledMu.Lock()
	}
	id, err := s.insertOp(ctx, "", kind, storageID, destStorageID, string(srcJSON), dest, len(sources))
	if told {
		if err == nil {
			if s.settled == nil {
				s.settled = make(map[int64]map[string]bool)
			}
			s.settled[id] = settled
		}
		s.settledMu.Unlock()
	}
	if err != nil {
		return nil, fmt.Errorf("ops: insert: %w", err)
	}
	if storageID != destStorageID {
		s.pokeTransfer()
	} else if finishesOnceStarted(kind) {
		s.pokeFinishing()
	} else {
		s.poke()
	}
	return s.Get(ctx, id)
}

// insertOp writes the row and returns its id. owner is the token of the claim
// the row is born with, "" for a row any server may take (lease.go).
//
// ⚠ Two spellings, because there is no portable one: pgx's Result has no
// LastInsertId at all (it returns an error), so PostgreSQL has to ask the
// INSERT itself for the id with RETURNING, which in turn is not valid on
// MySQL.
func (s *Service) insertOp(ctx context.Context, owner, kind string, storageID, destStorageID int64, srcJSON, dest string, total int) (int64, error) {
	// Read the acting identity HERE, where a request context still exists. By
	// the time the worker picks the row up there is nobody to ask.
	var actor *int64
	if u := auth.UserFrom(ctx); u != nil && u.ID > 0 {
		id := u.ID
		actor = &id
	}
	// And how they asked (the address, the protocol, the credential): the
	// file activity log's row is written by the worker, and the request's
	// context is gone by then (activity.Capture).
	var source any
	if src := activity.Capture(ctx); src != (activity.Source{}) {
		if b, err := json.Marshal(src); err == nil {
			source = string(b)
		}
	}
	until := `NULL`
	if owner != "" {
		until = s.ahead(s.leaseTime())
	}
	cols := `INSERT INTO pending_ops (kind, storage_id, dest_storage_id, sources_json, dest, total, status, actor_id, source_json, owner, lease_until) VALUES (?,?,?,?,?,?,?,?,?,?,` + until + `)`
	if s.dialect == "postgres" {
		var id int64
		err := s.db.QueryRowContext(ctx, s.q(cols+` RETURNING id`),
			kind, storageID, destStorageID, srcJSON, dest, total, StatusPending, actor, source, owner).Scan(&id)
		return id, err
	}
	res, err := s.db.ExecContext(ctx, cols,
		kind, storageID, destStorageID, srcJSON, dest, total, StatusPending, actor, source, owner)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// withSource puts back how the op was asked for (insertOp), for the file
// activity rows its work writes. A row queued before the column, or by
// nothing that asked, has none.
func (s *Service) withSource(ctx context.Context, id int64) context.Context {
	var raw sql.NullString
	if err := s.db.QueryRowContext(ctx, s.q(`SELECT source_json FROM pending_ops WHERE id = ?`), id).Scan(&raw); err != nil || !raw.Valid || raw.String == "" {
		return ctx
	}
	var src activity.Source
	if json.Unmarshal([]byte(raw.String), &src) != nil {
		return ctx
	}
	return activity.WithSource(ctx, src)
}

// Get returns the current state of an op.
func (s *Service) Get(ctx context.Context, id int64) (*Op, error) {
	row := s.db.QueryRowContext(ctx, s.q(
		`SELECT id, kind, storage_id, COALESCE(dest_storage_id,0), sources_json, COALESCE(dest,''), total, done, failed, COALESCE(skipped,0), status, COALESCE(error,''), created_at, started_at, finished_at, actor_id
		 FROM pending_ops WHERE id=?`), id)
	op, err := scanOp(row)
	if err == nil {
		s.attachLive(op)
		s.attachWait(op)
		if s.decorator != nil {
			s.decorator(ctx, []*Op{op})
		}
		sayErrors(ctx, []*Op{op})
		op.Cancellable = cancellable(op)
		sayRows(ctx, []*Op{op})
	}
	return op, err
}

// List returns ops, optionally filtered by status (e.g. "running").
// Empty status returns the most-recent rows across all statuses, capped
// at 200 to keep the polling payload small. Used by the SPA's
// PendingOpsTray which calls GET /api/files/ops?status=running every 2s.
func (s *Service) List(ctx context.Context, status string) ([]*Op, error) {
	return s.ListIn(ctx, status, nil)
}

// ListIn is List restricted to a set of storage ids — the multi-tenant form.
// A nil set means "no restriction" (single-tenant mode, the supertenant, and
// every background caller), which is why List delegates here rather than the
// other way round.
//
// ⚠ The predicate is in the SQL, not applied to List's result, and that is the
// whole point of the extra method: the 200-row cap is applied by the database.
// Filtering afterwards would hand a tenant an EMPTY queue tray whenever another
// tenant had 200 more recent ops — isolation that silently costs the neighbour
// their own feature. A row matches on either end, because a cross-storage copy
// belongs to the tenant on either side of it.
func (s *Service) ListIn(ctx context.Context, status string, storageIDs []int64) ([]*Op, error) {
	if storageIDs == nil {
		return s.ListFor(ctx, status, Viewer{All: true})
	}
	return s.ListFor(ctx, status, Viewer{StorageIDs: storageIDs})
}

// ListFor is List as v sees it (Viewer.Sees, in the SQL).
func (s *Service) ListFor(ctx context.Context, status string, v Viewer) ([]*Op, error) {
	const cols = `id, kind, storage_id, COALESCE(dest_storage_id,0), sources_json, COALESCE(dest,''), total, done, failed, COALESCE(skipped,0), status, COALESCE(error,''), created_at, started_at, finished_at, actor_id`
	q := `SELECT ` + cols + ` FROM pending_ops`
	var (
		where []string
		args  []any
	)
	if status != "" {
		where = append(where, `status=?`)
		args = append(args, status)
	}
	if v.Own {
		// Somebody's own rows only; a viewer who is nobody sees none (a row's
		// actor_id is a user id, never 0 or less).
		if v.Actor <= 0 {
			return []*Op{}, nil
		}
		where = append(where, `actor_id=?`)
		args = append(args, v.Actor)
	}
	if !v.All {
		var either []string
		if len(v.StorageIDs) > 0 {
			ph := make([]string, len(v.StorageIDs))
			for i, id := range v.StorageIDs {
				ph[i] = "?"
				args = append(args, id)
			}
			in := strings.Join(ph, ",")
			either = append(either, `storage_id IN (`+in+`)`, `COALESCE(dest_storage_id,0) IN (`+in+`)`)
			for _, id := range v.StorageIDs {
				args = append(args, id)
			}
		}
		if v.Tenant != "" {
			either = append(either, `(kind IN (?,?) AND COALESCE(dest,'')=?)`)
			args = append(args, OpTrashEmpty, OpThumbRepair, v.Tenant)
		}
		if len(either) == 0 {
			// A scope that reaches no storage sees no ops. An empty `IN ()` is
			// a syntax error on some drivers and, worse, an invitation to
			// "just skip the clause" — which is the unscoped query again.
			return []*Op{}, nil
		}
		where = append(where, `(`+strings.Join(either, ` OR `)+`)`)
	}
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	if status == "" {
		q += ` ORDER BY CASE WHEN status IN ('paused','pausing','running','pending','cancelling') THEN 0 ELSE 1 END, id DESC LIMIT 200`
	} else {
		q += ` ORDER BY id DESC LIMIT 200`
	}
	rows, err := s.db.QueryContext(ctx, s.q(q), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Op, 0, 16)
	for rows.Next() {
		op := &Op{}
		var srcJSON string
		if err := rows.Scan(&op.ID, &op.Kind, &op.StorageID, &op.DestStorageID, &srcJSON, &op.Dest, &op.Total, &op.Done, &op.Failed, &op.Skipped, &op.Status, &op.Error, &op.CreatedAt, &op.StartedAt, &op.FinishedAt, &op.ActorID); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(srcJSON), &op.Sources)
		shape(op)
		s.attachLive(op)
		s.attachWait(op)
		op.Cancellable = cancellable(op)
		out = append(out, op)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if s.decorator != nil && len(out) > 0 {
		s.decorator(ctx, out)
	}
	sayErrors(ctx, out)
	sayRows(ctx, out)
	return out, nil
}

// Run blocks until ctx is cancelled, draining the queue continuously.
//
// Spawn it in its own goroutine — typically once at server boot.
func (s *Service) Run(ctx context.Context) {
	s.stopMu.Lock()
	select {
	case <-s.stop:
		s.stop = make(chan struct{})
	default:
	}
	stop := s.stop
	s.begun = true
	s.stopWg.Add(1)
	s.stopMu.Unlock()
	defer s.stopWg.Done()

	// Streaming between storages must not monopolize the main queue.
	s.stopWg.Add(1)
	go func() { defer s.stopWg.Done(); s.runTransferLane(ctx, stop) }()
	// Finished rows older than FinishedRetention go, now and daily (prune.go).
	s.stopWg.Add(1)
	go func() { defer s.stopWg.Done(); s.runPruner(ctx, stop) }()

	// The jobs whose server is gone, now and every few seconds (lease.go).
	began := time.Now()
	_, err := s.reclaim(ctx, s.nobodys())
	if err != nil && ctx.Err() == nil {
		slog.Warn("ops: look for jobs whose server is gone; it is tried again", slog.String("err", err.Error()))
	}
	s.stopWg.Add(1)
	go func() { defer s.stopWg.Done(); s.runReclaimer(ctx, stop, began, err != nil) }()

	// A trash empty the previous process left behind carries on, and so
	// does a thumbnail repair.
	s.resumeTrashEmpties(ctx)
	s.resumeThumbRepairs(ctx)
	s.resumeRewinds(ctx)
	s.resumeImports(ctx)

	// Archive jobs have their own lane beside this one (runArchiveLane), and
	// so do renames, restores and purges (runFinishingLane) — which Stop does
	// not wait for without bound (finishWg).
	s.stopWg.Add(1)
	go func() {
		defer s.stopWg.Done()
		s.runArchiveLane(ctx, stop)
	}()
	s.finishWg.Add(1)
	go func() {
		defer s.finishWg.Done()
		s.runFinishingLane(ctx, stop)
	}()

	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		s.drain(ctx)
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-s.wakeup:
		case <-t.C:
		}
	}
}

// Stop signals the worker to exit and waits for it.
//
// ⚠ It waits at most finishGrace, for all lanes together. A rename, a restore
// or a purge runs its storage work to the end whatever happens around it
// (rename_restore.go), and a large folder on an object store is minutes of
// it; and a step on a network share that has stopped answering does not end
// with its context at all. Past the grace the job carries on in the background
// for as long as the process does; its row stays `running` until the job
// writes how it ended, and once the process has ended the next start, or
// another server, takes the row up and carries on (reclaim).
func (s *Service) Stop() {
	s.stopMu.Lock()
	stop := s.stop
	s.stopMu.Unlock()
	if stop == nil {
		return
	}
	select {
	case <-stop:
		// already stopped
	default:
		close(stop)
	}
	s.waitLanes()
	// The last chance of a write that has not landed: past it the next start
	// takes the row up (reclaim).
	s.retryOwed(context.Background())
	s.stopHolds()
}

// defaultFinishGrace is how long Stop waits for the jobs in hand (see Stop).
const defaultFinishGrace = 5 * time.Second

// SetFinishGrace sets how long Stop waits for the jobs in hand. Before Run.
func (s *Service) SetFinishGrace(d time.Duration) { s.finishGrace = d }

// waitLanes ends the background runs and waits for them and for every lane, at
// most finishGrace.
func (s *Service) waitLanes() {
	s.endLife()
	// Run may be a goroutine that was not scheduled yet. Its lanes are not
	// there to wait for then, and a Wait beside its first Add is a data race.
	s.stopMu.Lock()
	begun := s.begun
	s.stopMu.Unlock()
	done := make(chan struct{})
	go func() {
		if begun {
			s.stopWg.Wait()
			s.finishWg.Wait()
		}
		// Again: a lane may have asked for a life meanwhile (lifeCtx).
		s.endLife()
		s.bg.Wait()
		close(done)
	}()
	grace := s.finishGrace
	if grace <= 0 {
		grace = defaultFinishGrace
	}
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		slog.Warn("ops: stopping while a job is still running; its row stays running and the next start carries it on",
			slog.Duration("waited", grace))
	}
}

func (s *Service) poke() {
	select {
	case s.wakeup <- struct{}{}:
	default:
	}
}

func (s *Service) pokeArchive() {
	select {
	case s.archiveWake <- struct{}{}:
	default:
	}
}

func (s *Service) pokeFinishing() {
	select {
	case s.finishWake <- struct{}{}:
	default:
	}
}

// archiveKinds is the SQL list of the kinds the archive lane owns.
const archiveKinds = `'` + OpArchiveCreate + `', '` + OpArchiveExtract + `'`

// runArchiveLane runs archive jobs, one at a time, beside the main worker.
//
// ⚠⚠ Not in drain. An archive job lasts as long as 7-Zip does — minutes, up
// to the configured timeout (30 min by default) — and drain is the queue's
// ONLY worker: behind a big extraction every copy, move, delete and
// staged-upload commit on the instance would wait, uploads sitting in staging
// (the trap trash-empty fell into first; lesson #444). One at a time among
// themselves, because each one may fill the archive workspace up to the
// configured size limit.
func (s *Service) runArchiveLane(ctx context.Context, stop <-chan struct{}) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		for {
			op, ok, err := s.claimWhere(ctx, s.archiveLaneCond())
			if err != nil {
				slog.Warn("ops: claim next archive job", slog.String("err", err.Error()))
				break
			}
			if !ok {
				break
			}
			s.execute(ctx, op)
		}
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-s.archiveWake:
		case <-t.C:
		}
	}
}

// drain pops queued rows one at a time and executes them.
//
// A job whose storage a judgement holds the gate of right now goes back to
// the queue (gate_lane.go), and so does every later job of that storage this
// round, so one storage's jobs keep their order; the other storages' run on.
// The job put back is announced to the gate, and the worker is woken for it
// as soon as the judgement lets go (announce): not at its next tick. Until
// then its storage's jobs are left where they are (stillJudged).
func (s *Service) drain(ctx context.Context) {
	s.drainLane(ctx, mainLaneCond, s.poke)
}
func (s *Service) drainLane(ctx context.Context, condition string, wake func()) {
	held := s.stillJudged(false)
	for {
		op, ok, err := s.claimWhere(ctx, skipping(condition, held))
		if err != nil {
			slog.Warn("ops: claim next", slog.String("err", err.Error()))
			return
		}
		if !ok {
			return
		}
		if waitsForAJudgement(op) {
			s.holdBack(ctx, op, wake)
			held = append(held, op.StorageID)
			continue
		}
		s.execute(ctx, op)
		if op.putBack && ctx.Err() != nil {
			return // the server is stopping (returnStopped)
		}
		if op.hold.isLost() {
			continue // not for a judgement: the lease was lost (lease.go)
		}
		if op.putBack {
			s.announce(op, wake)
			held = append(held, op.StorageID)
		}
	}
}

// mainLaneCond selects the main worker's rows (claimNext says which).
const mainLaneCond = `NOT (` + transferCond + `) AND kind <> 'trash-empty' AND kind <> 'thumb-repair' AND kind <> 'import' AND kind <> 'rewind' AND kind <> 'rewind-preview' AND kind NOT IN (` + archiveKinds + `) AND kind NOT IN (` + finishingKinds + `)`

// claimNext atomically picks the oldest pending row and marks it running.
//
// SQLite has no row locks to take it with; the claim's own UPDATE decides
// which of two servers has the row (claimRow).
func (s *Service) claimNext(ctx context.Context) (*Op, bool, error) {
	// A trash empty is never the worker's: it runs in its own goroutine
	// (trash_empty.go) and would hold the whole queue for as long as it runs.
	// Nor is an archive job (runArchiveLane), nor a rename, a restore or a
	// purge (runFinishingLane): each lasts as long as its folder does.
	return s.claimWhere(ctx, mainLaneCond)
}

// claimWhere is claimNext restricted to the rows cond selects.
//
// A row that is claimed and cannot be read back is put back and left for the
// next round, and the lane goes on to the row behind it (unreadable).
func (s *Service) claimWhere(ctx context.Context, cond string) (*Op, bool, error) {
	s.retryOwed(ctx)
	for {
		id, h, begun, ok, err := s.claimRow(ctx, cond)
		if err != nil || !ok {
			return nil, false, err
		}
		op, err := s.Get(ctx, id)
		if err != nil {
			// ⚠ The row is `running` already and nobody will run it.
			if ctx.Err() != nil {
				s.putBack(ctx, &Op{ID: id, resumed: begun, hold: h})
				return nil, false, err
			}
			s.unreadable(ctx, &Op{ID: id, resumed: begun, hold: h}, err)
			cond += ` AND id <> ` + strconv.FormatInt(id, 10)
			continue
		}
		op.resumed, op.hold = begun, h
		s.claimMu.Lock()
		delete(s.unread, id)
		s.claimMu.Unlock()
		if h := claimHook.Load(); h != nil {
			(*h)(id)
		}
		return op, true, nil
	}
}

// claimRow marks the oldest pending row cond selects as running and as this
// queue's (claimed), and says whether it had begun before.
//
// ⚠ One claim is one job run once. The UPDATE names the status it expects, so
// of two workers that read the same row only one changes it, on every engine;
// and the row is taken under claimMu, together with what an earlier claim of
// it still owed: a put-back that had landed although the database said it had
// not must not be written again over the run that follows it.
func (s *Service) claimRow(ctx context.Context, cond string) (id int64, h *hold, begun, ok bool, err error) {
	// Never past an earlier job of another lane on the same paths
	// (path_order.go).
	cond, ok, err = s.inPathOrder(ctx, cond)
	if err != nil || !ok {
		return 0, nil, false, false, err
	}
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, false, false, err
	}
	defer tx.Rollback()
	var (
		started int64
		kind    string
	)
	row := tx.QueryRowContext(ctx, `SELECT id, kind, CASE WHEN started_at IS NULL THEN 0 ELSE 1 END FROM pending_ops WHERE status='pending' AND `+cond+` ORDER BY id ASC LIMIT 1`)
	if err := row.Scan(&id, &kind, &started); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil, false, false, nil
		}
		return 0, nil, false, false, err
	}
	token, asked := s.newToken(), time.Now()
	res, err := tx.ExecContext(ctx, s.q(`UPDATE pending_ops SET status=?, started_at=CURRENT_TIMESTAMP, owner=?, lease_until=`+s.ahead(s.leaseTime())+` WHERE id=? AND status='pending'`), StatusRunning, token, id)
	if err != nil {
		return 0, nil, false, false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0, nil, false, false, nil
	}
	err = tx.Commit()
	delete(s.owed, id)
	h = s.take(id, kind, token, asked)
	if s.claimed == nil {
		s.claimed = map[int64]bool{}
	}
	s.claimed[id] = false
	if err != nil {
		// A commit that failed may have landed all the same: the row goes
		// back if it did.
		s.putBackLocked(ctx, &Op{ID: id, resumed: started == 1, hold: h})
		return 0, nil, false, false, err
	}
	return id, h, started == 1, true, nil
}

// claimHook, when set (SetClaimHook, tests only), runs once a lane has
// claimed a row and before it does anything with it: the instant Cancel used
// to miss (#282).
var claimHook atomic.Pointer[func(id int64)]

// execute runs a single Op against the storage driver and persists progress.
//
// ⚠ The first thing it does is put the person who asked back on the context.
// Everything downstream — the DB mirror that creates the pasted row, the actor
// stamp on a moved one — resolves identity from the context, and this worker
// has none of its own. Both keys are set: WithOwner because a COPY is a new
// file and the copier owns it, WithActor because a MOVE is the same file being
// moved BY somebody without becoming theirs.
func (s *Service) execute(ctx context.Context, op *Op) {
	if op != nil && op.ActorID != nil && *op.ActorID > 0 {
		ctx = quotastore.WithOwner(ctx, *op.ActorID)
		ctx = quotastore.WithActor(ctx, *op.ActorID)
	}
	if op != nil {
		ctx = s.withSource(ctx, op.ID)
		defer s.letGo(op.hold)
	}
	if op.Kind == OpArchiveCreate || op.Kind == OpArchiveExtract {
		ctx, cancelOp := context.WithCancelCause(ctx)
		defer cancelOp(nil)
		ch := newCancelHandle(cancelOp)
		if s.begin(op, ch) {
			s.endClaimed(ctx, op)
			return
		}
		defer s.cancels.Delete(op.ID)
		if why := s.tenantRefusal(ctx, op); why != "" {
			if stopping(ctx, ch) {
				// Not a refusal: the question had no answer.
				s.returnStopped(ctx, op, ch, nil)
				return
			}
			s.dropCancelled(op.ID)
			s.fail(ctx, op, why)
			return
		}
		s.executeJob(ctx, op, ch)
		return
	}
	// A row put back to the queue (putBackFrom) keeps what its submission
	// settled: it runs again. Its turn at the gate ends here whatever
	// happened (the lane announces a row put back again: drain), and once
	// the job is over, so does the record of its waits.
	defer func() {
		s.endTurn(op.ID)
		if !op.putBack {
			s.forgetSettled(op.ID)
			s.heldSince.Delete(op.ID)
		}
		// The jobs of the other lanes it held back look again (path_order.go).
		s.pokeOthers(s.isCross(op))
	}()
	// Every running op can be cancelled (Cancel): the handle ends this
	// context, and a plugin instance or a transfer loop stops with it. A
	// rename or a restore cannot, once running (rename_restore.go). One
	// cancelled while its lane held it claimed ends here, before it starts.
	parent := ctx
	ctx, cancelOp := context.WithCancelCause(ctx)
	defer cancelOp(nil)
	ch := newCancelHandle(cancelOp)
	ctx = context.WithValue(ctx, handleKey{}, ch)
	if s.begin(op, ch) {
		s.endClaimed(parent, op)
		return
	}
	defer s.cancels.Delete(op.ID)

	if why := s.tenantRefusal(parent, op); why != "" {
		if parent.Err() != nil && !ch.cancelled.Load() {
			// Not a refusal: the server is stopping and the question had no
			// answer. Nothing of this run has begun.
			switch {
			case finishesOnceStarted(op.Kind):
				op.putBack = s.putBack(parent, op)
			case s.isCross(op) && s.leave(op.ID, ch):
				// The next start has it, and a pause that came for it.
			default:
				s.returnStopped(parent, op, ch, nil)
			}
			return
		}
		s.fail(parent, op, why)
		return
	}
	if s.storageResolver == nil {
		s.fail(parent, op, "no storage resolver")
		return
	}
	drv, err := s.storageResolver(op.StorageID)
	if err != nil {
		s.fail(parent, op, "storage: "+err.Error())
		return
	}
	// Cross-storage ops need BOTH drivers up front: failing the whole op here
	// is the honest answer when the target depo is offline, rather than
	// discovering it per item after some bytes already moved.
	dstDrv := drv
	if op.DestStorageID != 0 && op.DestStorageID != op.StorageID {
		dstDrv, err = s.storageResolver(op.DestStorageID)
		if err != nil {
			s.fail(parent, op, "destination storage: "+err.Error())
			return
		}
	}

	if op.Kind == OpPluginAction {
		s.executePlugin(ctx, parent, op, ch)
		return
	}

	// A same-storage copy, move or delete counts its objects: the driver works
	// through a folder's objects inside ONE call, and says how far it has got
	// on the context's tally (storage.Tally; attachLive hands it out). So does
	// a rename, a restore and a purge — a folder each, and on an object store
	// just as many objects.
	if !s.isCross(op) && countsObjects(op.Kind) {
		lp := &liveProgress{}
		s.live.Store(op.ID, lp)
		defer s.live.Delete(op.ID)
		ctx = storage.WithTally(ctx, &lp.objects)
	}

	if finishesOnceStarted(op.Kind) {
		// Not stopped once started (rename_restore.go), its questions neither.
		s.guardPermissions(context.WithoutCancel(ctx), op)
	} else {
		s.guardPermissions(ctx, op)
	}

	if op.Kind == OpRenameBatch {
		// Its steps are its own, in an order of their own (rename_batch.go).
		s.runRenameBatch(ctx, drv, op)
		return
	}

	if s.isCross(op) {
		op.transfer = &transferRun{handle: ch, quota: s.quotaFor(op)}
		if s.finishPause(ctx, op) {
			return
		}
		op.Done, op.Failed = op.Total-len(op.Sources), 0
		lp := &liveProgress{}
		s.live.Store(op.ID, lp)
		defer s.live.Delete(op.ID)
		// Measured beside the transfer, not before it: the bytes start moving
		// at once, and the tray shows a spinner until the total is known.
		go func(srcs []string) {
			if total, ok := measureSources(ctx, drv, srcs); ok && total > 0 {
				lp.total.Store(total)
			}
		}(append([]string(nil), op.Sources...))
	}

	if len(op.Sources) == 0 {
		// A list that cannot be read, not a job that is done.
		s.fail(parent, op, "the job does not say which items it is for")
		return
	}

	if finishesOnceStarted(op.Kind) {
		// Its sources are walked from the first one on every run: a row
		// requeued after a restart counts again from nothing (an entry done
		// before is done again at once — already restored, already purged).
		op.Done, op.Failed = 0, 0
	}

	var lastErr error
	// kept is the sources a move between two storages left where they were
	// because carrying or removing them failed (the row's error names them).
	var kept []string
	// left gathers what the cross-storage transfers deliberately did not carry,
	// across every source of this op (cross.go, Skipped). A source that left
	// entries behind is DONE — everything it could carry arrived and was
	// verified — but the op must not read as a clean success, because the one
	// place the person learns what was left out is this row: the tray and the
	// toast draw a `partial` row's error text, and draw nothing for an `ok`.
	var left *SkipsError
	if op.Kind == OpDelete {
		// Several items at once, within this one job (delete_pool.go). The
		// job itself still runs in queue order, like every other.
		var rest []string
		rest, lastErr = s.runDeletes(ctx, drv, dstDrv, op, ch)
		if errors.Is(lastErr, errPutBackLater) {
			return // the row stays `running`
		}
		if len(rest) > 0 || (ch.cancelled.Load() && !errors.Is(context.Cause(ctx), ErrCancelled)) {
			// Also when a Cancel came after the stop had ended the context: an
			// item the stop cut off was not put back (putBackTrashed).
			s.returnStopped(ctx, op, ch, rest)
			return
		}
	} else {
		s.guardTransfers(ctx, op)
		first := 0
		if op.transfer == nil && !finishesOnceStarted(op.Kind) {
			// The items the runs before this one counted are not run again.
			first = firstItem(op)
		}
		for i, src := range op.Sources {
			if i < first {
				continue
			}
			if ctx.Err() != nil {
				break
			}
			op.item = i + op.Total - len(op.Sources)
			err := s.runOne(ctx, drv, dstDrv, op, src)
			// A cross-storage move found its source storage being judged
			// before a byte travelled (crossTransfer, gate_lane.go): the row
			// goes back to the queue from this item on, and the lane runs the
			// other storages' jobs. When this run has something to report
			// that a put-back would lose (an item failed or left entries
			// behind), it waits for the judgement instead - on the job's own
			// context, which Cancel ends - and starts the item again: nothing
			// of it had changed.
			for errors.Is(err, errSourceJudged) {
				if left == nil && lastErr == nil && (i == 0 || op.Kind != OpMove) && s.putBackFrom(ctx, op, i) {
					return
				}
				if werr := rowgate.Await(ctx, op.StorageID); werr != nil {
					err = werr
					break
				}
				err = s.runOne(ctx, drv, dstDrv, op, src)
			}
			if errors.Is(err, errPausing) {
				// Never turn an interrupted walk into success, even if a concurrent
				// control request changed the persisted state.
				lastErr = err
				break
			}
			if err != nil && op.transfer == nil && !finishesOnceStarted(op.Kind) && stopping(ctx, ch) {
				// Cut off, not failed: the next start carries it on.
				break
			}
			var skips *SkipsError
			switch {
			case err == nil:
				op.Done++
			case errors.As(err, &skips):
				op.Done++
				if left == nil {
					left = &SkipsError{}
				}
				left.Skipped = append(left.Skipped, skips.Skipped...)
				left.SourceKept = left.SourceKept || skips.SourceKept
			default:
				op.Failed++
				lastErr = err
				if op.transfer != nil && op.Kind == OpMove {
					kept = append(kept, src)
				}
				slog.Warn("ops: step failed",
					slog.Int64("op", op.ID),
					slog.String("kind", op.Kind),
					slog.String("src", src),
					slog.String("err", err.Error()))
				if op.transfer == nil && !finishesOnceStarted(op.Kind) && len(op.Sources) > 1 {
					s.noteFailure(ctx, op, err)
				}
			}
			// Off the job's context: an item that is done is counted even
			// when the server stops as it ends, or it would be run again.
			set := `done=?, failed=?`
			if op.transfer == nil && !finishesOnceStarted(op.Kind) {
				set += progressed // the others count again from the first
			}
			s.note(context.WithoutCancel(ctx), op, set, op.Done, op.Failed)
		}
	}

	if op.transfer != nil {
		// A shutdown leaves a running row for the next start; a pause drains in-flight writes.
		if ctx.Err() != nil && s.leave(op.ID, ch) {
			return
		}
		if !ch.cancelled.Load() && s.finishPause(ctx, op) {
			return
		}
		if errors.Is(lastErr, errPausing) {
			op.Failed++
		}
		// ⚠⚠ The sources go only now, once every source of the job was
		// carried - and each on its own. A source that failed to carry, or
		// left entries behind, stays where it is and so does nothing else:
		// up to the first 0.69 build one failure kept EVERY source of the
		// batch while the row counted them all done, and the first removal
		// that failed stopped the rest. A paused, cancelled or stopping job
		// removes nothing.
		if op.Kind == OpMove && !errors.Is(lastErr, errPausing) && ctx.Err() == nil {
			for _, rm := range op.transfer.removals {
				if err := s.removeTransferred(ctx, drv, op, rm.src, rm.dst, &rm.before); err != nil {
					if ctx.Err() != nil {
						break
					}
					op.Done--
					op.Failed++
					kept = append(kept, rm.src)
					if lastErr == nil {
						lastErr = err
					}
					slog.Warn("ops: move kept its source",
						slog.Int64("op", op.ID),
						slog.String("src", rm.src),
						slog.String("err", err.Error()))
				}
			}
		}
		if ctx.Err() != nil && s.leave(op.ID, ch) {
			return
		}
	}
	if finishesOnceStarted(op.Kind) && ctx.Err() != nil && op.Done+op.Failed == 0 && len(op.Sources) > 0 {
		// The server stopped between the claim and the first entry: nothing
		// began, so the row waits as it did before.
		op.putBack = s.putBack(ctx, op)
		return
	}
	if finishesOnceStarted(op.Kind) && ctx.Err() != nil && op.Done+op.Failed < len(op.Sources) {
		// ⚠ The server is stopping between two of its entries (nobody can
		// cancel one of these once it runs, so a dead context is the
		// shutdown). The entry in hand was finished; the rest were not
		// started. Not `cancelled`: that is terminal, and the entries not
		// reached would silently stay where they were (a restore's in the
		// trash). The row stays `running`, and the next start takes it up.
		s.note(context.WithoutCancel(ctx), op, `done=?, failed=?`, op.Done, op.Failed)
		return
	}

	if op.transfer == nil && !finishesOnceStarted(op.Kind) && stopping(ctx, ch) && op.Done+op.Failed < op.Total && op.Kind != OpDelete {
		s.returnStopped(ctx, op, ch, nil)
		return
	}

	status := StatusOK
	errMsg := ""
	switch {
	case ch.cancelled.Load():
		status = StatusCancelled
	case op.Failed == 0 && left != nil:
		status = StatusPartial
		errMsg = encodeFailure(left, "")
	// ⚠ A dead context is no `cancelled`: every job that got here did every
	// item, and says how that went. One the server's stop cut off left above
	// for the next start to carry on.
	case op.Failed == 0:
		status = StatusOK
	case op.Done == 0:
		status = StatusFailed
		errMsg = s.failureText(ctx, op, lastErr, "")
	default:
		status = StatusPartial
		tail := keptText(kept)
		if left != nil {
			if tail != "" {
				tail += "; "
			}
			tail += left.Error()
		}
		errMsg = s.failureText(ctx, op, lastErr, tail)
	}
	// The counters ride along: a delete job writes its progress at most once
	// a second, so the last item's count may not be on the row yet.
	var then func(context.Context)
	if (op.transfer != nil && status == StatusOK) || (op.transfer == nil && journaled(op.Kind)) {
		// The row never runs again, and its journal goes with it - once the
		// end is on the row: until then a restart runs the job again, and
		// without its steps it would do everything a second time. A transfer
		// that did not end ok keeps them: its Retry carries on from them.
		then = func(ctx context.Context) { s.dropJournal(ctx, op.ID) }
	}
	s.settleThen(op, then, `status=?, error=?, done=?, failed=?, finished_at=CURRENT_TIMESTAMP`, status, errMsg, op.Done, op.Failed)
	if status == StatusCancelled {
		s.tell(ctx, op.ID)
	}
}

// keptText names the sources a move between two storages kept where they
// were (execute): what the person has to look at.
func keptText(kept []string) string {
	if len(kept) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("kept at the source: ")
	for i, src := range kept {
		if i == skipsShown {
			fmt.Fprintf(&b, ", and %d more", len(kept)-skipsShown)
			break
		}
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q", src)
	}
	return b.String()
}

// journaled is a kind that writes down where its items go (resume.go).
func journaled(kind string) bool {
	return kind == OpCopy || kind == OpMove || kind == OpDelete
}

// countsObjects is a kind whose job works through a folder's objects on one
// storage and counts them (storage.Tally).
func countsObjects(kind string) bool {
	switch kind {
	case OpCopy, OpMove, OpDelete, OpRename, OpRenameBatch, OpRestore, OpPurge:
		return true
	}
	return false
}

// executePlugin runs an OpPluginAction row as one unit through the injected
// PluginRunner. Progress arrives through the live counters; the outcome is
// the row's status, with cancelled kept apart from failed so the tray can say
// which it was.
func (s *Service) executePlugin(ctx, parent context.Context, op *Op, ch *cancelHandle) {
	if s.pluginRunner == nil {
		s.fail(ctx, op, "ops: no plugin runner wired")
		return
	}
	lp := &liveProgress{}
	s.live.Store(op.ID, lp)
	defer s.live.Delete(op.ID)
	err := s.pluginRunner.RunPluginAction(ctx, op, func(done, total int64) {
		lp.done.Store(done)
		if total > 0 {
			lp.total.Store(total)
		}
	})
	over := errors.As(err, new(errEnded))
	if over {
		// In one step with Cancel's look at the handle: from here on a Cancel
		// is answered "it is over", and one that came before counts.
		s.claimMu.Lock()
		s.cancels.Delete(op.ID)
		over = !ch.cancelled.Load()
		s.claimMu.Unlock()
	}
	switch {
	case err == nil:
		s.settle(op, `status=?, done=total, error='', finished_at=CURRENT_TIMESTAMP`, StatusOK)
	case ch.cancelled.Load() && !over:
		s.settle(op, `status=?, error='', finished_at=CURRENT_TIMESTAMP`, StatusCancelled)
		s.tell(ctx, op.ID)
	case ctx.Err() != nil && !over:
		// The server is stopping: the app runs again at the next start, as it
		// does after a crash. Not one that had written some of its results
		// (Ended).
		s.returnStopped(ctx, op, ch, nil)
	default:
		slog.Warn("ops: plugin action failed", slog.Int64("op", op.ID), slog.String("job", op.Dest), slog.String("err", err.Error()))
		s.settle(op, `status=?, error=?, failed=total, finished_at=CURRENT_TIMESTAMP`, StatusFailed, errMessage(err))
	}
}

// archiveRestarted is an archive job's end when the server stopped before its
// own: what it runs, a password included, was in that server's memory only.
var archiveRestarted = apierr.Encode("restarted", nil, "the server restarted before this archive operation finished; start it again")

func (s *Service) executeJob(ctx context.Context, op *Op, ch *cancelHandle) {
	s.jobsMu.Lock()
	queued := s.jobs[op.ID]
	delete(s.jobs, op.ID)
	s.jobsMu.Unlock()
	if queued.run == nil {
		s.fail(ctx, op, archiveRestarted)
		return
	}
	if queued.cleanup != nil {
		defer queued.cleanup()
	}
	progress := func(done int) {
		if done < 0 {
			done = 0
		}
		if done > op.Total {
			done = op.Total
		}
		op.Done = done
		s.note(ctx, op, `done=?`, done)
	}
	if err := queued.run(ctx, progress); err != nil {
		if stopping(ctx, ch) {
			// Nobody cancelled it, and it cannot be carried on.
			s.fail(ctx, op, archiveRestarted)
			return
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			s.settle(op, `status=?, error='', finished_at=CURRENT_TIMESTAMP`, StatusCancelled)
			return
		}
		// A job that finished and left some of its members out on purpose
		// (an archive member whose name no door accepts or the storage cannot
		// hold, task #238) is partial, not failed: what could land, landed,
		// and the error names what did not.
		var partial interface{ Skips() int }
		if errors.As(err, &partial) {
			progress(op.Total)
			s.settle(op, `status=?, error=?, skipped=?, finished_at=CURRENT_TIMESTAMP`, StatusPartial, encodeFailure(err, ""), partial.Skips())
			return
		}
		op.Failed = 1
		s.settle(op, `status=?, error=?, failed=?, finished_at=CURRENT_TIMESTAMP`, StatusFailed, err.Error(), op.Failed)
		return
	}
	progress(op.Total)
	s.settle(op, `status=?, error='', finished_at=CURRENT_TIMESTAMP`, StatusOK)
}

func (s *Service) runOne(ctx context.Context, drv, dstDrv storage.Driver, op *Op, src string) error {
	// Once the bytes have changed place the catalogue follows, whatever ends
	// the job meanwhile: a Cancel or a stop between the two left a row over
	// bytes that had gone, and an item in the trash nothing could restore.
	rows := context.WithoutCancel(ctx)
	if err := s.refuseChange(ctx, drv, op, src); err != nil {
		return err
	}
	switch op.Kind {
	case OpRename:
		return s.runRename(ctx, drv, op, src)
	case OpRestore:
		return s.runRestore(ctx, op, src)
	case OpPurge:
		return s.runPurge(ctx, op, src)
	case OpUploadCommit:
		// `src` is the staged upload id. The committer owns the driver write
		// and every post-write hook; this worker only owns the retry/progress
		// bookkeeping.
		if s.uploadCommitter == nil {
			return errors.New("ops: no upload committer wired")
		}
		// The commit copies the whole file a second time, staging to storage
		// (issue #144): its bytes are counted like a cross-storage transfer's,
		// in memory, and gone with the run.
		lp := &liveProgress{}
		s.live.Store(op.ID, lp)
		defer s.live.Delete(op.ID)
		return s.uploadCommitter.CommitUpload(ctx, src, func(done, total int64) {
			lp.done.Store(done)
			if total > 0 {
				lp.total.Store(total)
			}
		})
	case OpDelete:
		// Soft-delete: rename the file into `.filex-trash/` and flag the DB
		// row so it's restorable AND leaves the listing. The async worker
		// used to hard-delete and never touch the DB, which left the file
		// both un-trashable and still visible (the listing reads the DB).
		//
		// trash.Put is the one shared implementation of "put these bytes in the
		// trash" — the same call the web UI, WebDAV and the AI surface make — so
		// an async batch delete cannot drift from what a synchronous delete of
		// the same item does.
		//
		// The bytes go first and the rows after, under the storage's row gate
		// (internal/rowgate): a scan between the two would see a live row
		// whose bytes had left, confirm it gone and drop it, and the trash
		// entry the person could restore from would be lost with it. A folder
		// on an object store goes to the trash object by object: it fences
		// its prefix instead (holdFor). Nobody renames, moves or brings
		// back what has the name meanwhile (writehook.Names).
		named, err := writehook.Names(ctx, writehook.TurnWait, op.StorageID, src)
		if err != nil {
			return err
		}
		defer named()
		release, _ := s.holdFor(ctx, drv, op, src)
		defer release()
		out, terr := s.trashItem(ctx, drv, op, src)
		if sr, ok := s.dbsync.(SecondRowSync); ok && terr != nil && !errors.Is(terr, errTrashedBefore) &&
			sr.SecondRow(rows, op.StorageID, drv, src, terr) {
			out, terr = trash.Outcome{Missing: true}, nil
		}
		switch {
		case terr == nil && out.Trashed:
			if s.dbsync != nil {
				s.dbsync.SyncSoftDelete(rows, op.StorageID, src, out.Key)
			}
			s.noteTrashed(rows, op, src)
			return nil

		case errors.Is(terr, errTrashedBefore):
			return nil

		case terr == nil && out.Missing:
			// Source object already gone (stale index / out-of-band delete):
			// drop the cache row outright instead of trashing a phantom, so a
			// batch delete never fails on already-missing items.
			if s.dbsync != nil {
				s.dbsync.SyncHardDelete(rows, op.StorageID, src)
			}
			return nil

		case errors.Is(terr, trash.ErrUnsupported) && activity.SourceFrom(ctx).Rule > 0:
			// ⚠⚠ A rule puts files in the trash and nowhere else: nobody is
			// there to say that this one may go for good.
			return ErrRuleNoTrash

		case errors.Is(terr, trash.ErrUnsupported):
			// Driver can neither move nor copy — nothing can be preserved, so
			// this is a real delete.
			d, ok := drv.(storage.Deleter)
			if !ok {
				return errors.New("driver not deletable")
			}
			if err := d.Delete(ctx, src); err != nil {
				return err
			}
			if s.dbsync != nil {
				s.dbsync.SyncHardDelete(rows, op.StorageID, src)
			}
			return nil

		default:
			s.putBackTrashed(ctx, drv, op, src)
			return terr
		}
	case OpMove:
		if err := s.refuseUnsettledEncryption(ctx, drv, op, src, joinIntoDir(op.Dest, src)); err != nil {
			return err
		}
		if err := refuseTransfer(op, src); err != nil {
			return err
		}
		if s.isCross(op) {
			return s.crossTransfer(ctx, drv, dstDrv, op, src, true)
		}
		return s.moveItem(ctx, drv, op, src)
	case OpCopy:
		if err := s.refuseUnsettledEncryption(ctx, drv, op, src, joinIntoDir(op.Dest, src)); err != nil {
			return err
		}
		if err := refuseTransfer(op, src); err != nil {
			return err
		}
		if s.isCross(op) {
			return s.crossTransfer(ctx, drv, dstDrv, op, src, false)
		}
		dst, done, err := s.copyItem(ctx, drv, op, src)
		defer done()
		if err != nil {
			return err
		}
		if s.dbsync != nil {
			s.dbsync.SyncCopy(rows, op.StorageID, src, dst)
		}
		return nil
	}
	return fmt.Errorf("unknown kind: %s", op.Kind)
}

// moveItem moves one item within its storage.
func (s *Service) moveItem(ctx context.Context, drv storage.Driver, op *Op, src string) error {
	m, ok := drv.(storage.Mover)
	if !ok {
		return errors.New("driver not movable")
	}
	rows := context.WithoutCancel(ctx) // see runOne
	begun, err := s.itemStep(ctx, op, itemKey(op.item))
	if err != nil {
		return err
	}
	// From the first byte that moves to the last row that follows, under
	// the storage's row gate (internal/rowgate, issue #192): see runRename.
	// The destination's name is held from the question whether it is free
	// (PickName), so nobody else in filex is given it. Under the gate that one
	// name is asked about once more, so that what another program put there
	// while the job waited is stepped around, not replaced (sec055).
	//
	// ⚠⚠ The name chosen, not the choice again: a first name somebody holds for
	// long is passed over (PickWait), and a choice made without knowing that
	// answers it again. The two never agreed, and the job went round for as long
	// as the name was held.
	// A folder on an object store fences its prefix and its destination's
	// instead of holding the storage's gate (holdFor).
	rowAt := s.rowTaken(ctx, op.StorageID)
	pick := func(taken Taken) (string, error) {
		return MoveDest(ctx, drv, src, joinIntoDir(op.Dest, src), taken, rowAt)
	}
	dst, done, release := begun, func() {}, func() {}
	letGo := func() {
		release()
		done()
		release, done = func() {}, func() {}
	}
	defer func() { letGo() }()
	// choose picks a place and holds it. It is written down before the first
	// byte: a run that carries this one on finds what had arrived there
	// (resume.go).
	choose := func() (string, error) {
		for {
			letGo()
			var err error
			if dst, done, err = PickName(ctx, op.StorageID, src, pick); err != nil {
				return "", err
			}
			if normOpPath(dst) == normOpPath(src) {
				return dst, nil
			}
			release, _ = s.holdFor(ctx, drv, op, src, dst)
			again, err := MoveDest(ctx, drv, src, dst, rowAt)
			if err != nil {
				return "", err
			}
			if again == dst {
				return dst, s.putItemStep(ctx, op, itemKey(op.item), dst)
			}
		}
	}
	if begun == "" {
		if dst, err = choose(); err != nil || normOpPath(dst) == normOpPath(src) {
			return err
		}
		err = m.Move(ctx, src, dst)
	} else {
		if done, err = writehook.Onto(ctx, writehook.TurnWait, op.StorageID, dst, src); err != nil {
			return err
		}
		release, _ = s.holdFor(ctx, drv, op, src, dst)
		if s.leftTo(ctx, drv, op.StorageID, dst) && storage.Exists(ctx, drv, src) {
			if dst, err = choose(); err == nil && normOpPath(dst) != normOpPath(src) {
				err = m.Move(ctx, src, dst)
			}
		} else {
			dst, err = joinRest(ctx, drv, src, dst, choose)
		}
	}
	if err != nil {
		if !storage.Gone(err) {
			return err
		}
		// Source already gone: the move can't happen, but the stale cache
		// row should not linger — drop it and treat the step as done rather
		// than failing a batch on a phantom.
		if s.dbsync != nil {
			s.dbsync.SyncHardDelete(rows, op.StorageID, src)
		}
		return nil
	}
	if s.dbsync != nil {
		s.dbsync.SyncMove(rows, op.StorageID, src, dst)
	}
	return nil
}

// uniqueCopyDest resolves a non-colliding destination for a copy op.
//
// Two cases force a rename:
//
//  1. Self-copy: `dst == src`. Hetzner / S3 / most object stores reject
//     a CopyObject where the source and destination keys match (it
//     would be a no-op metadata-only edit and AWS rejects it as
//     `InvalidRequest: trying to copy an object to itself ...`). The
//     most common trigger is a "Duplicate" / "Make a copy" UI gesture
//     that drops the duplicate into the source's own directory.
//
//  2. Destination already exists: a paste into a directory that
//     already contains a file with that basename should not silently
//     overwrite — Finder/Nautilus/Explorer all auto-suffix instead.
//
// We probe with `Stat` and fall back to `<base>-copy<ext>`,
// `<base>-copy-2<ext>`, … up to a small bounded number of attempts so a
// pathological directory full of `-copy-N` siblings doesn't loop
// forever. If we somehow can't find a free name, we return the last
// candidate and let the underlying driver decide what to do.
//
// (sweep-2026-05-09 bug 25 — "Kopyasını Oluştur" (Duplicate) was sending
// source == destination and the S3 driver was 400ing the self-copy.)
func uniqueCopyDest(ctx context.Context, drv storage.Driver, src, dst string, taken ...Taken) (string, error) {
	return uniqueDest(ctx, drv, src, dst, copyName, taken...)
}

// namer spells the i-th name offered beside a taken one (i counts from 1):
// what the stem (`report`) and extension (`.docx`, or "") become.
type namer func(stem, ext string, i int) string

// copyName is the copy's spelling: `report-copy.docx`, `report-copy-2.docx`,
// … — what a copy, a move and an app's output get.
func copyName(stem, ext string, i int) string {
	if i == 1 {
		return stem + "-copy" + ext
	}
	return fmt.Sprintf("%s-copy-%d%s", stem, i, ext)
}

// numberedName is a SECOND DOCUMENT's spelling: `report (2).docx`,
// `report (3).docx`, … — the numbering the New document dialog suggests
// (packages/core lib/newDocName suggestDocName) and the one a draft is saved
// under beside a file that already has its name (UniqueDestNumbered). A draft
// is not a copy of what is there, so it is not called one.
func numberedName(stem, ext string, i int) string {
	return fmt.Sprintf("%s (%d)%s", stem, i+1, ext)
}

// uniqueDest is uniqueCopyDest with the spelling of the alternatives named:
// every rule about what counts as taken, the case-only rename and the
// saturation error is this one function's, whichever way the names are
// spelled — only `name` differs between the callers.
func uniqueDest(ctx context.Context, drv storage.Driver, src, dst string, name namer, taken ...Taken) (string, error) {
	occupied := func(p string) bool {
		if storage.Exists(ctx, drv, p) {
			return true
		}
		for _, t := range taken {
			if t != nil && t(p) {
				return true
			}
		}
		return false
	}
	if dst != src && caseOnlyRename(src, dst) {
		// ⚠ On a case-insensitive disk (Windows, macOS) Stat of `C.txt` finds
		// `c.txt` — the item being renamed — and the rename would be turned
		// into `C-copy.txt`. Only an entry spelled EXACTLY like the new name
		// is another item.
		if free, ok := caseOnlyFree(ctx, drv, src, dst, taken); ok && free {
			return dst, nil
		}
	}
	if dst != src && !occupied(dst) {
		return dst, nil
	}
	// Split base + ext for `<base>-copy<ext>` pattern. We rename the
	// *destination* basename rather than the parent dir, so a paste of
	// `users.csv` into `example/` becomes `example/users-copy.csv`,
	// not `example-copy/users.csv`.
	dir := ""
	base := dst
	if idx := strings.LastIndex(dst, "/"); idx >= 0 {
		dir = dst[:idx+1] // keep trailing slash
		base = dst[idx+1:]
	}
	// wiring:e2 names — inside an end-to-end encrypted folder whose names are
	// encrypted, a name the server makes up (`<ciphertext>-copy`) is a name
	// nobody can ever decrypt: the item would sit there as "unreadable". The
	// server cannot make a decryptable one either — it has no key. So a
	// collision there is a conflict for the person to resolve, never a new
	// name. Checked only on a collision, and only for a name shaped like
	// ours, so every other paste behaves exactly as before.
	if e2e.LooksEncryptedName(base) && encryptedDirOnDriver(ctx, drv, dir) {
		return "", fmt.Errorf("%w: %s", ErrEncryptedNameTaken, dst)
	}
	stem := base
	ext := ""
	if dotIdx := strings.LastIndex(base, "."); dotIdx > 0 {
		stem = base[:dotIdx]
		ext = base[dotIdx:]
	}
	for i := 1; i <= 100; i++ {
		candidate := dir + name(stem, ext, i)
		if candidate != src && !occupied(candidate) {
			return candidate, nil
		}
	}
	// ⚠⚠ Saturated: an ERROR, never `dst`. It used to hand back the taken
	// name "to let the driver surface the collision" — but every driver's
	// Move and Copy REPLACE an occupied destination (a local rename does, an
	// object store's copy-then-delete does), so a folder already holding
	// `a-copy.txt` … `a-copy-100.txt` had its `a.txt` silently overwritten.
	return "", fmt.Errorf("%w: %s", ErrNoFreeName, dst)
}

// ErrNoFreeName means every name a move or copy would give an item beside a
// taken destination is taken as well. Nothing was written.
var ErrNoFreeName = errors.New("no free name left beside the destination")

// ErrEncryptedNameTaken means the destination, inside an end-to-end encrypted
// folder whose names are encrypted, already holds an item with this name —
// and the server, holding no key, cannot pick another name that would still
// decrypt. Nothing was written. Wraps ErrNoFreeName, so every caller that
// answers "name taken" for that answers it for this too.
var ErrEncryptedNameTaken = fmt.Errorf("%w: an item with this name already exists in this encrypted folder, and the server cannot choose another name for it", ErrNoFreeName)

// encryptedDirOnDriver reports whether dir (a destination folder, in the
// driver's own path form, trailing slash allowed) is inside an end-to-end
// encrypted folder: it or an ancestor holds the `.filex-e2e.json` marker.
// Asked of the driver, not the catalogue, because the ops worker has only
// the driver — and only after a collision, so the walk is rare. A driver
// that cannot answer counts as "yes" (storage.Exists fails closed): refusing
// a new name is the safe side of that error.
func encryptedDirOnDriver(ctx context.Context, drv storage.Driver, dir string) bool {
	lead := ""
	if strings.HasPrefix(dir, "/") {
		lead = "/"
	}
	rel := strings.Trim(dir, "/")
	for {
		marker := lead + e2e.MarkerName
		if rel != "" {
			marker = lead + rel + "/" + e2e.MarkerName
		}
		if storage.Exists(ctx, drv, marker) {
			return true
		}
		if rel == "" {
			return false
		}
		if i := strings.LastIndex(rel, "/"); i >= 0 {
			rel = rel[:i]
		} else {
			rel = ""
		}
	}
}

// Taken is an extra "is this name taken?" a caller can add to a destination
// check — the catalogue's live rows, which the driver cannot see when a row's
// bytes went missing. Moving onto such a name would make the catalogue drop
// that row, and its history with it.
type Taken func(rel string) bool

// caseOnlyRename reports a rename that changes nothing but the case.
func caseOnlyRename(src, dst string) bool {
	s, d := normOpPath(src), normOpPath(dst)
	return s != "" && s != d && strings.EqualFold(s, d)
}

// caseOnlyFree lists dst's folder and reports whether an entry spelled
// exactly like dst exists (then it is another item and the name is taken).
// ok is false when the folder cannot be listed; the caller then falls back
// to the ordinary check.
func caseOnlyFree(ctx context.Context, drv storage.Driver, src, dst string, taken []Taken) (free, ok bool) {
	lister, isLister := drv.(interface {
		List(ctx context.Context, p string) ([]storage.Object, error)
	})
	if !isLister {
		return false, false
	}
	d := normOpPath(dst)
	objs, err := lister.List(ctx, "/"+path.Dir(d))
	if err != nil {
		return false, false
	}
	base := path.Base(d)
	for _, o := range objs {
		if o.Name == base {
			return false, true
		}
	}
	for _, t := range taken {
		if t != nil && t(dst) {
			return false, true
		}
	}
	return true, true
}

func (s *Service) fail(ctx context.Context, op *Op, msg string) {
	s.settle(op, `status=?, error=?, finished_at=CURRENT_TIMESTAMP, failed=total`, StatusFailed, msg)
	s.tell(ctx, op.ID)
}

func errMessage(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// joinIntoDir builds dest/<basename(src)> using forward slashes.
//
// Plain rename (single source, dest already a full path) is also supported
// — if dest doesn't end with `/` we treat it literally.
// joinIntoDir resolves an operation's destination for one source.
//
// A dest that ends in "/" is a DIRECTORY: the source keeps its own basename
// inside it. Anything else is a literal target (a rename). An empty dest
// leaves the source path alone.
//
// ⚠ The storage root arrives here as "/", and path.Join is what keeps that
// case honest: "/" + "a/b.txt" must be "b.txt", not "/b.txt". A leading slash
// is harmless on a local disk and a real object on S3 — a key whose first
// path segment is empty, which no listing shows where the user expects it.
func joinIntoDir(dest, src string) string {
	if dest == "" {
		return src
	}
	if !strings.HasSuffix(dest, "/") {
		return dest
	}
	idx := strings.LastIndex(strings.TrimRight(src, "/"), "/")
	base := src
	if idx >= 0 {
		base = src[idx+1:]
	}
	return path.Join(strings.TrimRight(dest, "/"), base)
}

// ErrIntoOwnDescendant is "you asked to put this folder inside itself".
//
// ⚠ Measured on a local storage 2026-09-13, before this guard existed: the
// submit answered 202, the row went to the queue, and the WORKER failed a
// moment later with `rename /srv/data/x /srv/data/x/child/x: invalid argument`.
// Three things wrong with that. The person is told nothing at click time; the
// reason they eventually see is an OS errno and a SERVER path, which is both
// meaningless to them and more than they should be shown; and the refusal is
// the local driver's, not ours — an object store has no rename, so the same
// request there walks the tree and copies it into a destination that is inside
// the tree it is walking.
//
// The answer belongs here, synchronously, in the one funnel both the unified
// endpoint and the per-verb wrappers pass through. A destination picker can
// (and does) grey the folder out, but a picker is a courtesy: the API is
// reachable without it.
var ErrIntoOwnDescendant = errors.New("ops: a folder cannot be moved or copied into itself or into one of its own subfolders")

// Targets is what one queued operation writes, for writegate.Check: on the
// source storage and on the destination storage. SubmitTo judges every
// operation by it — the explorer's copy, move and delete, the unified
// /api/files/ops endpoint, an app's action and a scheduled one — and the
// handlers ask the same function earlier, so the two cannot disagree about
// what an operation touches.
//
//   - move and delete TAKE their sources (and everything under a folder): a
//     frozen document, or the folder around it, does not move or go.
//   - copy and an app's action only READ their sources: named, not changed.
//     (An app's output is judged where it is written, handlers.AppPlugins.)
//   - a copy or move destination is named, not replaced: the worker
//     de-collides (UniqueDest / MoveDest), so nothing already there is
//     overwritten.
//   - a rename TAKES its source and WRITES its new name, the way the
//     explorer's own rename is judged; a taken name fails the op.
//   - a restore's and a purge's sources are trash entry ids, not paths: the
//     handler judges each entry before it queues them (handlers.Trash).
//
// Every one of them is judged on filex's own names — a copy INTO
// `.filex-trash` is a file nobody can find, a move OUT of `.filex-open` takes
// a document from under the desktop that is about to write it back.
// Upload commits are not judged here: their sources are staged-upload ids,
// and the target was judged when the upload began (StagedUpload.Begin).
func Targets(kind string, sources []string, dest string) (src, dst []writegate.Target) {
	if kind == OpUploadCommit || kind == OpRestore || kind == OpPurge {
		return nil, nil
	}
	for _, raw := range sources {
		rel := opRel(raw)
		switch kind {
		case OpMove, OpDelete, OpRename:
			src = append(src, writegate.Writes(rel))
		default:
			src = append(src, writegate.Names(rel))
		}
		if kind == OpCopy || kind == OpMove {
			dst = append(dst, writegate.Names(opRel(dest)), writegate.Names(opRel(joinIntoDir(dest, raw))))
		}
		if kind == OpRename {
			dst = append(dst, writegate.Writes(opRel(dest)))
		}
	}
	return src, dst
}

// opRel is a storage-relative path from any spelling a queued operation
// carries (`adapter://a/b`, `/a/b/`, `a/b`) — the key app locks are stored
// under.
func opRel(p string) string {
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+3:]
	}
	return normOpPath(p)
}

// refuseSelfDescendant rejects a copy/move whose real destination lands inside
// one of its own sources.
//
// It computes the FINAL target with joinIntoDir — the same function the worker
// uses — rather than comparing the raw dest, because "into this directory"
// (trailing slash) and "to this exact path" (no slash) mean different things
// and only one of them appends the basename.
//
// Two deliberate narrowings:
//   - Only within ONE storage. `a://x` into `b://x/sub` is two different trees
//     that happen to share a name; refusing it would break a legitimate paste.
//   - Only a STRICT descendant. A target equal to its source is a rename to
//     the same name (a no-op) or a self-copy, both of which the existing
//     de-collision path already handles.
func refuseSelfDescendant(storageID, destStorageID int64, sources []string, dest string) error {
	if storageID != destStorageID {
		return nil
	}
	for _, src := range sources {
		s := normOpPath(src)
		if s == "" {
			// The storage root. Everything is inside it, so a copy of the
			// root into any path under it is the same trap.
			if normOpPath(joinIntoDir(dest, src)) != "" {
				return ErrIntoOwnDescendant
			}
			continue
		}
		if strings.HasPrefix(normOpPath(joinIntoDir(dest, src))+"/", s+"/") &&
			normOpPath(joinIntoDir(dest, src)) != s {
			return ErrIntoOwnDescendant
		}
	}
	return nil
}

// normOpPath puts a source or destination into one comparable form: no leading
// or trailing slash, traversal collapsed, "" for the storage root.
func normOpPath(p string) string {
	p = strings.Trim(path.Clean("/"+strings.Trim(p, "/")), "/")
	if p == "." {
		return ""
	}
	return p
}

func scanOp(row *sql.Row) (*Op, error) {
	op := &Op{}
	var srcJSON string
	if err := row.Scan(&op.ID, &op.Kind, &op.StorageID, &op.DestStorageID, &srcJSON, &op.Dest, &op.Total, &op.Done, &op.Failed, &op.Skipped, &op.Status, &op.Error, &op.CreatedAt, &op.StartedAt, &op.FinishedAt, &op.ActorID); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(srcJSON), &op.Sources)
	shape(op)
	return op, nil
}
