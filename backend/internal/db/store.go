package db

import (
	"context"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/listorder"
	"github.com/brf-tech/filex/backend/internal/model"
)

// NodeAgg is a lightweight node row used for folder-size aggregation
// (internal/sync.RecomputeFolderSizes): just enough to walk the tree and sum
// descendant file sizes into each folder's cached size.
// UserPrefsDoc is one stored preference document (00047): the surface it
// belongs to, the JSON and when it was last written.
type UserPrefsDoc struct {
	Surface   string
	Doc       string
	UpdatedAt time.Time
}

type NodeAgg struct {
	ID       int64
	ParentID *int64
	IsDir    bool
	Size     int64
	// Mtime is the node's backend_mtime (nullable). For folders it feeds the
	// "last activity" date = newest descendant mtime (see RecomputeFolderSizes).
	Mtime *time.Time
}

// RewindStore is what internal/rewind keeps and asks (RewindSQL,
// NodesUnderSQL).
type RewindStore interface {
	CreateRewind(ctx context.Context, w *model.Rewind) error
	GetRewind(ctx context.Context, id int64) (*model.Rewind, error)
	GetRewindByOp(ctx context.Context, opID int64) (*model.Rewind, error)
	ListRewinds(ctx context.Context, storages []int64, before int64, limit int) ([]*model.Rewind, error)
	ListRewindsIn(ctx context.Context, storageID int64, states ...string) ([]*model.Rewind, error)
	ListRewindsBefore(ctx context.Context, ms int64, limit int, states ...string) ([]*model.Rewind, error)
	MoveRewind(ctx context.Context, w *model.Rewind, from ...string) (bool, error)
	SetRewindStep(ctx context.Context, id int64, step string, at int64) error
	DeleteRewind(ctx context.Context, id int64) error

	JournalSpan(ctx context.Context, storageID, sinceMs int64) (from, to int64, err error)
	LastFileChange(ctx context.Context) (int64, error)
	ContentChangedAfter(ctx context.Context, nodeID, id int64) (bool, error)
	AddRewindChanged(ctx context.Context, w *model.Rewind, from, to int64) error
	AddRewindNodes(ctx context.Context, rewindID int64, nodes []int64) error
	AddRewindVersioned(ctx context.Context, w *model.Rewind, from, to time.Time) error
	AddRewindTrashed(ctx context.Context, w *model.Rewind, from, to time.Time) error
	AddRewindFolders(ctx context.Context, folders []*model.RewindItem) error
	EachFolderChange(ctx context.Context, storageID, sinceMs, to int64, fn func(*model.FileChange) error) error
	EachChangeNamed(ctx context.Context, storageID, sinceMs, to int64, name string, fn func(*model.FileChange) error) error
	EachChangeOf(ctx context.Context, nodes []int64, sinceMs, to int64, fn func(*model.FileChange) error) error
	EachVersionOf(ctx context.Context, nodes []int64, fn func(*model.NodeVersion) error) error
	NodesByID(ctx context.Context, ids []int64) ([]*model.Node, error)
	FileIDsUnder(ctx context.Context, storageID int64, dir string, deleted bool, after int64, limit int) ([]int64, error)
	UncoveredUnder(ctx context.Context, rewindID, storageID int64, dir string) (bool, error)
	OfficeNodesOpen(ctx context.Context, nodes []int64, nowUnix int64) (map[int64]bool, error)
	RewindGaps(ctx context.Context, storageID, sinceMs int64) ([][2]int64, error)
	ListRewindHours(ctx context.Context, storageID int64, dir string, fromMs, toMs int64) ([]*model.RewindHour, error)
	ListRewindAccounts(ctx context.Context, storageID int64, dir string, sinceMs int64, limit int) ([]*model.RewindAccount, error)
	CoEditPathsOpen(ctx context.Context, storageID int64) ([]string, error)
	HoldNodeVersion(ctx context.Context, versionID, untilUnix int64) error
	HoldRewindTargets(ctx context.Context, rewindID, untilUnix int64) error

	ListRewindItems(ctx context.Context, rewindID int64, q model.RewindItemQuery) ([]*model.RewindItem, error)
	NextRewindUnjudged(ctx context.Context, rewindID int64, limit int) ([]*model.RewindItem, error)
	CountRewindUnjudged(ctx context.Context, rewindID int64) (int64, error)
	NextRewindWork(ctx context.Context, rewindID int64, turn int, after int64, limit int) ([]*model.RewindItem, error)
	RewindItemOf(ctx context.Context, rewindID, nodeID int64) (*model.RewindItem, error)
	SaveRewindItems(ctx context.Context, judged []*model.RewindItem, drop []int64) error
	TallyRewind(ctx context.Context, rewindID int64) ([]model.RewindTally, error)
	ChangeRewindItems(ctx context.Context, rewindID int64, q model.RewindItemQuery, selected *bool, newFiles string) (int64, error)
	BeginRewindItems(ctx context.Context, rewindID int64) error
	RetryRewindItems(ctx context.Context, rewindID int64, reasons ...string) error
	SetRewindItemResult(ctx context.Context, id int64, result, reason string) error
	SetRewindItemGoesTo(ctx context.Context, id int64, to string) error
}

