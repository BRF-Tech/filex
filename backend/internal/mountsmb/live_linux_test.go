package mountsmb

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/brf-tech/filex/backend/internal/osmount"
)

func liveClient(ctx context.Context, s osmount.SMB) (*osmount.Mounted, error) {
	home, err := os.MkdirTemp("", "filex-smb-")
	if err != nil {
		return nil, err
	}
	account, dir := filepath.Join(home, "account"), filepath.Join(home, "drive")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(account, fmt.Appendf(nil, "username=%s\npassword=%s\n", s.Username, s.Password), 0o600); err != nil {
		return nil, err
	}
	out, err := exec.CommandContext(ctx, "mount", "-t", "cifs", "//127.0.0.1/"+s.Share, dir,
		"-o", fmt.Sprintf("port=%d,credentials=%s,iocharset=utf8,vers=3.1.1,sign", s.Port, account)).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, out)
	}
	return &osmount.Mounted{Where: dir, Path: dir, Attached: func() bool { return true }, Unmount: func() error {
		out, err := exec.Command("umount", dir).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return os.RemoveAll(home)
	}}, nil
}
