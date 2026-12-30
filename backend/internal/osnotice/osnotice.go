// Package osnotice shows a notification on the person's desktop from a program
// that has no window of its own. It is best effort: a computer without a
// desktop shows nothing, and the caller says the same in its terminal.
package osnotice

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Show does not wait for the person. The notice outlives this program.
func Show(title, text string) {
	args, env := command(title, text)
	if len(args) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = append(os.Environ(), env...)
	if cmd.Start() != nil {
		cancel()
		return
	}
	go func() {
		defer cancel()
		_ = cmd.Wait()
	}()
}

// plain is s as text where the notification takes markup.
var plain = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