// Store is the interface implemented by every dialect-specific query
// adapter. Methods are intentionally tiny domain operations — handlers
// should never reach into *sql.DB directly.
//
// In a fully-generated setup this surface would be sqlc's Querier
// interface; here we hand-roll it so the skeleton compiles without a
// `sqlc generate` step.
type Store interface {
	// Lifecycle
	Ping(ctx context.Context) error
	Close() error

	// WithTx runs fn in ONE transaction: every statement a Store method runs
	// with the context fn is handed is part of it — through the wrappers
	// (quotastore, identitystore) too, since they pass the context on. It
	// commits when fn returns nil and rolls back otherwise. See tx.go for
	// what must NOT run inside it (anything reaching the database through
	// another handle, the job queue above all).
	WithTx(ctx context.Context, fn func(ctx context.Context) error) error

	// Storages
	CreateStorage(ctx context.Context, s *model.Storage) (*model.Storage, error)
	GetStorage(ctx context.Context, id int64) (*model.Storage, error)
	GetStorageByName(ctx context.Context, name string) (*model.Storage, error)
	// GetStorageByUID resolves a storage by the identifier it keeps for life.
	// The file protocols accept it in place of the name so a mount survives a
	// rename; see model.Storage.UID.
	GetStorageByUID(ctx context.Context, uid string) (*model.Storage, error)
	// ListStorages and ListEnabledStorages list in the admin's order: placed
	// storages by sort_order, then unplaced ones by id (model.Storage.SortOrder).
	ListStorages(ctx context.Context) ([]*model.Storage, error)
	ListEnabledStorages(ctx context.Context) ([]*model.Storage, error)
	// UpdateStorage writes every column the edit form owns — not sort_order.
	UpdateStorage(ctx context.Context, s *model.Storage) error
	UpdateStorageSyncCursor(ctx context.Context, id int64, at time.Time, token string) error
	DeleteStorage(ctx context.Context, id int64) error
	// LockOwnedBytes answers how many bytes each account owns on a storage and
	// keeps that true until the transaction in ctx ends (NodeGoneSQL).
	LockOwnedBytes(ctx context.Context, storageID int64) (map[int64]int64, error)
	// SetStorageOrder places ordered[i] at position i+1 and clears (NULL) the
	// position of every id in cleared, in one transaction (issue #57;
	// StorageOrderSQL). It does not check the ids: the caller decides which
	// storages it may order.
	SetStorageOrder(ctx context.Context, ordered []int64, cleared []int64) error

	// Nodes
	CreateNode(ctx context.Context, n *model.Node) (*model.Node, error)
	GetNode(ctx context.Context, id int64) (*model.Node, error)
	GetNodeByPath(ctx context.Context, storageID int64, pathHash string) (*model.Node, error)
	// GetNodeByPathIncludingDeleted answers "is there ANY row at this path",
	// live or trashed. The sync worker asks it so that an object appearing
	// where a trashed row still sits is reported rather than silently
	// conflated with it.
	//
	// Since migration 00032 the unique index over (storage_id, path_hash) is
	// partial on live rows, so several trashed rows may share a path with at
	// most one live one. Implementations MUST return the live row when there
	// is one, and otherwise the most recently trashed row -- an arbitrary
	// pick would make the sync's decision depend on row order.
	GetNodeByPathIncludingDeleted(ctx context.Context, storageID int64, pathHash string) (*model.Node, error)
	// ListLiveNodesInTrash returns every LIVE node of a storage whose path is
	// the trash bucket or sits inside it. Nothing should ever be live in
	// there: it is either a trashed item an older sync worker un-deleted, or
	// a row that same worker minted for the trash's own bytes. The sync pass
	// uses it to clear both up. trashPrefix is given without a leading slash
	// (`trash.Prefix`); implementations match the stored path with and
	// without one, because drivers differ on that.
	ListLiveNodesInTrash(ctx context.Context, storageID int64, trashPrefix string) ([]*model.Node, error)
	// ListNodesUnder returns the row at dir and every row below it, in both
	// path spellings drivers produce ("/a/b" and "a/b"), in id order;
	// includeDeleted adds soft-deleted rows. The match is EXACT: names compare
	// byte for byte, so a folder of another case, a sibling that only starts
	// with its name and a `%` or `_` read as a wildcard never match, and a
	// folder whose name is not ASCII matches as reliably as one that is. The
	// storage root ("" or "/") is never a subtree and returns nothing.
	//
	// "Below dir" is a byte range of path that an index answers (migration
	// 00083, NodesUnderSQL), here and in the three questions further down
	// that are matched the same way: what they cost follows the folder's
	// rows, not the storage's.
	ListNodesUnder(ctx context.Context, storageID int64, dir string, includeDeleted bool) ([]*model.Node, error)
	// EachFileUnder hands f the live files below dir one at a time, in no
	// order, until f says false; dir "" is the whole storage. ⚠ f must not ask
	// the database anything: the rows are still being read.
	EachFileUnder(ctx context.Context, storageID int64, dir string, f func(n *model.Node) bool) error
	ListNodesByParent(ctx context.Context, storageID int64, parentID *int64) ([]*model.Node, error)
	// AggNodes returns a lightweight {id, parent_id, is_dir, size} row for every
	// live node of a storage — the input to folder-size aggregation.
	AggNodes(ctx context.Context, storageID int64) ([]NodeAgg, error)
	// SetNodeSize overwrites a node's cached size. Used to store recursive folder
	// totals (see internal/sync.RecomputeFolderSizes).
	SetNodeSize(ctx context.Context, id int64, size int64) error
	// SetNodeMtime overwrites a node's cached backend_mtime. Used to give folders
	// a "last activity" date (newest descendant mtime) so the explorer can show a
	// date for directories whose driver reports none (e.g. synthetic S3 prefixes).
	SetNodeMtime(ctx context.Context, id int64, mtime *time.Time) error
	UpdateNodeMeta(ctx context.Context, id int64, size int64, mime, etag string, mtime time.Time) error
	TouchNodeSeen(ctx context.Context, id int64) error
	SoftDeleteNode(ctx context.Context, id int64) error
	// SoftDeleteAndRetag flips deleted_at + rewrites path/path_hash to a
	// trash key in one shot, while saving the original path in
	// storage_key. Used by vfDelete after the on-disk rename so the
	// original-path slot is freed (UNIQUE(storage_id, path_hash)). The
	// grants at the original path and below go to the trash key with the
	// rows (GrantsIntoTrash, task #403).
	SoftDeleteAndRetag(ctx context.Context, id int64, trashPath, trashHash, origPath string) error
	HardDeleteNode(ctx context.Context, id int64) error
	MoveNode(ctx context.Context, id int64, parentID *int64, name, path, pathHash string) error
	ListStaleNodes(ctx context.Context, storageID int64, before time.Time) ([]*model.Node, error)
	// ListVanishedNodeIDs returns, above afterID and in id order, the ids of a
	// storage's rows soft-deleted WHERE THEY STOOD (deleted, path outside
	// `.filex-trash/`): rows whose bytes were never parked in the trash, which
	// the storage sync drops for good (issue #74). See VanishedSQL.
	ListVanishedNodeIDs(ctx context.Context, storageID, afterID int64, limit int) ([]int64, error)
	// CountChildRows counts the rows, live or deleted, whose parent_id is
	// parentID: what the parent_id cascade would take with that row.
	CountChildRows(ctx context.Context, parentID int64) (int, error)
	// ListHeldFolders returns, in id order, up to limit of a storage's
	// deleted rows that live rows still name as their parent, each with how
	// many: the folders the trash purge keeps (trash.ErrRowsStillUnder,
	// issue #383). See VanishedSQL.
	ListHeldFolders(ctx context.Context, storageID int64, limit int) ([]HeldFolder, error)
	// The file check (internal/filecheck, migration 00158). See FileDamageSQL.
	// ListNodeIDsToCheck pages through the live files whose bytes are on
	// their storage; RecordNodeDigest keeps the SHA-256 read for content that
	// had none; the rest are the findings: files whose bytes are not the ones
	// their digest was recorded for.
	ListNodeIDsToCheck(ctx context.Context, afterID int64, limit int) ([]int64, error)
	RecordNodeDigest(ctx context.Context, n *model.Node, digest string) error
	MarkFileDamaged(ctx context.Context, d FileDamage) error
	ClearFileDamage(ctx context.Context, nodeID int64) error
	ForgetSettledFileDamage(ctx context.Context) error
	ClaimUntoldFileDamage(ctx context.Context) (int, error)
	ListFileDamage(ctx context.Context, limit int) ([]FileDamage, int, error)
	// MarkNodeUnavailable records that the storage could not answer for the
	// live row id (migration 00078, issue #104), and reports whether that
	// changed the row. See NodeUnavailableSQL.
	MarkNodeUnavailable(ctx context.Context, id int64, reason string) (bool, error)
	// ClearNodeUnavailable lifts that mark, reporting whether there was one.
	ClearNodeUnavailable(ctx context.Context, id int64) (bool, error)
	// UnavailableAt returns the row that makes rel unavailable - rel's own, or
	// a folder's above it - or nil.
	UnavailableAt(ctx context.Context, storageID int64, rel string) (*UnavailableEntry, error)
	// SetNodeLinkState records why row id is a link filex will not follow -
	// the driver's storage.MetaLinkState as the sync last listed it
	// (migration 00098) - and reports whether that changed the row; "" clears
	// it. See NodeLinkStateSQL.
	SetNodeLinkState(ctx context.Context, id int64, state string) (bool, error)
	// NodeLinkStates returns the recorded reason of every row in ids that has
	// one. The common node reads do not carry it (model.Node.LinkState): a
	// listing asks for its link rows' reasons with this.
	NodeLinkStates(ctx context.Context, ids []int64) (map[int64]string, error)
	// SetNodeE2EHead records what the first bytes of a file in an encrypted
	// folder said (migration 00166). See NodeE2EHeadSQL.
	SetNodeE2EHead(ctx context.Context, id int64, h E2EHead) error
	// NodeE2EHeads returns it for every row in ids that was looked at.
	NodeE2EHeads(ctx context.Context, ids []int64) (map[int64]E2EHead, error)
	// ListPathsFrom returns the path of every row, live or deleted, whose path
	// begins with start, byte for byte and with or without the leading slash:
	// for a trash key's time and random part, the rows of that one delete
	// whatever its name was. start ends in an ASCII character.
	ListPathsFrom(ctx context.Context, storageID int64, start string) ([]string, error)
	// ListStaleNodesUnder is ListStaleNodes bounded to the rows strictly BELOW
	// dir (the folder's own row excluded), matched exactly as ListNodesUnder
	// matches — the tombstone candidates of a folder rescan.
	ListStaleNodesUnder(ctx context.Context, storageID int64, dir string, before time.Time) ([]*model.Node, error)
	// CountLiveNodesUnder counts the live rows strictly below dir — the
	// baseline a folder rescan's 70% guard compares what it saw against.
	CountLiveNodesUnder(ctx context.Context, storageID int64, dir string) (int64, error)
	// HasLiveNodesUnder reports whether a live row sits strictly below dir,
	// matched exactly as ListNodesUnder matches - what tells a new folder
	// from one that holds something. It is CountLiveNodesUnder > 0 for a
	// caller that does not need the number, answered by the first row found.
	// The storage root is never a subtree: false.
	HasLiveNodesUnder(ctx context.Context, storageID int64, dir string) (bool, error)
	// StatsUnder is StorageStats for one folder and everything below it, or
	// for one file: the live file rows at and below dir (drafts left out, as
	// StorageStats leaves them out), matched exactly as ListNodesUnder
	// matches. So the figures of folders that do not hold one another add
	// up, and for folders that between them hold every row they add up to
	// StorageStats. The drive usage a person with folder grants is shown
	// (GET /api/files/quota/storages, issue #149). The storage root is never
	// a subtree: 0, 0 (its figure is StorageStats).
	StatsUnder(ctx context.Context, storageID int64, dir string) (fileCount int64, totalBytes int64, err error)
	CountNodesByStorage(ctx context.Context, storageID int64) (int64, error)

	// Replication targets — separate entity. Storages.replica_target_id
	// is the FK linking a primary to one of these.
	ListReplicationTargets(ctx context.Context) ([]*model.ReplicationTarget, error)
	GetReplicationTarget(ctx context.Context, id int64) (*model.ReplicationTarget, error)
	CreateReplicationTarget(ctx context.Context, rt *model.ReplicationTarget) (*model.ReplicationTarget, error)
	UpdateReplicationTarget(ctx context.Context, rt *model.ReplicationTarget) error
	DeleteReplicationTarget(ctx context.Context, id int64) error
	// StorageStats returns (file_count, total_size_bytes) for a storage,
	// excluding directories and soft-deleted nodes. Used by the admin
	// storages list page so each row can show "N files, 1.2 GB" without
	// the SPA looping every node row.
	StorageStats(ctx context.Context, storageID int64) (fileCount int64, totalBytes int64, err error)

	// ── Lazy catalogue: per-folder state (migration 00059) ──
	//
	// What a lazily catalogued storage knows about each of its folders
	// (docs/LAZY-CATALOGUE.md). Paths are canonical ("/" for the root,
	// "/a/b" below it) and keyed by pathkey.Hash like nodes.
	//
	// GetCatalogueFolder returns (nil, nil) when the folder has no row.
	GetCatalogueFolder(ctx context.Context, storageID int64, pathHash string) (*model.CatalogueFolder, error)
	// DiscoverCatalogueFolders records folders seen in a parent's listing as
	// uncatalogued; a folder that already has a row keeps it untouched.
	DiscoverCatalogueFolders(ctx context.Context, storageID int64, folders []model.CatalogueFolder) error
	// RecordCatalogueFolder writes every column of one folder's row.
	RecordCatalogueFolder(ctx context.Context, f *model.CatalogueFolder) error
	// SetCatalogueFolderWatch records a watch placed (watchedAt set: state
	// watched) or removed (nil: state catalogued) on a folder that has been
	// catalogued. An uncatalogued or missing row is left alone.
	SetCatalogueFolderWatch(ctx context.Context, storageID int64, pathHash string, watchedAt *time.Time, reconcileOnOpen bool) error
	// TouchCatalogueFolderVisit stamps visited_at on an existing row.
	TouchCatalogueFolderVisit(ctx context.Context, storageID int64, pathHash string, at time.Time) error
	// ListCatalogueFolders returns the rows a filter selects: by default the
	// shallowest first; with ReconciledBefore, catalogued (unwatched) rows
	// oldest first.
	ListCatalogueFolders(ctx context.Context, storageID int64, f model.CatalogueFolderFilter) ([]*model.CatalogueFolder, error)
	// CountCatalogueFolders counts a storage's rows per state.
	CountCatalogueFolders(ctx context.Context, storageID int64) (model.CatalogueCounts, error)
	// ResetCatalogueWatches demotes every watched row to catalogued with
	// reconcile_on_open set — the watches died with the previous process.
	ResetCatalogueWatches(ctx context.Context, storageID int64) (int64, error)
	// DeleteCatalogueFoldersUnder drops the folder's row and every row below
	// it (the folder is gone from the storage).
	DeleteCatalogueFoldersUnder(ctx context.Context, storageID int64, dir string) error
	// HasUncataloguedUnder reports whether any folder strictly below dir is
	// still uncatalogued ("/" asks about the whole storage).
	HasUncataloguedUnder(ctx context.Context, storageID int64, dir string) (bool, error)
	// SearchNodes returns up to `limit` live nodes of a storage whose NAME
	// answers m — every word in it, compared through internal/namefold (see
	// model.NameMatch) — ranked by m.Prefer before the LIMIT. It is the
	// search an install without the index runs, and every caller reaches it
	// through search.Fallback.Candidates. No words, no rows.
	//
	// ⚠ EVERY word is a condition, never one of them: the fallback used to
	// send only the longest word and check the rest in Go over the first rows
	// by name, and a word most files shared pushed the file past the LIMIT
	// (GitHub PR #46, measured on a 169k-file catalogue: the file at row
	// 33 623 of a 1 000-row window).
	//
	// ⚠ Rank BEFORE the limit, never after: a LIMIT on `ORDER BY name` keeps
	// the alphabetically first rows, and a search for `report` among a
	// thousand `a-report-…` files lost `report.txt` itself.
	//
	// ⚠ The stored name goes through the same normaliser as the words, spelt
	// in each dialect: fx_match/fx_rank (Go, registered on SQLite),
	// normalize+lower on PostgreSQL, and on MySQL, which can compose nothing,
	// its accent- and case-insensitive collation over both the composed and
	// the decomposed form of each word. TestSearchNodesOnEveryEngine holds
	// the three to one answer.
	SearchNodes(ctx context.Context, storageID int64, m model.NameMatch, limit int) ([]*model.Node, error)

	// Users
	CreateUser(ctx context.Context, email, passwordHash, role, locale, tz string) (*model.User, error)
	GetUser(ctx context.Context, id int64) (*model.User, error)
	// GetUserByEmail is sql.ErrNoRows without one. ⚠ Every lookup by address
	// ends with AtAddress: an engine's collation may answer another address.
	GetUserByEmail(ctx context.Context, email string) (*model.User, error)
	// Dual-side login (migration 00025): an account answers to its e-mail or
	// its username. Reach these through identity.Resolve, not directly — the
	// rule for deciding which one an identifier is belongs in one place.
	GetUserByUsername(ctx context.Context, username string) (*model.User, error)
	SetUserUsername(ctx context.Context, id int64, username string) error
	// Multi-tenancy (docs/MULTI-TENANCY.md): look a user up within one provider
	// (tenant); re-home a user to a provider + record its OIDC subject (JIT).
	GetUserByProviderEmail(ctx context.Context, providerID int64, email string) (*model.User, error)
	// SetUserProvider re-homes a user. An empty oidcSubject also drops the
	// account's SSO identity (its issuer, migration 00079): an account moved
	// to another tenant is bound to nobody there.
	SetUserProvider(ctx context.Context, userID, providerID int64, oidcSubject string) error
	// The SSO identity an account is bound to (migration 00079, OIDCIdentitySQL):
	// lookups that never leave one tenant, the bind, and the server's own
	// reason for an account it opened switched off.
	GetUserByOIDCIdentity(ctx context.Context, t UserTenant, issuer, subject string) (*model.User, error)
	GetUserInTenantByEmail(ctx context.Context, t UserTenant, email string) (*model.User, error)
	SetUserOIDCIdentity(ctx context.Context, userID int64, issuer, subject string) error
	ClearUserOIDCIdentity(ctx context.Context, userID int64) (bool, error)
	SetProviderOIDCTrustEmail(ctx context.Context, providerID int64, trust bool) error
	SetUserDisabledReason(ctx context.Context, userID int64, reason string) error
	// EnsureUserUID is the account's identifier that never changes
	// (migration 00141), assigned the first time it is asked for; the name of
	// the folder the New accounts setting gives (auth.MakeHomeFolder).
	EnsureUserUID(ctx context.Context, userID int64) (string, error)
	// SetUserHomeFolderDue and UserHomeFolderDue: whether the account is
	// still owed that folder (a sign-in tries again while it is).
	SetUserHomeFolderDue(ctx context.Context, userID int64, due bool) error
	UserHomeFolderDue(ctx context.Context, userID int64) (bool, error)
	// ListUserNodeLinks is every live node any account flagged with key
	// (user_node_meta), with its storage and path: the own folders the
	// explorer names after their owners (task #400). AccountUIDSQL.
	ListUserNodeLinks(ctx context.Context, key string) ([]UserNodeLink, error)
	// SetUserAuthSource records where an account comes from (migration 00084):
	// model.AuthSourceLocal, SSO, LDAP or Proxy.
	SetUserAuthSource(ctx context.Context, userID int64, source string) error
	// SetUserAuthDirectory records which LDAP directory made an account
	// (its provider slug: "ldap", "ldap-2"…; migration 00084).
	SetUserAuthDirectory(ctx context.Context, userID int64, directory string) error
	// GetUserByDirectoryID finds the account a directory entry's permanent id
	// was recorded on (model.User.DirectoryID; migration 00085).
	GetUserByDirectoryID(ctx context.Context, directoryID string) (*model.User, error)
	// SetUserDirectoryID records a directory account's permanent id.
	SetUserDirectoryID(ctx context.Context, userID int64, directoryID string) error
	// SetUserEnabledByDirectory is SetUserEnabled for directory sync: switched
	// off, the account's disabled_reason says the directory did it
	// (model.DisabledByDirectory), so sync may undo it; switched on, the
	// reason is cleared.
	SetUserEnabledByDirectory(ctx context.Context, userID int64, enabled bool) error
	// SetUserAdminByGroup makes an account an administrator because a group
	// gives its members Administrator (model.User.AdminByGroup). Every
	// UpdateUserRole clears the mark.
	SetUserAdminByGroup(ctx context.Context, userID int64) error
	ListUsersByProvider(ctx context.Context, providerID int64) ([]*model.User, error)
	ListUsers(ctx context.Context) ([]*model.User, error)
	CountUsers(ctx context.Context) (int64, error)
	UpdateUserPassword(ctx context.Context, id int64, hash string) error
	// LockUser holds the account's row until the transaction ctx carries
	// (WithTx) ends, and reads it as it is now: a password change, a key being
	// made for the account and a device being disconnected happen one after the
	// other, on every engine. ⚠ Call it first in the transaction: on MySQL an
	// earlier read fixes what the later ones see.
	LockUser(ctx context.Context, id int64) (*model.User, error)
	// UpdateUserEmail writes an address the CALLER vouches for: an
	// administrator, the directory, the operating system. It clears
	// model.User.EmailUnconfirmed and ends the change the person had asked
	// for. ⚠ An address the person asks for themselves goes through
	// PutEmailChange and is written by ApplyEmailChange once confirmed.
	UpdateUserEmail(ctx context.Context, id int64, email string) error
	// SetUserEmailUnconfirmed marks the address the account already has as
	// one nobody confirmed (a sign-up, an SSO address its provider did not
	// verify).
	SetUserEmailUnconfirmed(ctx context.Context, id int64) error
	// ConfirmUserEmail clears the mark, but only while the account's address
	// is still email: it reports false when the address changed meanwhile, or
	// the account is gone.
	ConfirmUserEmail(ctx context.Context, id int64, email string) (bool, error)
	// The address a person asked for on their own page (migration 00164,
	// auth.EmailToken): one request per account, which replaces the earlier
	// one. ⚠ It also ends with a new password, with the account switched off
	// and with an address somebody else writes: those statements drop it.
	// GetEmailChange is (nil, nil) without one.
	GetEmailChange(ctx context.Context, userID int64) (*model.EmailChange, error)
	ListEmailChanges(ctx context.Context) ([]*model.EmailChange, error)
	PutEmailChange(ctx context.Context, c model.EmailChange) error
	DropEmailChange(ctx context.Context, userID int64) error
	// ApplyEmailChange writes the address of a request that still stands,
	// confirmed, and ends it. false: the request was cancelled or replaced.
	// A unique-constraint error: another account has the address by now.
	ApplyEmailChange(ctx context.Context, c model.EmailChange) (bool, error)
	// AddressHolder is the account that has this address in any spelling
	// (identity.NormalizeAddress), 0 when none has.
	AddressHolder(ctx context.Context, email string) (int64, error)
	// The permanent identities people sign in with (migration 00164;
	// auth.AccountByIdentity). GetUserIdentity is (nil, nil) when nobody is
	// bound to it.
	GetUserIdentity(ctx context.Context, provider string, tenantID int64, subject string) (*model.UserIdentity, error)
	ListUserIdentities(ctx context.Context, userID int64) ([]*model.UserIdentity, error)
	// BindUserIdentity binds an account that has no identity of the provider
	// yet. It never replaces one: false when the account is bound to another
	// identity of the provider, or the identity to another account, also when
	// that happened a moment ago in another request.
	BindUserIdentity(ctx context.Context, i model.UserIdentity) (bool, error)
	// RebindUserIdentity writes the subject and the login address of a bind
	// whose subject is still from. false: it is not any more.
	RebindUserIdentity(ctx context.Context, i model.UserIdentity, from string) (bool, error)
	ClearUserIdentities(ctx context.Context, userID int64) (bool, error)
	// MoveUserIdentities follows an account to another tenant (0: the
	// platform's own) for the providers whose identities are kept per tenant
	// (model.UserIdentity.PerTenant). One the tenant already has an account
	// for is dropped.
	MoveUserIdentities(ctx context.Context, userID, tenantID int64) error
	// FirstAuditRows is, for every account that wrote an audit row of this
	// action, the id of its first one.
	FirstAuditRows(ctx context.Context, action string) (map[int64]int64, error)
	UpdateUserDisplayName(ctx context.Context, id int64, displayName string) error
	// UpdateUserAvatar sets (or clears, with "") the profile picture — a small
	// data: URI or an http(s)/site-relative URL. Validation lives at the API
	// boundary; the store only persists what it is handed.
	UpdateUserAvatar(ctx context.Context, id int64, avatarURL string) error
	UpdateUserLocale(ctx context.Context, id int64, locale, tz string) error
	UpdateUserRole(ctx context.Context, id int64, role string) error
	TouchLastLogin(ctx context.Context, id int64) error
	// DeleteUser removes the account AND, in the same transaction, the public
	// links it opened (`shares.created_by` = the account): download links and
	// file requests (the maintainer, 2026-09-28: "Kapansın"). Every door that deletes
	// an account — an administrator, a tenant deletion, a rolled-back
	// provisioning — goes through here, so none of them can leave a working
	// link behind. It used to keep the rows and clear `created_by` (ON DELETE
	// SET NULL), and a link with no creator is a link nobody answers for.
	//
	// ⚠ An app's own public page (a signer's page — plugin_id > 0 with a
	// page_id, model.Share.IsApp) stays, as it stays when its requester loses
	// sharing (handlers.linkCreatorAllows): the app opened it. Links made
	// before shares recorded a creator have none to match and are untouched.
	DeleteUser(ctx context.Context, id int64) error
	// DeleteUserWithLinks is DeleteUser that also says how many of the
	// account's links were still open (not expired, not revoked) when they
	// went — the number the audit row records. Removed rows of links that had
	// already ended are not counted.
	DeleteUserWithLinks(ctx context.Context, id int64) (closedLinks int64, err error)

	// TOTP / 2FA
	SetTotpPendingSecret(ctx context.Context, id int64, secret string, recoveryCodes []string) error
	ActivateTotp(ctx context.Context, id int64) error
	ClearTotp(ctx context.Context, id int64) error
	// UseTotpRecoveryCode spends one recovery code, given as its digest
	// (sealstore.RecoveryCodeDigest): true when the account has two-factor on
	// and held the code, which is gone afterwards. Of two requests with the
	// same code one gets true. Codes of an enrolment still waiting for its
	// first code (a pending secret) are not accepted.
	UseTotpRecoveryCode(ctx context.Context, id int64, digest string) (bool, error)
	// UseTotpStep spends the authenticator code of one 30-second step: true
	// when the step is later than every one the account used. Of two requests
	// with the same code one gets true. ClearTotp forgets the steps.
	UseTotpStep(ctx context.Context, id int64, step int64) (bool, error)

	// Sessions
	CreateSession(ctx context.Context, userID int64, token string, expiresAt time.Time, ip, ua string) (*model.Session, error)
	GetSessionByToken(ctx context.Context, token string) (*model.Session, error)
	DeleteSession(ctx context.Context, token string) error
	// SetSessionIDToken / GetSessionIDToken keep the IdP's id_token beside an
	// OIDC session, so sign-out can end the IdP's session too (id_token_hint).
	// Get returns "" — never an error — for a session that has none or does
	// not exist: sign-out falls back to local-only and must not fail on it.
	SetSessionIDToken(ctx context.Context, token, idToken string) error
	GetSessionIDToken(ctx context.Context, token string) (string, error)
	DeleteSessionsForUser(ctx context.Context, userID int64, exceptToken string) error
	CountActiveSessions(ctx context.Context) (int64, error)
	DeleteExpiredSessions(ctx context.Context) error

	// API tokens — long-lived bearer credentials for AI / MCP / FilexClient.
	CreateAPIToken(ctx context.Context, t *model.APIToken) (*model.APIToken, error)
	GetAPITokenByHash(ctx context.Context, tokenHash string) (*model.APIToken, error)
	GetAPITokenByID(ctx context.Context, id int64) (*model.APIToken, error)
	ListAPITokens(ctx context.Context) ([]*model.APIToken, error)
	ListAPITokensByUser(ctx context.Context, userID int64) ([]*model.APIToken, error)
	TouchAPIToken(ctx context.Context, id int64) error
	// UpdateAPITokenMeta edits a token's display metadata (label / username
	// allow-list) and its kind ("user" / "app", migration 00030); nil leaves a
	// field unchanged. The credential itself is immutable.
	//
	// Kind is editable because migration 00030 defaults every pre-existing row
	// to "app": a personal token minted before the split needs one admin edit
	// to become a "user" token again.
	UpdateAPITokenMeta(ctx context.Context, id int64, label, usernames, kind *string) error
	// UpdateAPITokenScopes writes a token's whole list. Its only caller
	// changes the levels of the permissions of package tokenperm
	// (`comments:rw`, PATCH .../tokens/{id} {permissions}); the verbs and the
	// `root:` are written back as they were, so they stay immutable.
	UpdateAPITokenScopes(ctx context.Context, id int64, scopes string) error
	DeleteAPIToken(ctx context.Context, id int64) error

	// S3 access keys (migration 00026) — the credential an S3 client signs
	// with. Unlike an API token these hold a RECOVERABLE secret, because SigV4
	// verifies by recomputing an HMAC chain rather than by comparing a hash;
	// internal/secretbox is what keeps that out of a database dump. A key
	// minted from a token INHERITS that token's permissions and never widens
	// them (see model.S3AccessKey).
	CreateS3AccessKey(ctx context.Context, k *model.S3AccessKey) (*model.S3AccessKey, error)
	GetS3AccessKey(ctx context.Context, accessKeyID string) (*model.S3AccessKey, error)
	GetS3AccessKeyByID(ctx context.Context, id int64) (*model.S3AccessKey, error)
	ListS3AccessKeys(ctx context.Context, userID int64) ([]*model.S3AccessKey, error)
	TouchS3AccessKey(ctx context.Context, id int64) error
	SetS3AccessKeyDisabled(ctx context.Context, id int64, disabled bool) error
	DeleteS3AccessKey(ctx context.Context, id, userID int64) error

	// SSH public keys (migration 00027) — how an account reaches the SFTP
	// endpoint without sending a password. The signature is verified by
	// x/crypto/ssh before any of these are called; what the lookup decides is
	// which ACCOUNT the key belongs to, which is why GetSSHPublicKey takes a
	// fingerprint and returns exactly one row.
	CreateSSHPublicKey(ctx context.Context, k *model.SSHPublicKey) (*model.SSHPublicKey, error)
	GetSSHPublicKey(ctx context.Context, fingerprint string) (*model.SSHPublicKey, error)
	GetSSHPublicKeyByID(ctx context.Context, id int64) (*model.SSHPublicKey, error)
	ListSSHPublicKeys(ctx context.Context, userID int64) ([]*model.SSHPublicKey, error)
	TouchSSHPublicKey(ctx context.Context, id int64) error
	SetSSHPublicKeyDisabled(ctx context.Context, id int64, disabled bool) error
	DeleteSSHPublicKey(ctx context.Context, id, userID int64) error

	// NFS exports (migration 00028) — an NFSv3 mount bound to one account by a
	// high-entropy export PATH, because NFSv3 has no authentication filex can
	// use. GetNFSExport takes the sha256 of that path: the server only ever
	// compares, so the plaintext is never stored.
	CreateNFSExport(ctx context.Context, e *model.NFSExport) (*model.NFSExport, error)
	GetNFSExport(ctx context.Context, tokenHash string) (*model.NFSExport, error)
	GetNFSExportByID(ctx context.Context, id int64) (*model.NFSExport, error)
	ListNFSExports(ctx context.Context, userID int64) ([]*model.NFSExport, error)
	TouchNFSExport(ctx context.Context, id int64) error
	SetNFSExportDisabled(ctx context.Context, id int64, disabled bool) error
	DeleteNFSExport(ctx context.Context, id, userID int64) error

	// Uploaders (migration 00136) — a person's upload destinations, each with
	// a key only POST /api/uploads looks up (GetUploaderByKey takes its
	// sha256), and one deletion link per upload. Written once for every engine
	// (UploaderSQL). Get* answer sql.ErrNoRows when there is no such row; the
	// ok of Update/SetKey/Delete is "the account had such an uploader".
	CreateUploader(ctx context.Context, u *model.Uploader) (*model.Uploader, error)
	GetUploader(ctx context.Context, id int64) (*model.Uploader, error)
	GetUploaderByKey(ctx context.Context, keyHash string) (*model.Uploader, error)
	ListUploaders(ctx context.Context, userID int64) ([]*model.Uploader, error)
	UpdateUploader(ctx context.Context, u *model.Uploader) (bool, error)
	SetUploaderKey(ctx context.Context, id, userID int64, keyHash string) (bool, error)
	TouchUploader(ctx context.Context, id int64) error
	DeleteUploader(ctx context.Context, id, userID int64) (bool, error)
	CreateUploadDeletion(ctx context.Context, d *model.UploadDeletion) error
	GetUploadDeletion(ctx context.Context, tokenHash string) (*model.UploadDeletion, error)
	// DeleteUploadDeletion: ok = this call spent the link.
	DeleteUploadDeletion(ctx context.Context, id int64) (bool, error)

	// Imports from another cloud (migration 00156): a person's connections,
	// the folders they import and what became of every file. Written once for
	// every engine (ImportSQL). Get* answer sql.ErrNoRows when there is no
	// such row. ⚠ An ImportSource's Secret and Spent are sealed by the caller.
	SaveImportSource(ctx context.Context, s *model.ImportSource) (*model.ImportSource, error)
	SetImportSecret(ctx context.Context, id int64, sealed string) error
	TouchImportSource(ctx context.Context, id int64) error
	SetImportSpent(ctx context.Context, id int64, sealed string) error
	SetImportKeep(ctx context.Context, id int64, keep bool) error
	GetImportSource(ctx context.Context, id int64) (*model.ImportSource, error)
	ListImportSources(ctx context.Context, userID int64) ([]*model.ImportSource, error)
	StaleImportSources(ctx context.Context, cutoff time.Time) ([]*model.ImportSource, error)
	SpentImportSources(ctx context.Context) ([]*model.ImportSource, error)
	SaveImportJob(ctx context.Context, j *model.ImportJob) (*model.ImportJob, error)
	GetImportJob(ctx context.Context, id int64) (*model.ImportJob, error)
	GetImportJobByOp(ctx context.Context, opID int64) (*model.ImportJob, error)
	ListImportJobs(ctx context.Context, userID int64) ([]*model.ImportJob, error)
	StartImportRun(ctx context.Context, id, opID int64, status string) error
	SetImportCounts(ctx context.Context, id int64, c model.ImportCounts) error
	EndImportRun(ctx context.Context, opID int64, status, errorCode string) error
	DeleteImportJob(ctx context.Context, id, userID int64) (bool, error)
	GetImportFile(ctx context.Context, importID int64, srcPath string) (*model.ImportFile, error)
	GetImportFileAt(ctx context.Context, importID int64, dstPath, srcPath string) (*model.ImportFile, error)
	SaveImportFile(ctx context.Context, f *model.ImportFile) error
	ListImportFiles(ctx context.Context, importID int64, run int, state string, afterID int64, limit int) ([]*model.ImportFile, error)

	// Storage plugins (migration 00029) — the admin's registration of an
	// out-of-process storage driver; see internal/plugin. Runtime state is
	// NOT here (the manager re-derives it by starting the plugin).
	CreatePlugin(ctx context.Context, p *model.Plugin) (*model.Plugin, error)
	GetPlugin(ctx context.Context, id int64) (*model.Plugin, error)
	GetPluginByName(ctx context.Context, name string) (*model.Plugin, error)
	ListPlugins(ctx context.Context) ([]*model.Plugin, error)
	UpdatePlugin(ctx context.Context, p *model.Plugin) error
	DeletePlugin(ctx context.Context, id int64) error

	// App plugins (migration 00042) — in-process WebAssembly plugins; see
	// internal/wasmplugin. The row is the admin's intent + the approved grant;
	// runtime state is derived by loading the module.
	CreateAppPlugin(ctx context.Context, p *model.AppPlugin) (*model.AppPlugin, error)
	GetAppPlugin(ctx context.Context, id int64) (*model.AppPlugin, error)
	GetAppPluginByName(ctx context.Context, name string) (*model.AppPlugin, error)
	ListAppPlugins(ctx context.Context) ([]*model.AppPlugin, error)
	UpdateAppPlugin(ctx context.Context, p *model.AppPlugin) error
	// DeleteAppPlugin removes the row and everything keyed on it (settings,
	// overrides, state, jobs).
	DeleteAppPlugin(ctx context.Context, id int64) error
	// App versions an upgrade replaced (migration 00066), newest first.
	CreateAppPluginVersion(ctx context.Context, v *model.AppPluginVersion) (*model.AppPluginVersion, error)
	ListAppPluginVersions(ctx context.Context, pluginID int64) ([]*model.AppPluginVersion, error)
	DeleteAppPluginVersion(ctx context.Context, id int64) error
	GetAppPluginSettings(ctx context.Context, pluginID int64) (map[string]string, error)
	// PutAppPluginSettings replaces the whole set.
	PutAppPluginSettings(ctx context.Context, pluginID int64, values map[string]string) error
	ListAppPluginOverrides(ctx context.Context, pluginID int64) ([]*model.AppPluginOverride, error)
	// PutAppPluginOverrides replaces the whole set.
	PutAppPluginOverrides(ctx context.Context, pluginID int64, rows []*model.AppPluginOverride) error
	GetAppPluginState(ctx context.Context, pluginID, storageID int64, pathHash, key string) (string, bool, error)
	// SetAppPluginState records one key. rel is the file's storage-relative
	// path, stored beside the hash so a listing can name the file.
	SetAppPluginState(ctx context.Context, pluginID, storageID int64, pathHash, rel, key, value string) error
	DeleteAppPluginState(ctx context.Context, pluginID, storageID int64, pathHash, key string) error
	// The records go where their file goes (task #425; AppStateSQL,
	// app_state_move_sql.go). MoveAppPluginState rewrites every record at
	// `from` and below to the same place under `to` - a rename or a move,
	// to another storage too - after removing the records at `to` and below
	// (what stood there before the move landed). DeleteAppPluginStateUnder
	// removes every record at rel and below: a delete for good, or a purge
	// from the trash (rel is the entry's trash key). AppStateIntoTrash
	// carries them to a trash entry's key: SoftDeleteAndRetag does it for an
	// item with a row, a surface for one without. The rest settles the
	// records an older version left on paths their files had left
	// (wasmplugin.StateSettler, in the background after the start):
	// SettleLegacyAppPluginState is the catalogue's half (the trash entries
	// take theirs, records from before 00048 get their path), and
	// UnplacedAppPluginState / CountUnplacedAppPluginState /
	// DropUnplacedAppPluginState answer and remove, storage by storage, the
	// records where the catalogue has no live row and the storage says
	// nothing stands.
	MoveAppPluginState(ctx context.Context, fromStorageID int64, from string, toStorageID int64, to string) (AppStateMoved, error)
	DeleteAppPluginStateUnder(ctx context.Context, storageID int64, rel string) (int, error)
	AppStateIntoTrash(ctx context.Context, storageID int64, origPath, trashPath string)
	SettleLegacyAppPluginState(ctx context.Context) (AppStateSettled, error)
	AppPluginStateStorages(ctx context.Context) ([]int64, error)
	UnplacedAppPluginState(ctx context.Context, storageID int64, after string, limit int) ([]AppStatePlace, error)
	CountUnplacedAppPluginState(ctx context.Context, storageID int64, after string) (int, error)
	DropUnplacedAppPluginState(ctx context.Context, storageID int64, hashes []string, writtenBefore time.Time) (int, error)
	CreateAppPluginJob(ctx context.Context, j *model.AppPluginJob) error
	GetAppPluginJob(ctx context.Context, id string) (*model.AppPluginJob, error)
	// ListAppPluginJobsByOp returns the jobs behind the given ops rows, keyed
	// by op id — what the ops tray uses to decorate plugin rows.
	ListAppPluginJobsByOp(ctx context.Context, opIDs []int64) (map[int64]*model.AppPluginJob, error)
	UpdateAppPluginJob(ctx context.Context, j *model.AppPluginJob) error
	// SetAppPluginJobOp writes ONLY the ops-row id onto a job.
	//
	// The whole-row update cannot be used for this: submitting the job wakes
	// the worker immediately, a short action can finish before the handler
	// gets its answer back, and writing the handler's copy of the row then
	// erases the status, the message and the outputs the worker just wrote.
	// The symptom is silent and awful — the ops row says "ok" and the
	// message the plugin produced (a public link and its PIN, say) is gone.
	SetAppPluginJobOp(ctx context.Context, jobID string, opID int64) error
	CreateAppPluginSigningKey(ctx context.Context, k *model.AppPluginSigningKey) error
	GetAppPluginSigningKey(ctx context.Context, id string) (*model.AppPluginSigningKey, error)
	// GetAppPluginSigningCA returns the tenant's live CA row, or nil.
	GetAppPluginSigningCA(ctx context.Context, tenantID int64) (*model.AppPluginSigningKey, error)
	// GetAppPluginSealKey returns the live platform seal of one app for one
	// tenant (purpose "platform", not destroyed), or nil.
	GetAppPluginSealKey(ctx context.Context, tenantID, pluginID int64) (*model.AppPluginSigningKey, error)
	RetireAppPluginSigningCA(ctx context.Context, tenantID int64) error
	// ListAppPluginSigningCAs returns every CA a tenant has ever signed
	// with, retired ones included, newest first. Nothing deletes these: a
	// signature made years ago is only verifiable while the certificate
	// that issued it is still here.
	ListAppPluginSigningCAs(ctx context.Context, tenantID int64) ([]*model.AppPluginSigningKey, error)
	// DestroyAppPluginSigningKey empties the sealed key and stamps destroyed_at.
	DestroyAppPluginSigningKey(ctx context.Context, id string) error
	// ListAppPluginStateFiles returns the files this plugin keeps the given
	// state key on — the key joined back to the node rows, so a file that
	// was deleted is simply not in the answer. An empty key lists every key.
	// Rows come in one fixed order (path, storage, key) and offset skips that
	// many of them, so a caller that narrows the rows further (state_list:
	// the person's ACL, a token's root) can read on until it has enough.
	ListAppPluginStateFiles(ctx context.Context, pluginID int64, key string, limit, offset int) ([]*model.AppPluginStateFile, error)
	// ListAppPluginStateKeys returns, per path hash, the "<plugin name>:<key>"
	// pairs kept on those files — what a listing shows so the menu can offer
	// state-aware actions (applies.state). Values are never returned.
	ListAppPluginStateKeys(ctx context.Context, storageID int64, pathHashes []string) (map[string][]string, error)
	// PutAppPluginLock inserts or replaces the lock on (storage, path).
	PutAppPluginLock(ctx context.Context, l *model.AppPluginLock) error
	GetAppPluginLock(ctx context.Context, storageID int64, pathHash string) (*model.AppPluginLock, error)
	// ListAppPluginLocks returns every lock on a storage (0 = all storages),
	// expired ones included; callers filter with Live.
	ListAppPluginLocks(ctx context.Context, storageID int64) ([]*model.AppPluginLock, error)
	DeleteAppPluginLock(ctx context.Context, storageID int64, pathHash string) error
	// DeleteExpiredAppPluginLocks drops locks whose until passed before now.
	DeleteExpiredAppPluginLocks(ctx context.Context, now time.Time) (int64, error)

	// App-plugin schedule (migration 00050) — the hourly wake-up of an app
	// that holds the `schedule` permission, and the work that wake-up asked
	// for. One row per (plugin, key); the empty key is the wake-up itself.
	//
	// PutAppPluginScheduleItem inserts the item or moves the existing one.
	// A row another process is RUNNING is left alone and no error is
	// returned: the running process owns it and will finish it.
	PutAppPluginScheduleItem(ctx context.Context, it *model.AppPluginScheduleItem) error
	// ClaimAppPluginScheduleItem takes the lease on a due row: one
	// conditional UPDATE from due to running, true only for the process
	// whose UPDATE matched. This is what stops two filex processes on one
	// database from running the same item twice.
	ClaimAppPluginScheduleItem(ctx context.Context, pluginID int64, key, owner string, now time.Time) (bool, error)
	// FinishAppPluginScheduleItem ends a claimed row. A non-nil rearmAt puts
	// it back to `due` at that time instead (the wake-up re-arming itself
	// for the next hour); status is then ignored and errMsg becomes the
	// note the row carries until the next wake-up.
	FinishAppPluginScheduleItem(ctx context.Context, pluginID int64, key, status, jobID, errMsg string, rearmAt *time.Time) error
	// DueAppPluginScheduleItems returns rows that are `due` at or before
	// now, oldest first, capped at limit.
	DueAppPluginScheduleItems(ctx context.Context, now time.Time, limit int) ([]*model.AppPluginScheduleItem, error)
	// NextAppPluginScheduleDue is when the earliest `due` row comes due, so
	// the scheduler can sleep exactly that long instead of polling.
	NextAppPluginScheduleDue(ctx context.Context) (*time.Time, error)
	// ListAppPluginScheduleItems returns every row of one app, soonest first.
	ListAppPluginScheduleItems(ctx context.Context, pluginID int64) ([]*model.AppPluginScheduleItem, error)
	// ReapAppPluginScheduleItems drops finished rows older than before.
	ReapAppPluginScheduleItems(ctx context.Context, before time.Time) (int64, error)

	// File grants — per-user/per-folder ACL (RBAC feature, migration 00012).
	ListFileGrantsByStorageUser(ctx context.Context, storageID, userID int64) ([]*model.FileGrant, error)
	ListFileGrantsByStorage(ctx context.Context, storageID int64) ([]*model.FileGrant, error)
	ListAllFileGrants(ctx context.Context) ([]*model.FileGrant, error)
	GetFileGrant(ctx context.Context, id int64) (*model.FileGrant, error)
	CreateFileGrant(ctx context.Context, g *model.FileGrant) (*model.FileGrant, error)
	UpdateFileGrantLevel(ctx context.Context, id int64, level string) error
	DeleteFileGrant(ctx context.Context, id int64) error
	// MoveFileGrants rewrites every grant at src or below, a person's and a
	// group's, to the same place under dst, in one transaction: what a rename
	// or a move inside one storage does (task #403). A grant its holder
	// already had where a moved one lands is replaced and returned.
	// DeleteFileGrantsUnder removes every grant at rel or below and returns
	// them: what a purge does (from the trash, rel is the entry's trash key),
	// and a move to another storage to the source. A delete into the trash
	// carries the grants to the trash key inside SoftDeleteAndRetag;
	// RestoreFileGrants brings them back to where a restore lands;
	// CarryTrashedGrants gives the entries an older version left theirs
	// (once, trash.CarryLegacyGrants). GroupSQL (grant_move_sql.go).
	MoveFileGrants(ctx context.Context, storageID int64, src, dst string) (GrantsMoved, error)
	DeleteFileGrantsUnder(ctx context.Context, storageID int64, rel string) ([]*model.FileGrant, error)
	RestoreFileGrants(ctx context.Context, storageID int64, at, dest string, isDir bool) (GrantsRestored, error)
	CarryTrashedGrants(ctx context.Context) (TrashedGrantsCarried, error)

	// Per-user permissions (migration 00069, see internal/perm). Overrides
	// are keyed by permission name; values are model.PermAllow/PermDeny. The
	// store persists what it is handed — perm.ValidateEffects runs first.
	// GetUserPermissionOverrides returns an empty map (never an error) for a
	// user with no row. SetUserPermissionOverrides with an empty map removes
	// the row. ListUserPermissionOverrides returns every user that has one.
	GetUserPermissionOverrides(ctx context.Context, userID int64) (map[string]string, error)
	SetUserPermissionOverrides(ctx context.Context, userID int64, overrides map[string]string, updatedBy *int64) error
	ListUserPermissionOverrides(ctx context.Context) (map[int64]map[string]string, error)

	// Permission rules (migration 00069). ListPermissionRules is id order —
	// the order perm.Resolve reports "the first rule that denied it" in.
	// GetPermissionRule returns sql.ErrNoRows for an unknown id.
	ListPermissionRules(ctx context.Context) ([]*model.PermissionRule, error)
	GetPermissionRule(ctx context.Context, id int64) (*model.PermissionRule, error)
	CreatePermissionRule(ctx context.Context, r *model.PermissionRule) (*model.PermissionRule, error)
	UpdatePermissionRule(ctx context.Context, r *model.PermissionRule) error
	DeletePermissionRule(ctx context.Context, id int64) error

	// SSO groups from a user's most recent SSO login (migration 00069).
	// SetUserSSOGroups replaces the whole set.
	ListUserSSOGroups(ctx context.Context, userID int64) ([]string, error)
	SetUserSSOGroups(ctx context.Context, userID int64, groups []string) error

	// A person's one custom role (migration 00069). GetUserCustomRole is 0
	// for none; SetUserCustomRole with 0 takes it away. Deleting the role
	// takes it from everyone who held it (ON DELETE CASCADE).
	GetUserCustomRole(ctx context.Context, userID int64) (int64, error)
	SetUserCustomRole(ctx context.Context, userID, roleID int64) error
	ListUserCustomRoles(ctx context.Context) (map[int64]int64, error)

	// Groups (migration 00074, internal/group). One implementation for every
	// engine: db.GroupSQL, embedded in each driver's Store. GetGroup and
	// GetGroupFileGrant return sql.ErrNoRows for an unknown id. Deleting a
	// group takes its memberships and grants along; deleting a role leaves
	// its groups with none (ReassignGroupRole first to move them).
	ListGroups(ctx context.Context) ([]*model.Group, error)
	GetGroup(ctx context.Context, id int64) (*model.Group, error)
	CreateGroup(ctx context.Context, g *model.Group) (*model.Group, error)
	UpdateGroup(ctx context.Context, g *model.Group) error
	DeleteGroup(ctx context.Context, id int64) error
	ReassignGroupRole(ctx context.Context, from, to int64) error
	ListGroupMembers(ctx context.Context, groupID int64) ([]*model.GroupMember, error)
	ListUserGroupMemberships(ctx context.Context, userID int64) ([]*model.GroupMember, error)
	ListAllGroupMembers(ctx context.Context) ([]*model.GroupMember, error)
	AddGroupMember(ctx context.Context, groupID, userID int64) error
	RemoveGroupMember(ctx context.Context, groupID, userID int64) error
	SetUserLinkedGroups(ctx context.Context, userID int64, source string, groupIDs []int64) (added, removed []int64, err error)
	DropForeignMemberships(ctx context.Context, userID, providerID int64) error

	// The built-in level an account had before a group's role moved it
	// (user_group_levels), so leaving the group can put it back.
	GetUserGroupLevel(ctx context.Context, userID int64) (string, bool, error)
	SetUserGroupLevel(ctx context.Context, userID int64, level string) error
	DeleteUserGroupLevel(ctx context.Context, userID int64) error
	// The groups of a person's latest LDAP sign-in (migration 00084), for
	// re-applying a changed LDAP link without waiting for them to sign in.
	ListUserLDAPGroups(ctx context.Context, userID int64) ([]string, error)
	// Where a group directory sync brought in comes from (migration 00084).
	SetGroupDirectory(ctx context.Context, id int64, directoryID, name, state string) error
	SetUserLDAPGroups(ctx context.Context, userID int64, groups []string) error

	// A group's folder grants (group_file_grants). Rows come back as
	// model.FileGrant with GroupID set and UserID zero.
	ListGroupFileGrantsByStorage(ctx context.Context, storageID int64) ([]*model.FileGrant, error)
	ListGroupFileGrantsByStorageUser(ctx context.Context, storageID, userID int64) ([]*model.FileGrant, error)
	ListGroupFileGrantsByGroup(ctx context.Context, groupID int64) ([]*model.FileGrant, error)
	ListAllGroupFileGrants(ctx context.Context) ([]*model.FileGrant, error)
	GetGroupFileGrant(ctx context.Context, id int64) (*model.FileGrant, error)
	CreateGroupFileGrant(ctx context.Context, g *model.FileGrant) (*model.FileGrant, error)
	UpdateGroupFileGrantLevel(ctx context.Context, id int64, level string) error
	DeleteGroupFileGrant(ctx context.Context, id int64) error

	// Shares
	CreateShare(ctx context.Context, share *model.Share) (*model.Share, error)
	GetShareByID(ctx context.Context, id int64) (*model.Share, error)
	GetShareByToken(ctx context.Context, token string) (*model.Share, error)
	ListSharesByNode(ctx context.Context, nodeID int64) ([]*model.Share, error)
	ListAllShares(ctx context.Context, creatorID *int64, activeOnly bool, limit, offset int) ([]*ShareWithMeta, int64, error)
	RevokeShare(ctx context.Context, id int64) error
	IncrementShareDownload(ctx context.Context, id int64) error
	// IncrementShareVisit counts one opening of an app page (00052) — the
	// counter an app page's visit ceiling is measured against. Page views
	// are not downloads (the owner's ruling, 2026-09-21).
	IncrementShareVisit(ctx context.Context, id int64) error
	// ReserveShareDownload claims ONE download against the link's cap and
	// reports whether it got one. This is the cap's only real enforcement
	// point: a check that reads the counter and a serve that bumps it
	// afterwards are two separate steps, and every request that starts inside
	// that gap passes the check (measured on fm.example.com: a 1-download link
	// handed three full files to three overlapping clients). Claim, then serve.
	ReserveShareDownload(ctx context.Context, id int64) (bool, error)
	// ReleaseShareDownload hands a reserved slot back. Used only when the serve
	// fails before a single byte reaches the client, so a storage error does
	// not silently eat one of the downloads the owner granted.
	ReleaseShareDownload(ctx context.Context, id int64) error
	// ClaimShareDownloadNotice takes the one notice a link owes its creator
	// for its first download (migration 00157) and reports whether this call
	// got it: false when the link was not asked to tell, or has told already.
	ClaimShareDownloadNotice(ctx context.Context, id int64) (bool, error)
	// ReserveShareUpload claims n files against a file request's total cap
	// (max_uploads) and reports whether it got them - the same claim as
	// ReserveShareDownload, for the same reason: a handler that read
	// upload_count, wrote the files and only then added to it let every
	// request that started inside that gap through (GHSA-4pc6-66f4-q2x4: a
	// link capped at ONE file took fifteen overlapping uploads). A link with
	// no cap always gets them; its count still moves. Claim, then write.
	ReserveShareUpload(ctx context.Context, id int64, n int) (bool, error)
	// ReleaseShareUpload hands back the claimed files that were never written,
	// so a storage error does not eat the owner's allowance. Never below zero.
	ReleaseShareUpload(ctx context.Context, id int64, n int) error
	DeleteShare(ctx context.Context, id int64) error
	DeleteExpiredShares(ctx context.Context) error
	// ── App-plugin page shares (00046) ──
	//
	// An app plugin's public page is a share carrying plugin_id/page_id plus
	// its own two documents. These are the only writers of those columns after
	// CreateShare, so the ordinary share paths never have to know about them.

	// UpdateShareAppState replaces the plugin's durable record for one link
	// (the share_state host function). Bounded by the caller at 64 KiB.
	UpdateShareAppState(ctx context.Context, id int64, stateJSON string) error
	// UpdateSharePinLock writes the PIN strike counter and the lock deadline.
	// Separate from every other update so a failed guess cannot rewrite the
	// link's expiry, caps or exposed files by riding along in a whole-row save.
	UpdateSharePinLock(ctx context.Context, id int64, fails int, until *time.Time) error
	// ListAppPluginShares returns the links an installed app opened, newest
	// first. pluginID 0 means every app (never the ordinary shares);
	// activeOnly drops the expired and revoked ones.
	ListAppPluginShares(ctx context.Context, pluginID int64, activeOnly bool, limit, offset int) ([]*ShareWithMeta, int64, error)

	// Chunked uploads
	CreateChunkedUpload(ctx context.Context, u *model.ChunkedUpload) error
	GetChunkedUpload(ctx context.Context, id string) (*model.ChunkedUpload, error)
	UpdateChunkedUploadParts(ctx context.Context, id string, parts []model.UploadPart) error
	DeleteChunkedUpload(ctx context.Context, id string) error
	DeleteExpiredChunkedUploads(ctx context.Context) error

	// Staged uploads — the driver-agnostic resumable path (docs/UPLOADS.md).
	// A separate table from chunked_uploads on purpose: see the comment in
	// db/migrations/sqlite/00024_staged_uploads.sql.
	CreateStagedUpload(ctx context.Context, u *model.StagedUpload) error
	GetStagedUpload(ctx context.Context, id string) (*model.StagedUpload, error)
	// GetStagedUploadByNode is the reverse index chunk 5 (read-during-transfer)
	// uses to find the staging directory holding a node's bytes.
	GetStagedUploadByNode(ctx context.Context, nodeID int64) (*model.StagedUpload, error)
	UpdateStagedUploadProgress(ctx context.Context, id string, receivedBytes int64) error
	UpdateStagedUploadState(ctx context.Context, id, state, errMsg string) error
	AttachStagedUploadTarget(ctx context.Context, id string, nodeID, opID int64) error
	// PublishStagedUpload and CancelStagedUpload (quota_breakdown_sql.go) are
	// the two ends of one race, settled by the row: one of them wins it, on
	// whichever instance they run.
	PublishStagedUpload(ctx context.Context, id string, nodeID int64) (bool, error)
	CancelStagedUpload(ctx context.Context, id string) (bool, error)
	ListOpenUploads(ctx context.Context, f model.OpenUploadFilter) ([]*model.OpenUpload, int64, error)
	DeleteStagedUpload(ctx context.Context, id string) error
	ListStagedUploads(ctx context.Context, state string, limit int) ([]*model.StagedUpload, error)
	// ListIdleStagedUploads returns rows whose last activity is older than
	// `before` — the staging sweeper's input.
	ListIdleStagedUploads(ctx context.Context, before time.Time, limit int) ([]*model.StagedUpload, error)
	// SumOpenStagedUploadBytes is the quota RESERVATION: the declared size of
	// every not-yet-committed upload the user owns. Derived rather than stored,
	// so it can never drift from the rows it describes and a row leaving the
	// open set releases its reservation by construction.
	SumOpenStagedUploadBytes(ctx context.Context, userID int64) (int64, error)

	// SetNodeTransferState sets nodes.transfer_state: "staged" while the bytes
	// are in filex's staging area, "stored" once they are on the driver, and
	// "failed" when the transfer to the driver did not succeed.
	SetNodeTransferState(ctx context.Context, nodeID int64, state string) error
	// MoveNodeTransferState and OtherUploadCommitting (transfer_state_sql.go)
	// are what a failed transfer goes by: the row as it is now, and whether
	// another upload to the same file is still on its way.
	MoveNodeTransferState(ctx context.Context, nodeID int64, from, to string) (bool, error)
	OtherUploadCommitting(ctx context.Context, nodeID int64, id string) (bool, error)
	// ListUnstoredNodes pages through every LIVE row whose transfer_state is
	// "staged" or "failed" — bytes a staged upload committed that were never
	// confirmed on the storage — in id order, after afterID. The staged-upload
	// boot pass settles the ones whose bytes did land.
	ListUnstoredNodes(ctx context.Context, afterID int64, limit int) ([]*model.Node, error)

	// Sync runs / conflicts
	CreateSyncRun(ctx context.Context, storageID int64, cursorBefore string) (*model.SyncRun, error)
	FinishSyncRun(ctx context.Context, id int64, cursorAfter string, seen, added, updated, deleted int, status, errMsg string) error
	GetSyncRun(ctx context.Context, id int64) (*model.SyncRun, error)
	GetLastSyncRun(ctx context.Context, storageID int64) (*model.SyncRun, error)
	// GetLastSyncRunByStatus is the most recent FINISHED run of a storage with
	// the given status (sql.ErrNoRows when there is none) — the tombstone
	// guard's baseline is the last run that finished "ok", never one that
	// was cut short with whatever it had counted by then.
	GetLastSyncRunByStatus(ctx context.Context, storageID int64, status string) (*model.SyncRun, error)
	// AbortUnfinishedSyncRuns closes every run with no finished_at as
	// "aborted", with errMsg as its error, and reports how many it closed.
	// Called once when the sync worker starts, before any run of its own: a
	// row still open then belongs to a process that is gone.
	AbortUnfinishedSyncRuns(ctx context.Context, errMsg string) (int64, error)
	ListSyncRuns(ctx context.Context, storageID int64, limit int) ([]*model.SyncRun, error)
	ListSyncRunsAcrossAll(ctx context.Context, storageID int64, status string, limit, offset int) ([]*model.SyncRun, int64, error)
	// SetSyncRunPeakMemory records the most memory the process held while run
	// id walked its storage (migration 00139, task #353; SyncRunMemorySQL).
	SetSyncRunPeakMemory(ctx context.Context, id, bytes int64) error
	// SyncRunPeaks returns the recorded peak of every run in ids that has one.
	SyncRunPeaks(ctx context.Context, ids []int64) (map[int64]int64, error)
	// LastMeasuredSyncRun is the storage's most recent full scan that
	// finished "ok", with its peak memory (sql.ErrNoRows when none): what the
	// storage form's scan-interval advice is measured from.
	LastMeasuredSyncRun(ctx context.Context, storageID int64) (*model.SyncRun, error)
	CreateSyncConflict(ctx context.Context, c *model.SyncConflict) error
	ListUnresolvedConflicts(ctx context.Context) ([]*model.SyncConflict, error)
	ListConflictsByStorage(ctx context.Context, storageID int64, limit int) ([]*model.SyncConflict, error)
	CountSyncConflictsByRun(ctx context.Context, runID int64) (int64, error)
	ResolveConflict(ctx context.Context, id int64, resolution string) error
	CountQueueDepth(ctx context.Context) (int64, error)

	// Audit
	InsertAuditEntry(ctx context.Context, e *model.AuditEntry) error
	ListAuditRecent(ctx context.Context, limit int) ([]*model.AuditEntry, error)
	ListAuditFiltered(ctx context.Context, userID *int64, action string, from, to *time.Time, limit, offset int) ([]*AuditEntryWithUser, int64, error)
	// ListAuditPage is ListAuditFiltered with the tenant in the query: one
	// page of AuditQuery's rows, newest first, and how many rows match.
	ListAuditPage(ctx context.Context, q AuditQuery) ([]*AuditEntryWithUser, int64, error)

	// Settings
	GetSetting(ctx context.Context, key string) (string, error)
	UpsertSetting(ctx context.Context, key, value string) error
	// DeleteSettingsWithPrefix removes every setting whose key starts with
	// prefix — a removed LDAP directory's rows ("auth.ldap-partner.").
	DeleteSettingsWithPrefix(ctx context.Context, prefix string) error
	ListSettings(ctx context.Context) (map[string]string, error)

	// External services
	UpsertExternalService(ctx context.Context, name string, enabled bool, url, secretEnc, optionsJSON string, lastCheck time.Time, lastState string) error
	GetExternalService(ctx context.Context, name string) (*ExternalService, error)
	ListExternalServices(ctx context.Context) ([]*ExternalService, error)
	UpdateExternalServiceState(ctx context.Context, name string, lastCheck time.Time, state string) error

	// Duplicate report — every live file node whose (size, non-empty etag)
	// pair occurs more than once, minSize filtering applied in SQL. Rows come
	// back ordered (size DESC, etag, id) so the handler can group them
	// contiguously. Powers GET /api/admin/duplicates (v0.2 "Bul").
	ListDuplicateNodes(ctx context.Context, minSize int64) ([]DuplicateNode, error)

	// Cross-storage analytics for the dashboard
	SumNodesBytesByStorage(ctx context.Context, storageID int64) (int64, error)
	CountNodesAddedSince(ctx context.Context, storageID int64, since time.Time) (int64, error)
	CountNodesDeletedSince(ctx context.Context, storageID int64, since time.Time) (int64, error)
	CountTotalShares(ctx context.Context) (int64, error)

	// Thumbnails
	GetThumbnail(ctx context.Context, nodeID int64) (*model.Thumbnail, error)
	// GetThumbnails is GetThumbnail for many nodes in batched queries: what a
	// listing asks once instead of once per file. Nodes without a row are
	// absent from the map.
	GetThumbnails(ctx context.Context, ids []int64) (map[int64]*model.Thumbnail, error)
	// ListThumbnailProblems lists the files whose thumbnail failed or was
	// skipped - and those drawn only after an earlier handler failed (a ready
	// row with more than one attempt, 0.50) - most recently attempted first,
	// at most limit of them. nil storageIDs is every storage; an empty slice
	// is none. Trashed files and end-to-end encrypted skips (nothing to
	// repair there) are left out.
	ListThumbnailProblems(ctx context.Context, storageIDs []int64, limit int) ([]*model.ThumbnailProblem, error)
	// ListPreviewCandidates answers, for each folder in parentIDs, the
	// perFolder live FILES directly in it that came in last: newest first by
	// the later of the row's creation (when the file entered the catalogue)
	// and the file's own modification time, then by name. Subfolders are
	// never looked into, and a folder that holds only folders is absent. What
	// a folder's card is drawn from (docs/thumbnails.md, Folder previews).
	// ONE query for a whole listing's folders.
	ListPreviewCandidates(ctx context.Context, storageID int64, parentIDs []int64, perFolder int) (map[int64][]*model.Node, error)
	UpsertThumbnail(ctx context.Context, t *model.Thumbnail) error
	SetThumbnailState(ctx context.Context, nodeID int64, state, errMsg string) error
	// DeleteThumbnail drops the row for one node. The cached JPEG on disk is
	// the pipeline's business (internal/thumb); this is only the catalogue
	// half, and it exists so a purge does not have to wait for the FK cascade
	// to be the only thing that ever removed it.
	DeleteThumbnail(ctx context.Context, nodeID int64) error
	// ExistingNodeIDs reports which of the given ids still have a `nodes` row —
	// TRASHED ROWS INCLUDED, because a trashed file is restorable and must keep
	// its thumbnail. It is the safety interlock of the thumbnail-cache sweeper:
	// a cached file is deleted only when this positively says its node is gone.
	ExistingNodeIDs(ctx context.Context, ids []int64) (map[int64]bool, error)

	// Node versions
	CreateNodeVersion(ctx context.Context, v *model.NodeVersion) (*model.NodeVersion, error)
	ListNodeVersions(ctx context.Context, nodeID int64) ([]*model.NodeVersion, error)
	GetNodeVersion(ctx context.Context, id int64) (*model.NodeVersion, error)
	NextNodeVersionNumber(ctx context.Context, nodeID int64) (int, error)
	DeleteNodeVersion(ctx context.Context, id int64) error
	DeleteOldNodeVersions(ctx context.Context, nodeID int64, keep int) ([]*model.NodeVersion, error)
	// ListNodeIDsWithVersions returns the distinct node ids that have at
	// least one node_versions row — the work list for the daily version
	// retention job (v0.4 "Koru").
	ListNodeIDsWithVersions(ctx context.Context) ([]int64, error)
	// ListNodeIDsWithVersionsOver returns the files with more than n versions.
	ListNodeIDsWithVersionsOver(ctx context.Context, n int) ([]int64, error)

	// The journal of what happened to the files (internal/history, migration
	// 00170). See FileChangeSQL.
	AppendFileChange(ctx context.Context, c *model.FileChange) error
	ListFileChanges(ctx context.Context, storageID, sinceMs, afterID int64, limit int) ([]*model.FileChange, error)
	// ListRuleRunChanges returns what one run of a rule changed.
	ListRuleRunChanges(ctx context.Context, runID int64) ([]*model.FileChange, error)
	PruneFileChanges(ctx context.Context, beforeMs int64, chunk int) (deleted int64, more bool, err error)

	// Rules on files (migration 00190, internal/rules), written once for
	// every engine (RuleSQL). Get* answer sql.ErrNoRows when there is no such
	// row. Times are unix milliseconds.
	CreateFileRule(ctx context.Context, r *model.FileRule) (*model.FileRule, error)
	// UpdateFileRule writes what the owner decides of a rule; false when it
	// is no longer at revision was.
	UpdateFileRule(ctx context.Context, r *model.FileRule, was int) (bool, error)
	GetFileRule(ctx context.Context, id int64) (*model.FileRule, error)
	ListFileRules(ctx context.Context, f model.FileRuleFilter) ([]*model.FileRule, error)
	DeleteFileRule(ctx context.Context, id int64) error
	// DecideFileRule answers a rule that waits for approval, at revision was.
	DecideFileRule(ctx context.Context, r *model.FileRule, was int) (bool, error)
	// PauseFileRule stops a running rule and reports whether this call did.
	PauseFileRule(ctx context.Context, id int64, code string, atMs int64) (bool, error)
	RestartFileRules(ctx context.Context, sinceMs int64) error
	SetFileRuleFolder(ctx context.Context, id int64, folderPath string) error
	SetFileRuleOwner(ctx context.Context, id int64, tenantID *int64, name string) error
	// CountFileRuleRun adds what one run came to and answers how many have
	// failed one after the other.
	CountFileRuleRun(ctx context.Context, id int64, run model.FileRuleRun) (streak int, err error)
	CountFileRulePass(ctx context.Context, id, atMs int64) error
	// ClaimFileRuleDue takes a due time for one server until untilMs.
	ClaimFileRuleDue(ctx context.Context, id, dueMs int64, who string, nowMs, untilMs int64) (bool, error)
	EndFileRuleDue(ctx context.Context, id, dueMs int64, who string, nextMs int64) error

	// AddFileRuleRun opens a run; false when the trigger has one already.
	AddFileRuleRun(ctx context.Context, run *model.FileRuleRun) (bool, error)
	ClaimFileRuleRuns(ctx context.Context, who string, nowMs, untilMs int64, limit int) ([]*model.FileRuleRun, error)
	// SaveFileRuleRun writes a run its server holds, and lets go of it unless
	// keepMs says until when it is still held; false when somebody else has it.
	SaveFileRuleRun(ctx context.Context, run *model.FileRuleRun, who string, keepMs int64) (bool, error)
	// SkipFileRuleRuns ends the runs of a rule that wait for their turn.
	SkipFileRuleRuns(ctx context.Context, ruleID int64, code string, atMs int64) error
	ListFileRuleRuns(ctx context.Context, ruleID, beforeID int64, limit int) ([]*model.FileRuleRun, error)
	CountFileRuleRuns(ctx context.Context, ruleID, sinceMs int64) (int, error)
	OpenFileRuleRuns(ctx context.Context, ruleID int64) (int, error)
	// NextFileRuleRun is when the first open run may go on, 0 for none.
	NextFileRuleRun(ctx context.Context) (int64, error)
	// ListFileRuleNotices are the runs whose owner is still to be told.
	ListFileRuleNotices(ctx context.Context, limit int) ([]*model.FileRuleRun, error)
	// TakeFileRuleNotices marks these as told; how many were still to be.
	TakeFileRuleNotices(ctx context.Context, runIDs []int64) (int64, error)
	PruneFileRuleRuns(ctx context.Context, beforeMs int64) (int64, error)

	// The versions of files deleted or renamed on the storage itself, kept for
	// the protection period (migration 00170, issue #666). KeepNodeVersions
	// moves a file's versions there; run it in one transaction with the
	// row's delete. AttachKeptVersions gives them to the file at that path.
	KeepNodeVersions(ctx context.Context, n *model.Node, droppedAt int64) (int, error)
	AttachKeptVersions(ctx context.Context, storageID int64, pathHash string, nodeID int64) (int, error)
	HasKeptVersions(ctx context.Context, storageID int64) (bool, error)
	ListExpiredKeptVersions(ctx context.Context, droppedBefore, afterID int64, limit int) ([]*model.KeptVersion, error)
	ListKeptVersionsUnder(ctx context.Context, storageID int64, dir string) ([]*model.KeptVersion, error)
	// ListKeptVersionsAt returns those of the files that were at one path.
	ListKeptVersionsAt(ctx context.Context, storageID int64, pathHash string) ([]*model.KeptVersion, error)
	DeleteKeptVersion(ctx context.Context, id int64) (bool, error)

	// Going back to an earlier moment (internal/rewind, migration 00171).
	RewindStore

	// Sync conflicts (admin views)
	ListSyncConflictsByRun(ctx context.Context, runID int64) ([]*model.SyncConflict, error)
	ListSyncConflictsByStorage(ctx context.Context, storageID int64, limit int) ([]*model.SyncConflict, error)

	// Search rebuild
	AllNodesForIndex(ctx context.Context) ([]*model.Node, error)

	// Quota
	TenantUsage(ctx context.Context, userID, storageID int64, includeUnlimited bool) (used, pending, limit int64, err error)
	// QuotaBreakdown is TenantUsage's figure by what it is made of, and
	// VersionUsage the version history no quota counts; providerID 0 is the
	// whole server.
	QuotaBreakdown(ctx context.Context, providerID int64) (*model.QuotaBreakdown, error)
	VersionUsage(ctx context.Context, providerID int64) (*model.VersionUsage, error)
	GetUserUsage(ctx context.Context, userID int64) (used, limit int64, err error)
	IncrementUserUsage(ctx context.Context, userID int64, delta int64) error
	SetUserQuota(ctx context.Context, userID int64, bytes int64) error
	// SetUserEnabled flips the account on/off (migration 00022). A disabled
	// user cannot start a session; nothing they own is touched. It clears the
	// server's disabled reason (migration 00079): the administrator decided.
	SetUserEnabled(ctx context.Context, userID int64, enabled bool) error
	RecomputeUserUsage(ctx context.Context, userID int64) (int64, error)

	// Node owner / attribution (migration 00004 + 00038)
	//
	// owner_id is who PUT THE THING HERE; last_actor_id is who touched it
	// last; external_upload says it arrived through an anonymous drop link.
	// NULL means SYSTEM in both id columns — see model.Node.
	//
	// A CREATE does not use these: internal/quotastore stamps the model and
	// the INSERT carries the values, so a bulk write costs no extra queries.
	// They exist for the mutations that change attribution on a row that
	// already exists (overwrite, move, restore).
	SetNodeOwner(ctx context.Context, nodeID int64, ownerID *int64) error
	GetNodeOwner(ctx context.Context, nodeID int64) (*int64, error)
	SetNodeActor(ctx context.Context, nodeID int64, actorID *int64) error
	SetNodeExternalUpload(ctx context.Context, nodeID int64, external bool) error
	// SetNodeDeletedBy names who put a trashed row in the trash: the row and
	// every trashed row under its path that names nobody yet (a folder's
	// contents, trashed with it). A live row is left alone. Every soft delete
	// clears the name first; internal/quotastore writes it after the delete,
	// from the acting identity.
	SetNodeDeletedBy(ctx context.Context, nodeID int64, by *int64) error
	// GetUserDisplayNames resolves a batch of user ids to the label an Owner
	// column shows. One query for a whole listing page, names only — never
	// full user rows. See the sqlite driver for why.
	GetUserDisplayNames(ctx context.Context, ids []int64) (map[int64]string, error)

	// Trash retention
	//
	// ListTrashedExpired returns up to `limit` soft-deleted nodes whose
	// deleted_at is older than `before`, in id order, strictly after `afterID`
	// (0 starts at the first), narrowed to storageIDs: nil means every
	// storage, and an EMPTY, non-nil slice matches nothing (a scope that
	// reaches no storage must not read as "no restriction"). A sweep passes
	// the last id it saw back in, so every row is met once per run whatever
	// the caller did with it.
	//
	// ⚠ The narrowing is in the SQL on purpose. The purge used to read every
	// storage's rows and skip the foreign ones in Go; a skipped row is never
	// removed, so behind a full batch of somebody else's rows it re-read the
	// same batch forever.
	//
	// ⚠ The cursor is the id, never deleted_at. SQLite keeps CURRENT_TIMESTAMP
	// as `YYYY-MM-DD HH:MM:SS` and the driver writes a time.Time parameter in
	// another spelling, so a timestamp cursor compared unequal to the rows that
	// share its second — and a trash emptied in one burst shares very few
	// seconds between tens of thousands of rows.
	ListTrashedExpired(ctx context.Context, before time.Time, storageIDs []int64, afterID int64, limit int) ([]*model.Node, error)
	// CountTrashedExpired tallies, per storage, the rows ListTrashedExpired
	// walks for the same `before`: how many, and the bytes their files hold
	// (a folder's size is a cached total of its files, so it is not added).
	CountTrashedExpired(ctx context.Context, before time.Time) (map[int64]TrashTally, error)
	// ListTrashed returns soft-deleted nodes (paginated). storage filter optional.
	ListTrashed(ctx context.Context, storageID *int64, limit, offset int) ([]*model.Node, int, error)
	RestoreNode(ctx context.Context, id int64) error
	// RestoreNodeAt restores a soft-deleted node, simultaneously reverting its
	// path/path_hash to the supplied original-path values and re-attaching it
	// to the resolved parent_id (nil = root). Used by trash.Service.Restore
	// to undo the `.filex-trash/` rename.
	RestoreNodeAt(ctx context.Context, id int64, parentID *int64, origPath string) error
	// LookupParentByPath returns the parent_id (nil at root) for a path's
	// parent dir, or an error if the parent dir doesn't exist in the cache.
	LookupParentByPath(ctx context.Context, storageID int64, fullPath string) (*int64, error)

	// Per-user metadata (starred, last_opened). Tags have their own tables
	// since 00055 — see the Tags block below.
	SetUserNodeMeta(ctx context.Context, userID, nodeID int64, key, value string) error
	DeleteUserNodeMeta(ctx context.Context, userID, nodeID int64, key string) error
	GetUserNodeMeta(ctx context.Context, userID, nodeID int64, key string) (string, error)
	ListUserNodeMetaForNode(ctx context.Context, userID, nodeID int64, prefix string) (map[string]string, error)
	// ListNodesByUserMeta is the live nodes the person flagged with key,
	// the newest flagged first, at most limit (capped at UserMetaNodesMax).
	ListNodesByUserMeta(ctx context.Context, userID int64, key string, limit int) ([]*model.Node, error)
	// UserNodeMetaPage is one page of the live nodes the person flagged with
	// key, in the given order, with each one's time and the total (filex
	// 0.54: Recent and Starred page, sort and say when). See UserMetaPageSQL.
	UserNodeMetaPage(ctx context.Context, userID int64, key string, order listorder.Order, limit, offset int) ([]UserMetaEntry, int, error)
	// UserNodeMetaAt returns when the person flagged each of ids with key;
	// unflagged ids are absent (a listing's `starred`, one query per page).
	UserNodeMetaAt(ctx context.Context, userID int64, key string, ids []int64) (map[int64]time.Time, error)

	// Per-user VIEW preferences (00039): how this person left each folder, as
	// one JSON document read whole and written whole. Not per-node and not
	// queried by folder, so it is deliberately not user_node_meta — see
	// db/migrations/sqlite/00039_user_view_prefs.sql. "" = nothing stored yet,
	// which is not an error.
	GetUserViewPrefs(ctx context.Context, userID int64) (string, error)
	SetUserViewPrefs(ctx context.Context, userID int64, doc string) error

	// ── Surface preferences (00047) ──
	//
	// What a person chose about the interface itself — theme, palette,
	// density, language — one JSON document per person PER SURFACE ("web" or
	// "desktop"). Distinct from the view prefs above, which are how each
	// FOLDER was left. "" and "no row" are the same answer and neither is an
	// error: nothing chosen yet is every account's first day.
	GetUserPrefs(ctx context.Context, userID int64, surface string) (string, error)
	SetUserPrefs(ctx context.Context, userID int64, surface, doc string) error
	// ListUserPrefs is every document one person stored, each with when it
	// was last written (0.50: an account's "open with" choices are adopted
	// once from the most recently written surface document).
	ListUserPrefs(ctx context.Context, userID int64) ([]UserPrefsDoc, error)
	// Operator-defined themes (00051): a name plus two `--fe-*` token maps,
	// served to every browser beside the built-in palettes. Instance-wide —
	// the table has no tenant column, which is exactly why the admin routes
	// that write them are behind requireSupertenant.
	//
	// ⚠ ListCustomThemes is on the PUBLIC appearance path (an anonymous
	// visitor's share page resolves the instance default through it), so a row
	// whose token JSON cannot be parsed is DROPPED from the list rather than
	// failing the call: one bad row must not take the login page down with it.
	ListCustomThemes(ctx context.Context) ([]*model.CustomTheme, error)
	GetCustomTheme(ctx context.Context, key string) (*model.CustomTheme, error)
	UpsertCustomTheme(ctx context.Context, t *model.CustomTheme) error
	// DeleteCustomTheme reports whether a row was actually removed, so the
	// handler can answer 404 instead of a cheerful 200 for a key that was
	// never there.
	DeleteCustomTheme(ctx context.Context, key string) (bool, error)

	// ── Tags (00055): personal and team vocabularies + the files they are on ──
	//
	// ⚠ The store does not decide who may SEE a tag. Visibility needs the
	// caller, the tenant scope, the token's `root:` confinement and the ACL,
	// none of which a store knows — handlers/tags.go owns it, and every read
	// below returns rows for that code to judge. What the store does own is
	// the vocabulary boundary: TagQuery (rendered once, by TagQueryWhere) says
	// WHOSE tags a query may even consider.
	//
	// ListTags returns the vocabulary rows a query selects, oldest first.
	ListTags(ctx context.Context, q model.TagQuery) ([]*model.Tag, error)
	// CreateTag inserts a vocabulary row. A UNIQUE violation (a concurrent
	// create of the same name) is returned as an error; the caller re-reads.
	CreateTag(ctx context.Context, t *model.Tag) (*model.Tag, error)
	// ListNodeTags returns EVERY tag on a node, of every owner and tenant —
	// the caller filters to what the person may see.
	ListNodeTags(ctx context.Context, nodeID int64) ([]*model.Tag, error)
	// LinkNodeTags adds and removes tag links on one node in one transaction,
	// and deletes a removed tag that no file carries any more (a tag exists
	// while it is on something, as it always has).
	LinkNodeTags(ctx context.Context, nodeID int64, add, remove []int64) error
	// ListNodesByTagIDs returns live nodes carrying ANY of the tags,
	// newest-first (by node updated_at), capped at limit.
	ListNodesByTagIDs(ctx context.Context, tagIDs []int64, limit int) ([]*model.Node, error)
	// ListTagPlacements returns every (tag, live file) pair for the tags a
	// query selects — what the tag listings judge visibility on, file by file.
	ListTagPlacements(ctx context.Context, q model.TagQuery) ([]model.TagPlacement, error)

	// Notifications (in-app bell + webhook delivery audit)
	InsertNotification(ctx context.Context, n *model.NotificationInput) (int64, error)
	GetNotification(ctx context.Context, id int64) (*model.Notification, error)
	// ListNotifications and UnreadNotificationCount take mutedEvents: the
	// caller's already-resolved per-user mute list (see
	// model.NotificationSettings.MutedList). It is applied IN SQL rather than
	// by filtering the returned page, because a page filtered afterwards comes
	// back short and its total still counts the rows the caller then hides.
	// Nil/empty means "no mute filter", which is what the admin/global view
	// (userID == nil) always passes.
	//
	// hiddenBodies are LIKE patterns a row's `body` must NOT match — the
	// notify service's read-time filter for rows recorded about filex's own
	// directories before those stopped being announced (notify.hiddenBodies).
	// SQL for the same reason as the mute list: the unread badge is a COUNT,
	// and a row the list hides but the count still counts is a badge that says
	// "3" over an empty bell. Nil/empty filters nothing. The rows are not
	// changed or deleted — the filter is on the read, never on the history.
	//
	// broadcasts decides how the read treats rows with no user: which of them
	// a bell takes at all (see notify.Bell), and whose read state they carry.
	// It is in SQL for the same reason as the mute list.
	ListNotifications(ctx context.Context, userID *int64, onlyUnread bool, mutedEvents, hiddenBodies []string, broadcasts model.BroadcastFilter, limit, offset int) ([]*model.Notification, int64, error)
	// MarkNotificationRead and MarkAllNotificationsRead stamp rows ADDRESSED
	// to userID and nothing else: a broadcast is many readers' row, and is
	// marked per reader through MarkBroadcastsRead. nil userID stamps the
	// rows' own column regardless of owner (an instance-wide sweep).
	MarkNotificationRead(ctx context.Context, id int64, userID *int64) error
	MarkAllNotificationsRead(ctx context.Context, userID *int64) error
	// MarkBroadcastsRead records that readerID has read these broadcasts
	// (migration 00056). Ids that are not broadcasts are ignored, and marking
	// one twice is not an error. Whether the reader may see them is the
	// caller's question — the store cannot answer it.
	MarkBroadcastsRead(ctx context.Context, readerID int64, ids []int64) error
	// MarkAllBroadcastsRead moves readerID's "mark all read" point to the
	// newest notification: every broadcast up to it is read for that reader,
	// and nobody else. One write however many broadcasts there are.
	MarkAllBroadcastsRead(ctx context.Context, readerID int64) error
	UnreadNotificationCount(ctx context.Context, userID *int64, mutedEvents, hiddenBodies []string, broadcasts model.BroadcastFilter) (int64, error)
	UpdateWebhookStatus(ctx context.Context, id int64, status, errMsg string) error
	GetNotificationSettings(ctx context.Context, userID int64) (*model.NotificationSettings, error)
	// UpsertNotificationSettings writes a person's preferences. A nil
	// UrgentOverridesRaw keeps the urgent choices already stored (migration
	// 00087), so a client that does not know them cannot wipe them.
	UpsertNotificationSettings(ctx context.Context, s *model.NotificationSettings) error

	// The notification digest (migration 00087, internal/notify digest.go):
	// a person's digest point and open window, and the administrators'
	// defaults. Written once for every engine (digest_sql.go).
	//
	// DigestState answers through (every notification at or below it has
	// been told), due (when the open window ends, nil for none) and found.
	DigestState(ctx context.Context, userID int64) (through int64, due *time.Time, found bool, err error)
	// EnsureDigestState gives userID a digest point when they have none — the
	// newest notification there is, so nothing that came before is ever
	// held — and returns their point either way.
	EnsureDigestState(ctx context.Context, userID int64) (int64, error)
	// SetDigestDue opens userID's window to end at due, or brings an open one
	// forward to it; a window that ends earlier is kept. exact sets it as
	// given (a window found to end later than the one recorded).
	SetDigestDue(ctx context.Context, userID int64, due time.Time, exact bool) error
	// ClearDigestDue closes userID's window when it ended at or before now.
	ClearDigestDue(ctx context.Context, userID int64, now time.Time) error
	// DueDigests lists the people whose window ended at or before now, the
	// longest-waiting first, at most limit of them.
	DueDigests(ctx context.Context, now time.Time, limit int) ([]int64, error)
	// AdvanceDigest moves userID's digest point from `from` to `to` and closes
	// their window, and answers whether it did: false when the point is no
	// longer `from` (somebody else told these rows first). Compare-and-set,
	// so a digest is made once however many servers or requests try.
	AdvanceDigest(ctx context.Context, userID, from, to int64, now time.Time) (bool, error)
	// NewestNotificationID is the highest notification id there is, 0 for none.
	NewestNotificationID(ctx context.Context) (int64, error)
	// OldestQuietOwn is when the oldest of userID's OWN rows above `after` of
	// one of these kinds was made, nil for none: when their next window opened.
	OldestQuietOwn(ctx context.Context, userID, after int64, events []string) (*time.Time, error)
	// MarkOwnNotificationsRead stamps the rows with these ids that are
	// addressed to userID and still unread. Others are left alone.
	MarkOwnNotificationsRead(ctx context.Context, userID int64, ids []int64) error
	// GetDigestPolicy is the defaults of one scope (0: the instance), nil when
	// none were saved.
	GetDigestPolicy(ctx context.Context, scope int64) (*model.DigestPolicy, error)
	// SaveDigestPolicy replaces the defaults of p.Scope.
	SaveDigestPolicy(ctx context.Context, p *model.DigestPolicy) error

	// Web Push (task #191, internal/notify push.go): the devices people
	// receive pushes on, and the instance's VAPID key. Written once for every
	// engine (push_sql.go).
	//
	// SavePushSubscription records a device by its endpoint hash: the same
	// person's again keeps its row and mark, another person's is replaced.
	SavePushSubscription(ctx context.Context, s *model.PushSubscription) (*model.PushSubscription, error)
	// ListPushSubscriptions is one person's devices, oldest first.
	ListPushSubscriptions(ctx context.Context, userID int64) ([]*model.PushSubscription, error)
	// ListPushSubscribers is every person with a device.
	ListPushSubscribers(ctx context.Context) ([]int64, error)
	CountPushSubscriptions(ctx context.Context) (int64, error)
	// DeletePushSubscription and DeletePushSubscriptionByHash remove one of
	// userID's own devices; ok is false for one that is not theirs, exactly
	// as for one that does not exist.
	DeletePushSubscription(ctx context.Context, userID, id int64) (bool, error)
	DeletePushSubscriptionByHash(ctx context.Context, userID int64, hash string) (bool, error)
	// DropPushSubscription removes a device by id, whoever's it is (the push
	// service said it is gone).
	DropPushSubscription(ctx context.Context, id int64) error
	// AdvancePushMark moves a device's mark from `from` to `to` (to > from)
	// and answers whether it did - compare-and-set, so a row is pushed once.
	AdvancePushMark(ctx context.Context, id, from, to int64) (bool, error)
	// RecordPushResult notes a push taken or refused; it answers the
	// refusals in a row after the write.
	RecordPushResult(ctx context.Context, id int64, taken bool) (int, error)
	// GetPushVAPIDKey is the instance's key, nil when none was made.
	GetPushVAPIDKey(ctx context.Context) (*model.PushVAPIDKey, error)
	// CreatePushVAPIDKey stores the first key; it fails when there is one.
	CreatePushVAPIDKey(ctx context.Context, k *model.PushVAPIDKey) error
	// ReplacePushVAPIDKey puts k in place of the key and forgets every
	// device, answering how many (run it in WithTx).
	ReplacePushVAPIDKey(ctx context.Context, k *model.PushVAPIDKey) (int64, error)

	// Webhook targets (webhook v2, migration 00017) — additional POST
	// destinations next to the legacy single global webhook. Update
	// replaces the full mutable row (name/url/secret/events/enabled);
	// partial-PATCH merging happens in the handler.
	CreateWebhookTarget(ctx context.Context, t *model.WebhookTarget) (*model.WebhookTarget, error)
	GetWebhookTarget(ctx context.Context, id int64) (*model.WebhookTarget, error)
	ListWebhookTargets(ctx context.Context) ([]*model.WebhookTarget, error)
	UpdateWebhookTarget(ctx context.Context, t *model.WebhookTarget) error
	DeleteWebhookTarget(ctx context.Context, id int64) error
	// UpdateWebhookTargetDelivery records the outcome of the most recent
	// delivery attempt to one target (migration 00019): the final
	// attempt's HTTP status (0 = no response at all), the aggregated
	// error message ("" on success → stored NULL) and the attempt time.
	UpdateWebhookTargetDelivery(ctx context.Context, id int64, httpStatus int, errMsg string, at time.Time) error

	// Replica rules + failures + report + settings
	ListReplicaRules(ctx context.Context) ([]*model.ReplicaRule, error)
	GetReplicaRule(ctx context.Context, id int64) (*model.ReplicaRule, error)
	CreateReplicaRule(ctx context.Context, in *model.ReplicaRuleInput) (*model.ReplicaRule, error)
	UpdateReplicaRule(ctx context.Context, id int64, in *model.ReplicaRuleInput) (*model.ReplicaRule, error)
	DeleteReplicaRule(ctx context.Context, id int64) error

	// Failures are keyed by (storage, path, op) since migration 00094: a path
	// is relative to its storage, and several storages replicate at once.
	UpsertReplicaFailure(ctx context.Context, storageID int64, path, op, errCode, errMsg string) error
	ResolveReplicaFailure(ctx context.Context, storageID int64, path, op string) error
	ListReplicaFailures(ctx context.Context, onlyUnresolved bool, limit, offset int) ([]*model.ReplicaFailure, int64, error)
	CountUnresolvedReplicaFailures(ctx context.Context) (int64, error)
	CountRecentlyResolvedReplicaFailures(ctx context.Context, since time.Time) (int64, error)

	UpsertReplicaStatusReport(ctx context.Context, total, failed, repaired int64, summaryJSON []byte) error
	GetReplicaStatusReport(ctx context.Context) (*model.ReplicaStatusReport, error)

	GetReplicaSettings(ctx context.Context) (*model.ReplicaSettings, error)
	UpsertReplicaSettings(ctx context.Context, s *model.ReplicaSettings) error

	// Initial copies (migration 00094, internal/replica initial.go, #186): the
	// copy of the files a storage already held when it was linked to a
	// replication target. One row per storage. Written once for every engine
	// (ReplicaInitialCopySQL).
	// GetReplicaInitialCopy answers (nil, nil) when the storage has no row.
	GetReplicaInitialCopy(ctx context.Context, storageID int64) (*model.ReplicaInitialCopy, error)
	ListReplicaInitialCopies(ctx context.Context) ([]*model.ReplicaInitialCopy, error)
	// StartReplicaInitialCopy makes the storage's row a fresh copy to
	// targetID - unless one for that target is already there and restart is
	// false, in which case that row stands. started says which happened; the
	// row returned is the one that stands. now is Unix seconds.
	StartReplicaInitialCopy(ctx context.Context, storageID, targetID, now int64, restart bool) (c *model.ReplicaInitialCopy, started bool, err error)
	// ClaimReplicaInitialCopy takes the row for one slice of work: it succeeds
	// while the copy is not done, is still to targetID and nobody holds an
	// unexpired lease (lease_until < now). until is when the claim lapses.
	ClaimReplicaInitialCopy(ctx context.Context, storageID, targetID int64, owner string, now, until int64) (bool, error)
	// SaveReplicaInitialCopy writes c's progress, phase, cursor and lease
	// (c.LeaseOwner/LeaseUntil; an empty owner releases it) - only while
	// `owner` still holds the row. ok=false: the lease was lost.
	SaveReplicaInitialCopy(ctx context.Context, c *model.ReplicaInitialCopy, owner string) (ok bool, err error)
	DeleteReplicaInitialCopy(ctx context.Context, storageID int64) error

	// Replica links (migration 00095, internal/replica folder.go): the folder
	// each storage writes into on its target. Written once for every engine
	// (ReplicaLinkSQL).
	// GetReplicaLink answers (nil, nil) when the storage has no row.
	GetReplicaLink(ctx context.Context, storageID int64) (*model.ReplicaLink, error)
	ListReplicaLinks(ctx context.Context) ([]*model.ReplicaLink, error)
	// PutReplicaLink creates or replaces the storage's row. A folder another
	// storage on the same target holds is refused by the (target_id,
	// folder_key) unique key.
	PutReplicaLink(ctx context.Context, l *model.ReplicaLink) error
	DeleteReplicaLink(ctx context.Context, storageID int64) error

	/* calisma:d3 comments */
	// Node comments (migration 00020) — flat chronological threads on
	// file/folder nodes. List excludes soft-deleted rows and joins the
	// author display name; hard removal happens via the nodes FK CASCADE
	// plus DeleteNodeCommentsByNode in the trash purge hook.
	CreateNodeComment(ctx context.Context, c *model.NodeComment) (*model.NodeComment, error)
	GetNodeComment(ctx context.Context, id int64) (*model.NodeComment, error)
	ListNodeComments(ctx context.Context, nodeID int64) ([]*model.NodeComment, error)
	SoftDeleteNodeComment(ctx context.Context, id int64) error
	DeleteNodeCommentsByNode(ctx context.Context, nodeID int64) error

	// Drafts (migration 00064, issue #71) — a new document before its first
	// save. The rows are read joined to the draft file's node row: Path, Size,
	// Mime, Mtime and NodeLive come from there. A draft whose node is trashed
	// is kept (a restore brings it back); a draft whose node is purged goes
	// with it (FK CASCADE).
	CreateDraft(ctx context.Context, d *model.Draft) (*model.Draft, error)
	// GetDraftByKey returns the draft with that key whatever its node's state,
	// sql.ErrNoRows when there is none.
	GetDraftByKey(ctx context.Context, key string) (*model.Draft, error)
	// GetDraftByNode returns the draft whose file is that node, live or
	// trashed, sql.ErrNoRows when there is none.
	GetDraftByNode(ctx context.Context, nodeID int64) (*model.Draft, error)
	// ListLiveDrafts returns a person's drafts whose file is live, the most
	// recently made first.
	ListLiveDrafts(ctx context.Context, userID int64) ([]*model.Draft, error)
	// CountLiveDrafts is len(ListLiveDrafts) without reading the rows — the
	// limit check and the navigation panel's badge.
	CountLiveDrafts(ctx context.Context, userID int64) (int, error)
	DeleteDraft(ctx context.Context, id int64) error

	// Personal saved searches, including through Store wrappers.
	SavedSearchStore

	// Recent searches (migration 00090, task #168) - what a person searched
	// for in a search box that keeps its history on the server (the admin
	// panel's), newest first. Written once for every engine (RecentSearchSQL).
	// AddRecentSearch moves the same words to the top and keeps the newest
	// `keep`; DeleteRecentSearch answers ok=false for an id that is not the
	// person's own, exactly as for one that does not exist.
	AddRecentSearch(ctx context.Context, userID int64, surface, query string, keep int) (*model.RecentSearch, error)
	ListRecentSearches(ctx context.Context, userID int64, surface string, limit int) ([]*model.RecentSearch, error)
	DeleteRecentSearch(ctx context.Context, userID, id int64) (bool, error)
	ClearRecentSearches(ctx context.Context, userID int64, surface string) error

	// The AI assistant's conversations (migration 00126, task #269) - one
	// person's, never anybody else's: every call names the person, and an id
	// that is not theirs is answered like one that does not exist. Written
	// once for every engine (AssistantSQL).
	CreateAssistantConversation(ctx context.Context, c *model.AssistantConversation) (*model.AssistantConversation, error)
	// GetAssistantConversation answers nil, nil for a conversation that is
	// not the person's.
	GetAssistantConversation(ctx context.Context, userID, id int64) (*model.AssistantConversation, error)
	ListAssistantConversations(ctx context.Context, userID int64, limit int) ([]*model.AssistantConversation, error)
	// UpdateAssistantConversation is a compare-and-set on the revision the
	// caller read: false, no error, when another writer came first.
	UpdateAssistantConversation(ctx context.Context, c *model.AssistantConversation, from int64) (bool, error)
	DeleteAssistantConversation(ctx context.Context, userID, id int64) (bool, error)
	DeleteAssistantConversations(ctx context.Context, userID int64) error
	// DeleteAssistantConversationsBefore is the retention sweep: every
	// conversation last used before beforeMs (unix milliseconds).
	DeleteAssistantConversationsBefore(ctx context.Context, beforeMs int64) error

	// The AI search index (migration 00159, internal/aisearch): the vectors a
	// model made of files' text, in ordinary tables. Written once for every
	// engine (AISearchSQL). Where a file is and who may see it are read from
	// its node with every search, never from here.
	GetAIDocument(ctx context.Context, nodeID int64) (*model.AIDocument, error)
	ListAIDocuments(ctx context.Context, nodeIDs []int64) (map[int64]*model.AIDocument, error)
	// PutAIDocument replaces everything indexed of one file.
	PutAIDocument(ctx context.Context, d *model.AIDocument, vecs []model.AIVector) error
	DeleteAIDocument(ctx context.Context, nodeID int64) error
	ClearAIDocuments(ctx context.Context) error
	AIIndexStats(ctx context.Context, profile string) (model.AIIndexStats, error)
	// ListAICandidates pages by id through the live files of storageIDs the
	// profile has vectors for; ListAIVectors reads the vectors of files the
	// caller has already judged.
	ListAICandidates(ctx context.Context, profile string, storageIDs []int64, after int64, limit int) ([]*model.Node, error)
	ListAIVectors(ctx context.Context, nodeIDs []int64) ([]*model.AIVector, error)
	// ListLiveFilesAfter pages by id through every live file.
	ListLiveFilesAfter(ctx context.Context, after int64, limit int) ([]*model.Node, error)

	// Plugin install requests (migration 00070, internal/pluginreq) — what an
	// API key leaves instead of installing a plugin, for an administrator to
	// approve or reject. Written once for every engine (PluginRequestSQL).
	CreatePluginRequest(ctx context.Context, r *model.PluginRequest) (*model.PluginRequest, error)
	// GetPluginRequest answers sql.ErrNoRows when there is no such request.
	GetPluginRequest(ctx context.Context, id int64) (*model.PluginRequest, error)
	// ListPluginRequests: one state ("" = all), newest first, at most limit.
	ListPluginRequests(ctx context.Context, status string, limit int) ([]*model.PluginRequest, error)
	// PendingPluginRequestBySource answers sql.ErrNoRows when no request for
	// that source is pending.
	PendingPluginRequestBySource(ctx context.Context, sourceKey string) (*model.PluginRequest, error)
	// UpdatePluginRequest writes the decision fields; with onlyIfPending only
	// while the stored row is still pending (ok = it was written).
	UpdatePluginRequest(ctx context.Context, r *model.PluginRequest, onlyIfPending bool) (bool, error)

	// The app store's state (migration 00081, internal/appstore): the
	// installation's id, the stores an administrator trusted, the paid apps'
	// licenses (the key sealed), the install links already used. Opaque rows,
	// a key and a JSON value; written once for every engine (AppStoreSQL).
	GetAppStoreState(ctx context.Context, key string) (string, bool, error)
	PutAppStoreState(ctx context.Context, key, value string) error
	// DeleteAppStoreState: ok = there was a row.
	DeleteAppStoreState(ctx context.Context, key string) (bool, error)
	// ListAppStoreState: every row whose key starts with prefix.
	ListAppStoreState(ctx context.Context, prefix string) (map[string]string, error)

	// File associations (migration 00077, internal/assoc): the administrator's
	// rule per kind of file and capability, and each app's thumbnail limits.
	// Written once for every engine (FileAssocSQL).
	ListFileAssociations(ctx context.Context) ([]*model.FileAssociation, error)
	PutFileAssociation(ctx context.Context, a *model.FileAssociation) error
	// DeleteFileAssociation: ok = there was a rule.
	DeleteFileAssociation(ctx context.Context, capability, ext string) (bool, error)
	// GetAppThumbLimits answers (nil, nil) when the app has none stored.
	GetAppThumbLimits(ctx context.Context, pluginID int64) (*model.AppThumbLimits, error)
	PutAppThumbLimits(ctx context.Context, l *model.AppThumbLimits) error
	DeleteAppThumbLimits(ctx context.Context, pluginID int64) error
	// ThumbnailGenerators counts the ready thumbnails by who drew them
	// (thumbnails.generator; "" for rows from before 0.50 and placeholder
	// cards). nil storageIDs is every storage; an empty slice is none.
	ThumbnailGenerators(ctx context.Context, storageIDs []int64) (map[string]int64, error)

	// MCP OAuth records are opaque JSON. Secret keys are hashed by the caller.
	// Creation is immutable; reads and single-use takes require expires_at>now.
	CreateMCPOAuthRecord(ctx context.Context, kind, key, payload string, expiresAt int64) error
	GetMCPOAuthRecord(ctx context.Context, kind, key string, now int64) (string, error)
	TakeMCPOAuthRecord(ctx context.Context, kind, key string, now int64) (string, error)

	// The bot check's shared state (migration 00134, internal/captcha): the
	// outage flag and the once-only marks, a key and the unix second it ends.
	// Written once for every engine (CaptchaMarkSQL).
	CaptchaMarkUntil(ctx context.Context, key string) (int64, bool, error)
	// AddCaptchaMark: false when a mark with the key is still live at now.
	AddCaptchaMark(ctx context.Context, key string, expires, now int64) (bool, error)
	PutCaptchaMark(ctx context.Context, key string, expires int64) error
	PruneCaptchaMarks(ctx context.Context, now int64) (int64, error)

	// How folders are drawn (migration 00144, internal/folderlook, GitHub
	// #157): a colour and/or an icon per folder, the team's (owner 0) and each
	// person's own, and the SVG icons people uploaded, by tenant and sha256.
	// Written once for every engine (FolderLookSQL).
	FolderLooksOf(ctx context.Context, nodeIDs []int64, ownerID int64, tenants []int64) ([]model.FolderLookRow, error)
	// PutFolderLook / DeleteFolderLook answer the sha of the uploaded icon the
	// row carried before ("" for none), for DropFolderLookIcon.
	PutFolderLook(ctx context.Context, r model.FolderLookRow) (string, error)
	DeleteFolderLook(ctx context.Context, nodeID, tenantID, ownerID int64) (string, error)
	PutFolderLookIcon(ctx context.Context, tenantID int64, sha string, svg []byte, now int64) error
	FolderLookIcon(ctx context.Context, tenantID int64, sha string) ([]byte, bool, error)
	DropFolderLookIcon(ctx context.Context, tenantID int64, sha string) (bool, error)
	PruneFolderLookIcons(ctx context.Context, before int64) (int64, error)

	// An app's setup record (migration 00138, internal/wasmplugin setup.go):
	// the addresses its routes were given and whether its wizard is done, an
	// opaque JSON document by app name. Written once for every engine
	// (AppSetupSQL). Never the app's own data (internal/appdata).
	GetAppSetup(ctx context.Context, app string) (string, bool, error)
	PutAppSetup(ctx context.Context, app, doc string) error
	DeleteAppSetup(ctx context.Context, app string) error
	ListAppSetups(ctx context.Context) (map[string]string, error)
	// What a tenant has of its own of an installed app (migration 00154,
	// internal/wasmplugin tenant.go): its values of the settings the manifest
	// lets it have, the operator's locks on them, whether the app runs for
	// it. Written once for every engine (AppTenantSQL). Secrets arrive sealed.
	GetAppTenantSettings(ctx context.Context, pluginID, tenantID int64) (map[string]string, error)
	PutAppTenantSettings(ctx context.Context, pluginID, tenantID int64, set map[string]string, drop []string) error
	ListAppTenantSettingKeys(ctx context.Context, pluginID int64) (map[int64][]string, error)
	GetAppSettingLocks(ctx context.Context, pluginID int64) (map[string]bool, error)
	PutAppSettingLocks(ctx context.Context, pluginID int64, keys []string) error
	GetAppTenant(ctx context.Context, pluginID, tenantID int64) (model.AppPluginTenant, error)
	ListAppTenants(ctx context.Context, pluginID int64) ([]model.AppPluginTenant, error)
	ListAppsOfTenant(ctx context.Context, tenantID int64) ([]model.AppPluginTenant, error)
	SetAppTenantBlocked(ctx context.Context, pluginID, tenantID int64, blocked bool) error
	SetAppTenantOff(ctx context.Context, pluginID, tenantID int64, off bool) error
	SetAppTenantSetupDone(ctx context.Context, pluginID, tenantID, at int64) error
	// ResetAppTenantSetups forgets every tenant's finished setup of the app.
	ResetAppTenantSetups(ctx context.Context, pluginID int64) error
	// ListStorageTenantIDs answers every tenant a storage is linked to.
	ListStorageTenantIDs(ctx context.Context, storageID int64) ([]int64, error)
	// AppPluginKept / EraseAppPluginKept: an app's per-file state rows and
	// locks, counted and erased (Reconfigure); the schedule goes with them.
	AppPluginKept(ctx context.Context, pluginID int64) (stateRows, locks int64, err error)
	EraseAppPluginKept(ctx context.Context, pluginID int64) error
	// The templates an administrator replaced (migration 00137,
	// internal/templates): one scope's at a time - tenant 0 is the install's,
	// any other a tenant's provider id. Written once for every engine
	// (TemplateSQL).
	ListTemplates(ctx context.Context, tenantID int64) ([]*model.Template, error)
	// GetTemplate answers (nil, nil) when the scope has not replaced key.
	GetTemplate(ctx context.Context, tenantID int64, key string) (*model.Template, error)
	// PutTemplate: ifRevision > 0 refuses (ErrTemplateChanged) a save over
	// another revision than the one the editor opened.
	PutTemplate(ctx context.Context, t *model.Template, ifRevision int64) (*model.Template, error)
	DeleteTemplate(ctx context.Context, tenantID int64, key string) (bool, error)
	DeleteTenantTemplates(ctx context.Context, tenantID int64) (int64, error)
	NoteTemplateFailure(ctx context.Context, tenantID int64, key string, revision int64, msg string, at time.Time) error

	// Sign-in attempt counters (migration 00072, internal/loginguard): how many
	// wrong attempts an account identifier or an address has made, and until
	// when it is locked. Written once for every engine (LoginThrottleSQL).
	// GetLoginThrottle answers (nil, nil) when nothing was counted.
	GetLoginThrottle(ctx context.Context, scope, subject string) (*model.LoginThrottle, error)
	// SaveLoginThrottle creates or overwrites the counter for (Scope, Subject).
	SaveLoginThrottle(ctx context.Context, t *model.LoginThrottle) error
	// DeleteLoginThrottle removes one counter; ok = there was one.
	DeleteLoginThrottle(ctx context.Context, scope, subject string) (bool, error)
	// ListLoginThrottles: one scope ("" = all), only rows locked at lockedAt
	// when it is non-nil, most recently active first, at most limit.
	ListLoginThrottles(ctx context.Context, scope string, lockedAt *time.Time, limit int) ([]*model.LoginThrottle, error)
	// LoadLoginThrottles returns every counter PruneLoginThrottles(since)
	// would keep (a failure at or after since, or a lock running past it),
	// most recently active first, at most limit (<= 0: no limit). It is how
	// the limiter fills its memory at start.
	LoadLoginThrottles(ctx context.Context, since time.Time, limit int) ([]*model.LoginThrottle, error)
	// PruneLoginThrottles drops counters idle since before; n = rows removed.
	PruneLoginThrottles(ctx context.Context, before time.Time) (int64, error)

	// Office editing sessions (migration 00092, internal/onlyoffice
	// session_base.go, #184): the version of a document each ONLYOFFICE
	// editing session opened, by document key. Written once for every engine
	// (OfficeSessionSQL).
	// GetOfficeSession answers (nil, nil) when there is no row.
	GetOfficeSession(ctx context.Context, key string) (*model.OfficeSession, error)
	// PutOfficeSession creates or overwrites the row for s.DocKey.
	PutOfficeSession(ctx context.Context, s *model.OfficeSession) error
	// AddOfficeSession records s unless an unexpired row for its key is
	// there, and returns the row that stands (the first writer's).
	AddOfficeSession(ctx context.Context, s *model.OfficeSession, now time.Time) (*model.OfficeSession, error)
	// DeleteOfficeSession removes the row for key.
	DeleteOfficeSession(ctx context.Context, key string) error
	// PruneOfficeSessions removes the rows that expired before `before`.
	PruneOfficeSessions(ctx context.Context, before time.Time) (int64, error)

	// Editing together (migration 00107, internal/coedit, #189): see
	// CoEditStore, which internal/coedit asks for by name.
	CoEditStore

	// Who is editing a file (migration 00155, internal/filelock).
	FileLockStore

	// Vault write locks (migration 00096, internal/vaultlock,
	// docs/E2E-VAULT-FORMAT.md → The write lock): one row per tenant and
	// vault id, written by compare-and-set. Written once for every engine
	// (VaultLockSQL).
	// GetVaultLock answers (nil, nil) when the vault has no row.
	GetVaultLock(ctx context.Context, tenantID int64, vaultID string) (*model.VaultLock, error)
	// InsertVaultLock creates a vault's row at rev 1; ok = false when a row
	// was already there.
	InsertVaultLock(ctx context.Context, l *model.VaultLock) (bool, error)
	// UpdateVaultLock writes l over the row while it is still at rev; ok =
	// false when another writer came first.
	UpdateVaultLock(ctx context.Context, l *model.VaultLock, rev int64) (bool, error)
	// GetVaultIdleMinutes answers a person's idle time, 0 when never set.
	GetVaultIdleMinutes(ctx context.Context, userID int64) (int, error)
	// SetVaultIdleMinutes stores it (the caller checks 1 to 10).
	SetVaultIdleMinutes(ctx context.Context, userID int64, minutes int) error

	// Encryption requests (migration 00080, internal/e2epolicy) — what a
	// person leaves where the tenant's policy wants an administrator's
	// approval before a folder or a file is end-to-end encrypted. Written once
	// for every engine (E2ERequestSQL).
	CreateE2ERequest(ctx context.Context, r *model.E2ERequest) (*model.E2ERequest, error)
	// GetE2ERequest answers sql.ErrNoRows when there is no such request.
	GetE2ERequest(ctx context.Context, id int64) (*model.E2ERequest, error)
	// ListE2ERequests: what f matches, newest first — with f.ExpiresBefore,
	// what is due, the longest overdue first — at most 500.
	ListE2ERequests(ctx context.Context, f model.E2ERequestFilter) ([]*model.E2ERequest, error)
	// UpdateE2ERequest writes the state fields; with onlyIfStatus only while
	// the stored row is still in that state (ok = it was written).
	UpdateE2ERequest(ctx context.Context, r *model.E2ERequest, onlyIfStatus string) (bool, error)
	// FindApprovedE2ERequest answers an approval the person may still use
	// (approved, not expired at now), sql.ErrNoRows when there is none.
	FindApprovedE2ERequest(ctx context.Context, userID, storageID int64, path, kind string, now time.Time) (*model.E2ERequest, error)

	// Providers (tenants). See docs/MULTI-TENANCY.md. Inert while multi-tenant
	// mode is off; a single "default" provider always exists (migration 00014).
	CreateProvider(ctx context.Context, p *model.Provider) (*model.Provider, error)
	GetProvider(ctx context.Context, id int64) (*model.Provider, error)
	GetProviderBySlug(ctx context.Context, slug string) (*model.Provider, error)
	// GetProviderByHost resolves a request Host to its tenant; returns nil if no
	// enabled provider claims that host.
	GetProviderByHost(ctx context.Context, host string) (*model.Provider, error)
	// GetProviderByRealm resolves a realm (migration 00073) to its tenant, or
	// nil. The realm is compared normalised (package tenant); "" is nobody's.
	GetProviderByRealm(ctx context.Context, realm string) (*model.Provider, error)
	ListProviders(ctx context.Context) ([]*model.Provider, error)
	// UpdateProvider writes every column EXCEPT realm: a realm is set when the
	// tenant is created (CreateProvider) and never changes (package tenant).
	UpdateProvider(ctx context.Context, p *model.Provider) error
	DeleteProvider(ctx context.Context, id int64) error
	// GetSupertenant returns the single is_supertenant provider, or nil.
	GetSupertenant(ctx context.Context) (*model.Provider, error)

	// Provider ↔ storage links (M:N; 1:1 in the first UI).
	LinkProviderStorage(ctx context.Context, providerID, storageID int64) error
	UnlinkProviderStorage(ctx context.Context, providerID, storageID int64) error
	ListProviderStorageIDs(ctx context.Context, providerID int64) ([]int64, error)
	// GetProviderIDForStorage returns the (first) provider a storage is linked
	// to — used by background workers to derive tenancy from a storage.
	GetProviderIDForStorage(ctx context.Context, storageID int64) (int64, bool, error)

	/* kimlik:e3 cloud */
	// Provider plan metadata (cloud preparation, migration 00021 — see
	// docs/CLOUD.md). The columns are nullable and PASSIVE: only the
	// FILEX_CLOUD signup skeleton reads/writes them; with the flag off
	// (default) nothing touches these methods.
	SetProviderPlan(ctx context.Context, providerID int64, plan, limitsJSON, billingRef string) error
	GetProviderPlan(ctx context.Context, providerID int64) (plan, limitsJSON, billingRef string, err error)

	// Tenant self-service (migration 00076, docs/TENANT-ADMIN.md; TenantAuthSQL,
	// one implementation for every engine).
	//
	// Sign-in provider instances and which tenant signs in through which.
	ListAuthInstances(ctx context.Context) ([]*model.AuthInstance, error)
	GetAuthInstance(ctx context.Context, id int64) (*model.AuthInstance, error)
	GetAuthInstanceBySlug(ctx context.Context, slug string) (*model.AuthInstance, error)
	CreateAuthInstance(ctx context.Context, a *model.AuthInstance) (*model.AuthInstance, error)
	// UpdateAuthInstance writes label, enabled, legacy, configuration and
	// promoted scopes; never the slug, driver, origin or owner.
	UpdateAuthInstance(ctx context.Context, a *model.AuthInstance) error
	DeleteAuthInstance(ctx context.Context, id int64) error
	ListAuthBindings(ctx context.Context) ([]*model.AuthBinding, error)
	BindAuthInstance(ctx context.Context, providerID, instanceID int64, source string) error
	UnbindAuthInstance(ctx context.Context, providerID, instanceID int64) error
	// SetProviderAllowInsecureAuth is the operator's per-tenant switch;
	// UpdateProvider never writes the column.
	SetProviderAllowInsecureAuth(ctx context.Context, providerID int64, allow bool) error
	// SetProviderAllowedEmailDomains writes the email domains a tenant accepts
	// (model.Provider.AllowedEmailDomains), already normalised; none = every
	// address. UpdateProvider never writes the column.
	SetProviderAllowedEmailDomains(ctx context.Context, providerID int64, domains []string) error

	// A tenant's own domains (one tenant per domain).
	ListProviderDomains(ctx context.Context, providerID int64) ([]*model.ProviderDomain, error)
	GetProviderDomain(ctx context.Context, domain string) (*model.ProviderDomain, error)
	GetProviderDomainByID(ctx context.Context, id int64) (*model.ProviderDomain, error)
	CreateProviderDomain(ctx context.Context, d *model.ProviderDomain) (*model.ProviderDomain, error)
	SetProviderDomainStatus(ctx context.Context, id int64, status string, why model.DomainCheck, checkedAt time.Time) error
	SetProviderDomainCert(ctx context.Context, id int64, certPEM, keySealed string, notAfter *time.Time) error
	DeleteProviderDomain(ctx context.Context, id int64) error
	ProviderIDByActiveDomain(ctx context.Context, domain string) (int64, error)

	// Who may encrypt in a tenant (migration 00080, internal/e2epolicy): the
	// platform's ceiling and the tenant's policy. Dedicated accessors, like
	// the plan's, so the provider CRUD SQL stays as it was and no caller that
	// builds a model.Provider (the admin API, the cloud signup) can switch a
	// tenant's encryption off by leaving two new fields at their zero values.
	// GetProviderE2E answers sql.ErrNoRows for no such provider;
	// SetProviderE2E refuses a policy that is not one of the four.
	//
	// SetProviderE2E writes both columns: the whole-row setter tests and
	// fixtures use. The handlers change one column with the single-column
	// setters below.
	GetProviderE2E(ctx context.Context, providerID int64) (model.ProviderE2E, error)
	SetProviderE2E(ctx context.Context, providerID int64, e model.ProviderE2E) error

	// SetProviderE2EPolicy writes the tenant's policy alone, refusing one that
	// is not one of the four as SetProviderE2E does; SetProviderE2EAllowed
	// writes the platform's ceiling alone. With several filex instances on one
	// database, a tenant administrator's policy change and the operator's
	// ceiling change can land between each other's read and write, and a
	// statement that names only its own column is what keeps the other's.
	//
	// Like SetProviderE2E, both answer nil for a provider id that does not
	// exist, and neither reads RowsAffected to tell: MySQL reports CHANGED
	// rows, so writing the value already stored counts 0 there. Callers look
	// the tenant up first.
	SetProviderE2EPolicy(ctx context.Context, providerID int64, policy string) error
	SetProviderE2EAllowed(ctx context.Context, providerID int64, allowed bool) error
}

