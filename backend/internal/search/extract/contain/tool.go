package contain

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// Tool runs an external program over a file filex prepared (task #221:
// Poppler's pdftoppm and Tesseract read the pages of a scanned PDF) with the
// limits an extraction process has. Such a program parses a document nobody
// vetted, so it must never be a plain child of the server:
//
//   - On Linux it is the first process the kernel's OOM killer takes, in the
//     machine and in the container: should its memory outrun the watch, the
//     program goes, not filex.
//   - On Linux its resident memory is read every watchEvery, and it is killed
//     once that passes ceiling (0: no ceiling). The error is then ErrStopped.
//   - ctx ends it: the caller gives the deadline.
//   - It gets the environment a document tool needs, not the server's: no
//     database address, no secret reaches a program that reads untrusted
//     bytes.
//
// stdout takes what the program prints; the caller caps it. The error of a
// program that failed carries the first bytes of its stderr, for the log only.
func Tool(ctx context.Context, ceiling uint64, stdout io.Writer, bin string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = toolEnv(os.Environ())
	cmd.Stdout = stdout
	stderr := &capped{max: 512}
	cmd.Stderr = stderr
	cmd.WaitDelay = waitDelay
	if err := cmd.Start(); err != nil {
		return err
	}
	offerProcessToOOMKiller(cmd.Process.Pid)
	var over atomic.Bool
	stop := make(chan struct{})
	if ceiling > 0 {
		go watchProcess(cmd.Process, ceiling, stop, &over)
	}
	err := cmd.Wait()
	close(stop)
	switch {
	case over.Load():
		return fmt.Errorf("%w: %s over its memory ceiling of %d MB", ErrStopped, filepath.Base(bin), ceiling>>20)
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == -1 {
		return fmt.Errorf("%w: %s ended by the system (%s)", ErrStopped, filepath.Base(bin), exit.String())
	}
	return fmt.Errorf("%s: %w: %s", filepath.Base(bin), err, strings.TrimSpace(stderr.buf.String()))
}

// toolEnvKeep is what a document tool may see of the server's environment:
// where programs and their data are, the locale, the temporary directory.
var toolEnvKeep = []string{
	"PATH=", "Path=", "PATHEXT=", "HOME=", "USER=", "LANG=", "LC_", "TMPDIR=", "TMP=", "TEMP=",
	"TESSDATA_PREFIX=", "FONTCONFIG_", "XDG_", "SYSTEMROOT=", "SystemRoot=", "WINDIR=",
}

// toolEnv keeps the entries of env a document tool needs and holds Tesseract
// to one thread: a page at a time is the whole job, and OpenMP's threads would
// each take memory and a core.
func toolEnv(env []string) []string {
	out := make([]string, 0, 16)
	for _, kv := range env {
		for _, keep := range toolEnvKeep {
			if strings.HasPrefix(kv, keep) {
				out = append(out, kv)
				break
			}
		}
	}
	return append(out, "OMP_THREAD_LIMIT=1")
}
