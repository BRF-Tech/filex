package e2eview

import (
	"context"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/localname"
)

// names is how one folder keeps the names in it. Every path that goes to the
// server passes through it, and so does every listing that comes from it; the
// rest of the package knows the paths programs use and nothing else.
//
// root is where the folder is now. Its own name is never encrypted, so it is
// the same path on both sides. p is what programs call something in the folder.
type names interface {
	// stored is where p is on the server, or where a new file called p would
	// be. A folder on the way that is not there is a 404.
	stored(ctx context.Context, root, p cliclient.RemotePath) (cliclient.RemotePath, error)
	// target is stored for a file about to be written, with what has to lie
	// beside it first.
	target(ctx context.Context, root, p cliclient.RemotePath) (cliclient.RemotePath, error)
	// mkdir makes the folder p.
	mkdir(ctx context.Context, root, p cliclient.RemotePath) ([]byte, error)
	// move is where src has to go on the server to be called dst, ready to be
	// moved or copied there. dst may be a folder src goes into: now is then the
	// path in it, else dst.
	move(ctx context.Context, root, src, dst cliclient.RemotePath) (to, now cliclient.RemotePath, err error)
	// shown is a listing of dir under the names programs see, without what is
	// not theirs to see. whole says that files is all there is in dir. It may
	// change files.
	shown(ctx context.Context, root, dir cliclient.RemotePath, files []cliclient.ListEntry, whole bool) ([]cliclient.ListEntry, error)
	// same reports whether two names are one in this folder.
	same(a, b string) bool
	// changed drops what is remembered of what is in these folders of the
	// server, or in all of them.
	changed(in ...cliclient.RemotePath)
	// kept is what a file called name is called on this computer's disk when it
	// lies there next to the folder's key file.
	kept(name string) (keptName, error)
}

// keptName is a file's name on this computer's disk and, for one that is too
// long, the file that holds its full one.
type keptName struct{ name, sidecar, content string }

// plainNames is level 1: a name is what it is.
type plainNames struct {
	srv  Server
	goos string
}

func (plainNames) stored(_ context.Context, _, p cliclient.RemotePath) (cliclient.RemotePath, error) {
	return p, nil
}

func (plainNames) target(_ context.Context, _, p cliclient.RemotePath) (cliclient.RemotePath, error) {
	return p, nil
}

func (n plainNames) mkdir(ctx context.Context, _, p cliclient.RemotePath) ([]byte, error) {
	return n.srv.Mkdir(ctx, p.String())
}

func (plainNames) move(_ context.Context, _, _, dst cliclient.RemotePath) (to, now cliclient.RemotePath, err error) {
	return dst, dst, nil
}

func (plainNames) shown(_ context.Context, _, _ cliclient.RemotePath, files []cliclient.ListEntry, _ bool) ([]cliclient.ListEntry, error) {
	return files, nil
}

func (plainNames) same(a, b string) bool { return a == b }

func (plainNames) changed(...cliclient.RemotePath) {}

func (n plainNames) kept(name string) (keptName, error) {
	return keptName{name: localname.Alias(name, n.goos)}, nil
}