// CoEditStore is the editing-together half of Store (migration 00107,
// internal/coedit, #189): the relay asks for exactly this, beside WithTx,
// so the method set is written once.
type CoEditStore interface {
	// The relay's sessions, members, sealed log and blob rows. A session
	// moves by compare-and-set on rev. Written once for every engine
	// (CoEditSQL).
	// GetCoEditSession / GetCoEditSessionByDoc answer (nil, nil) for none.
	GetCoEditSession(ctx context.Context, sid string) (*model.CoEditSession, error)
	GetCoEditSessionByDoc(ctx context.Context, docKey string) (*model.CoEditSession, error)
	// InsertCoEditSession creates a session at rev 1; ok = false when the
	// file already has one.
	InsertCoEditSession(ctx context.Context, s *model.CoEditSession) (bool, error)
	// UpdateCoEditSession writes s while the row is still at rev; ok = false
	// when another writer came first.
	UpdateCoEditSession(ctx context.Context, s *model.CoEditSession, rev int64) (bool, error)
	// DeleteCoEditSession removes a session, its members, log and blob rows.
	DeleteCoEditSession(ctx context.Context, sid string) error
	// ListIdleCoEditSessions: sessions nobody is in, least recently active first.
	ListIdleCoEditSessions(ctx context.Context, limit int) ([]*model.CoEditSession, error)
	// ListCoEditSessionsIn: every session on a storage.
	ListCoEditSessionsIn(ctx context.Context, storageID int64) ([]*model.CoEditSession, error)
	ListCoEditMembers(ctx context.Context, sid string) ([]*model.CoEditMember, error)
	GetCoEditMember(ctx context.Context, sid, client string) (*model.CoEditMember, error)
	InsertCoEditMember(ctx context.Context, m *model.CoEditMember) error
	SetCoEditMemberCounter(ctx context.Context, sid, client string, ctr int64) error
	// TouchCoEditMember: ok = false when the member is not in the session.
	TouchCoEditMember(ctx context.Context, sid, client string, seenMs int64) (bool, error)
	DeleteCoEditMember(ctx context.Context, sid, client string) (bool, error)
	// ListStaleCoEditMembers: members last seen before beforeMs, any session.
	ListStaleCoEditMembers(ctx context.Context, beforeMs int64, limit int) ([]*model.CoEditMember, error)
	InsertCoEditEntry(ctx context.Context, e *model.CoEditEntry) error
	// ListCoEditEntries: up to limit entries after `after`, in order.
	ListCoEditEntries(ctx context.Context, sid string, after int64, limit int) ([]*model.CoEditEntry, error)
	// InsertCoEditBlob: ok = false when the name is taken.
	InsertCoEditBlob(ctx context.Context, b *model.CoEditBlob) (bool, error)
	GetCoEditBlob(ctx context.Context, sid, name string) (*model.CoEditBlob, error)
	// PutCoEditCursor writes a member's latest sealed cursor over its row
	// (migration 00109); ListCoEditCursors: a session's rows written after
	// sinceMs (Unix ms).
	PutCoEditCursor(ctx context.Context, c *model.CoEditCursor) error
	ListCoEditCursors(ctx context.Context, sid string, sinceMs int64) ([]*model.CoEditCursor, error)
}

