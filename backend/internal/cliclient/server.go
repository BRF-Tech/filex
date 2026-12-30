package cliclient

import "context"

// Server is the part of a filex server a file system uses. A Client is one,
// and so is a view of one that shows its encrypted folders in the clear
// (internal/e2eview): `filex mount` does not know which it was given.
type Server interface {
	List(ctx context.Context, remote string) (*ListResult, error)
	ListStats(ctx context.Context, remote string) ([]*Stat, error)
	StatPath(ctx context.Context, remote string) (*Stat, error)
	Version(ctx context.Context, remote string) (FileVersion, error)
	ReadRangeOf(ctx context.Context, remote string, off, length int64, of FileVersion) ([]byte, error)
	UploadTo(ctx context.Context, localPath string, destDir RemotePath, name, expect string) ([]byte, error)
	Mkdir(ctx context.Context, remote string) ([]byte, error)
	Remove(ctx context.Context, remote string) ([]byte, error)
	RestoreTrash(ctx context.Context, id int64) ([]byte, error)
	MoveIf(ctx context.Context, src, dst, expect string) (*Transfer, error)
	Copy(ctx context.Context, src, dst string) (*Transfer, error)
	Space(ctx context.Context, remote string) (*Space, error)
	TakeFileLock(ctx context.Context, remote, label, device string) (*FileLock, error)
	FileLockOn(ctx context.Context, remote string) (*FileLockHolder, error)
	RenewFileLocks(ctx context.Context, tokens []string) ([]FileLockRenewal, error)
	ReleaseFileLocks(ctx context.Context, tokens []string) error
	ConflictKept(ctx context.Context, remote, name string, theirsIsCopy bool)
	Changes(ctx context.Context, remote, since string) (cursor string, changed bool, err error)
	// Watch is the server's change stream, for the caller to give its roots
	// (SetRoots) and to run.
	Watch(onChange func(TreeChange), onConnected func()) *ChangeStream
}

var _ Server = (*Client)(nil)

// Watch is a ChangeStream of this server.
func (c *Client) Watch(onChange func(TreeChange), onConnected func()) *ChangeStream {
	return &ChangeStream{Client: c, OnChange: onChange, OnConnected: onConnected}
}