// TrashTally is one storage's share of the trash a purge sweep will walk.
type TrashTally struct {
	Count int
	Bytes int64
}

// ExternalService is the DB row representation. Lives in the db package so
// model can stay pure-domain.
type ExternalService struct {
	Name        string
	Enabled     bool
	URL         string
	SecretEnc   string
	OptionsJSON string
	LastCheck   *time.Time
	LastState   string
}

// ShareWithMeta is the admin-list row that joins shares + creator email +
// node path + storage name so the admin UI doesn't have to issue N
// follow-up queries.
type ShareWithMeta struct {
	Share        *model.Share `json:"share"`
	CreatorEmail string       `json:"creator_email,omitempty"`
	// CreatorName is the creator as every screen names a person
	// (model.PersonLabel), filled by the admin handler — never by the store.
	CreatorName string `json:"creator_name,omitempty"`
	NodePath    string `json:"node_path,omitempty"`
	StorageName string `json:"storage_name,omitempty"`
	// PluginName names the app that opened this link, when one did (00046).
	// Empty for an ordinary share. It is joined in rather than derived by the
	// caller so the admin Shares table can carry a "plugin / page" column
	// without a lookup per row.
	PluginName string `json:"plugin_name,omitempty"`
	// URL is the canonical public link (`<origin>/s/<token>`), filled by the
	// admin handler from the configured public origin — never by the store.
	// The admin Shares page used to build it from the browser's address, so an
	// operator signed in on localhost copied a localhost link (issue #32).
	URL string `json:"url,omitempty"`
	// App says what an app's link IS (its page's declared purpose), filled
	// by the handlers from the app's manifest — never by the store. Nil for
	// an ordinary share and for a page that declares no purpose.
	App *AppLink `json:"app,omitempty"`
}

// AppLink is what a list of links needs to show an app's link for what it
// is (wire.PagePurpose): the owner's decision of 2026-09-21 — a signing link
// in My shares is marked as a signing request, opens the request's page in
// the app, and its revoke says that it cancels the request.
type AppLink struct {
	Plugin string `json:"plugin"`
	Page   string `json:"page"`
	// Label names the kind of link ({lang: …}): "Signing request".
	Label map[string]string `json:"label"`
	// Revoke is what revoking it does ({lang: …}); empty when the page says
	// nothing, and the list then asks its ordinary question.
	Revoke map[string]string `json:"revoke,omitempty"`
	// View / Section: where in the app the row opens (`/app/<plugin>/<view>
	// ?section=`). Empty View when the app has no home page to open.
	View    string `json:"view,omitempty"`
	Section string `json:"section,omitempty"`
}

// AuditQuery is one page of the Audit log (Store.ListAuditPage).
type AuditQuery struct {
	UserID *int64
	// Action is an exact action, or resource prefixes (AuditActionPrefixes).
	Action   string
	From, To *time.Time
	// TenantID confines the page to the rows of one tenant
	// (audit_log.tenant_id): a tenant administrator's view. nil reads every
	// row - the platform operator, or an install without tenants.
	//
	// ⚠⚠ In the query, never after it: a page read first and filtered in Go
	// came back short or empty and its total counted the page, not the log
	// (GitHub #191).
	TenantID      *int64
	Limit, Offset int
}

// AuditEntryWithUser is an audit row joined with the user.email column
// for nicer admin UI rendering.
type AuditEntryWithUser struct {
	Entry     *model.AuditEntry `json:"entry"`
	UserEmail string            `json:"user_email,omitempty"`
	// TargetName is the thing the row is about, in words (a user's e-mail,
	// a storage's name, a file's path) — filled by the audit handler, not
	// by the query (handlers/audit_targets.go).
	TargetName string `json:"target_name,omitempty"`
	// UserName is who acted, as every screen names a person
	// (model.PersonLabel), filled by the audit handler — never by the store.
	UserName string `json:"user_name,omitempty"`
	// Label is the action in words and TargetLabel the thing it is about,
	// in the reader's language (handlers/audit_label.go) — filled by the
	// audit handler, never by the store.
	Label       string `json:"label,omitempty"`
	TargetLabel string `json:"target_label,omitempty"`
}

// AuditActionPrefixes reads ListAuditFiltered's action filter: a value ending
// in "." ("user.") asks for every action of that resource, and a comma-
// separated list of them ("app_plugin.,app-plugins.") for every action of
// any of them — one resource can be written under two spellings (a handler's
// own row and the admin route's generic one). The answer is one LIKE pattern
// per prefix, with `\` as the escape character, so the underscore in
// "auth_provider." is a literal underscore. ok=false means an exact action
// (or no filter at all).
//
// ⚠ The Audit page's action filter was a free-text box matched EXACTLY against
// wire names ("user.create"): a person typing what the page shows them
// ("Kullanıcı") found nothing. The page now offers the resources by name and
// sends their prefixes.
func AuditActionPrefixes(action string) ([]string, bool) {
	if len(action) < 2 || action[len(action)-1] != '.' {
		return nil, false
	}
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	var out []string
	for _, p := range strings.Split(action, ",") {
		p = strings.TrimSpace(p)
		if len(p) < 2 || p[len(p)-1] != '.' {
			return nil, false
		}
		out = append(out, r.Replace(p)+"%")
	}
	return out, true
}

// DuplicateNode is one row of the duplicate-file report query — a slim
// projection of nodes (no timestamps/sync state) since the report only
// needs identity + grouping fields.
type DuplicateNode struct {
	ID        int64
	StorageID int64
	Path      string
	Name      string
	Size      int64
	Etag      string
}
