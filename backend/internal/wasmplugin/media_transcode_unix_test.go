//go:build unix

package wasmplugin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── A transcode, with a shell script in ffmpeg's place (task #385) ─────
//
// The script records its arguments, its directory and its environment, says
// its pid, and then does what the test's mode file says: ok (two fragments
// and exit 0), fail (its arguments on stderr, exit 3), hang (a first
// fragment, then sleep in the same process - only killing its group ends it)
// or killed (a first fragment, then SIGKILL to itself, as the kernel's
// out-of-memory killer ends it).

type fakeFFmpeg struct {
	dir  string
	path string
}

func newFakeFFmpeg(t *testing.T) *fakeFFmpeg {
	t.Helper()
	dir := t.TempDir()
	ff := &fakeFFmpeg{dir: dir, path: filepath.Join(dir, "ffmpeg")}
	script := "#!/bin/sh\n" +
		": > '" + dir + "/args'\n" +
		"for a in \"$@\"; do printf '%s\\n' \"$a\" >> '" + dir + "/args'; done\n" +
		"pwd > '" + dir + "/cwd'\n" +
		"env > '" + dir + "/env'\n" +
		"echo $$ > '" + dir + "/pid'\n" +
		"case \"$(cat '" + dir + "/mode')\" in\n" +
		"ok) printf 'FRAGMENT-ONE'; printf 'FRAGMENT-TWO'; exit 0 ;;\n" +
		"fail) echo \"$@\" >&2; exit 3 ;;\n" +
		"hang) printf 'HEAD'; exec sleep 60 ;;\n" +
		"killed) printf 'HEAD'; kill -9 $$ ;;\n" +
		"esac\n"
	require.NoError(t, os.WriteFile(ff.path, []byte(script), 0o755))
	ff.mode(t, "ok")
	t.Cleanup(enginebin.SetForTest(map[string]string{"ffmpeg": ff.path}))
	return ff
}

func (ff *fakeFFmpeg) mode(t *testing.T, m string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(ff.dir, "mode"), []byte(m), 0o644))
}

func (ff *fakeFFmpeg) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ff.dir, name))
	require.NoError(t, err)
	return string(b)
}

func (ff *fakeFFmpeg) pid(t *testing.T) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(filepath.Join(ff.dir, "pid"))
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 0
	}, 5*time.Second, 20*time.Millisecond)
	return pid
}

// procGone: the process does not exist any more (killed and reaped).
func procGone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func (f *mediaFix) waitRunEnded(t *testing.T, session string) *wire.MediaStreamState {
	t.Helper()
	var st *wire.MediaStreamState
	require.Eventually(t, func() bool {
		var err error
		st, err = f.m.state("video", mediaWho(41), session)
		return err == nil && !st.Running && st.LastExit != nil
	}, 5*time.Second, 20*time.Millisecond)
	return st
}

// The command line is filex's around the app's options: the loopback input
// it wrote itself, the whitelists, the seek, the fragmented MP4 to stdout.
// It runs in a throwaway directory that is gone afterwards, with no
// variable of filex's own.
func TestMediaTranscode_TheCommandAndItsOutput(t *testing.T) {
	t.Setenv("FILEX_SECRET_KEY", "must-not-reach-ffmpeg")
	f := newMediaFix(t)
	ff := newFakeFFmpeg(t)
	srv := mediaServer(t, f)
	ms, err := f.openTranscode("video", 7, 41, "-map", "0:v:0", "-c:v", "libx264", "-preset", "veryfast")
	require.NoError(t, err)

	res, body := mediaGet(t, srv.URL+ms.URL+"?start=12.5", nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "FRAGMENT-ONEFRAGMENT-TWO", string(body))
	assert.Equal(t, "video/mp4", res.Header.Get("Content-Type"))
	assert.Equal(t, "none", res.Header.Get("Accept-Ranges"))

	args := strings.Split(strings.TrimSpace(ff.read(t, "args")), "\n")
	f.m.mu.Lock()
	src := f.m.byID[ms.Session].src
	f.m.mu.Unlock()
	base, _ := f.m.sourceBase()
	n := strconv.Itoa(ffmpegThreads())
	want := []string{"-filter_threads", n, "-filter_complex_threads", n,
		"-nostdin", "-hide_banner", "-nostats", "-loglevel", "error",
		"-protocol_whitelist", mediacmd.ProtocolWhitelist, "-format_whitelist", mediacmd.FormatWhitelist,
		"-ss", "12.5", "-threads", n, "-i", base + mediaSourcePrefix + src,
		"-map", "0:v:0", "-c:v", "libx264", "-preset", "veryfast",
		"-f", "mp4", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "pipe:1"}
	assert.Equal(t, want, args)
	assert.True(t, strings.HasPrefix(base, "http://127.0.0.1:") || strings.HasPrefix(base, "http://[::1]:"), base)

	// HOME is the run directory as filex named it; pwd may print it with the
	// links resolved (macOS's /var), so the two are compared by their name.
	env := ff.read(t, "env")
	assert.NotContains(t, env, "must-not-reach-ffmpeg")
	home := ""
	for _, kv := range strings.Split(env, "\n") {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			home = v
		}
	}
	require.NotEmpty(t, home)
	assert.True(t, strings.HasPrefix(home, f.reg.spoolRoot()+string(filepath.Separator)), "a directory of its own under the spool: %s", home)
	assert.Equal(t, filepath.Base(home), filepath.Base(strings.TrimSpace(ff.read(t, "cwd"))), "ffmpeg runs in it")

	st := f.waitRunEnded(t, ms.Session)
	require.NotNil(t, st.LastExit)
	assert.Equal(t, 0, *st.LastExit)
	assert.Equal(t, 1, st.Runs)
	assert.Equal(t, int64(len("FRAGMENT-ONEFRAGMENT-TWO")), st.BytesSent)
	assert.Eventually(t, func() bool {
		_, err := os.Stat(home)
		return os.IsNotExist(err)
	}, 5*time.Second, 20*time.Millisecond, "the directory is removed")
}

// An ffmpeg that fails before a byte is a 503; its error output is kept for
// the app with the source address taken out, and its exit code.
func TestMediaTranscode_AFailureIsTold(t *testing.T) {
	f := newMediaFix(t)
	ff := newFakeFFmpeg(t)
	ff.mode(t, "fail")
	srv := mediaServer(t, f)
	ms, err := f.openTranscode("video", 7, 41)
	require.NoError(t, err)
	res, _ := mediaGet(t, srv.URL+ms.URL, nil)
	assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode)
	st := f.waitRunEnded(t, ms.Session)
	assert.Equal(t, 3, *st.LastExit)
	assert.Empty(t, st.ExitReason, "an exit of ffmpeg's own")
	assert.Contains(t, st.StderrTail, "<input>")
	f.m.mu.Lock()
	src := f.m.byID[ms.Session].src
	f.m.mu.Unlock()
	assert.NotContains(t, st.StderrTail, src, "the source token is filex's")
	assert.True(t, st.Open, "a failed run does not end the session: the app may try again")
}

// The browser leaving stops ffmpeg's whole process group at once.
func TestMediaTranscode_TheBrowserLeavingKillsTheGroup(t *testing.T) {
	f := newMediaFix(t)
	ff := newFakeFFmpeg(t)
	ff.mode(t, "hang")
	srv := mediaServer(t, f)
	ms, err := f.openTranscode("video", 7, 41)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+ms.URL, nil)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	head := make([]byte, 4)
	_, err = io.ReadFull(res.Body, head)
	require.NoError(t, err)
	assert.Equal(t, "HEAD", string(head))
	pid := ff.pid(t)
	assert.False(t, procGone(pid), "running while the browser reads")

	cancel()
	res.Body.Close()
	assert.Eventually(t, func() bool { return procGone(pid) }, 5*time.Second, 20*time.Millisecond, "killed with its group")
	st := f.waitRunEnded(t, ms.Session)
	assert.Equal(t, -1, *st.LastExit, "filex stopped it")
	assert.Empty(t, st.ExitReason, "filex's own stop is not a kill: a player opens the stream again")
	assert.True(t, st.Open, "leaving one request does not end the session")
}

// A seek is a new request: it replaces the run, and the old ffmpeg is gone.
// Ending the session stops the one running.
func TestMediaTranscode_ASeekReplacesTheRunAndEndingStopsIt(t *testing.T) {
	f := newMediaFix(t)
	ff := newFakeFFmpeg(t)
	ff.mode(t, "hang")
	srv := mediaServer(t, f)
	ms, err := f.openTranscode("video", 7, 41)
	require.NoError(t, err)

	first, err := http.Get(srv.URL + ms.URL)
	require.NoError(t, err)
	defer first.Body.Close()
	head := make([]byte, 4)
	_, err = io.ReadFull(first.Body, head)
	require.NoError(t, err)
	pid1 := ff.pid(t)
	require.NoError(t, os.Remove(filepath.Join(ff.dir, "pid")))

	second, err := http.Get(srv.URL + ms.URL + "?start=30")
	require.NoError(t, err)
	defer second.Body.Close()
	_, err = io.ReadFull(second.Body, head)
	require.NoError(t, err)
	pid2 := ff.pid(t)
	assert.NotEqual(t, pid1, pid2)
	assert.Eventually(t, func() bool { return procGone(pid1) }, 5*time.Second, 20*time.Millisecond, "the old run is stopped")
	rest, _ := io.ReadAll(first.Body)
	assert.Empty(t, rest, "the first answer ended")
	assert.Contains(t, ff.read(t, "args"), "-ss\n30\n")

	require.NoError(t, f.m.closeSession("video", mediaWho(41), ms.Session))
	assert.Eventually(t, func() bool { return procGone(pid2) }, 5*time.Second, 20*time.Millisecond, "closing the session stops its ffmpeg")
	st, _ := f.m.state("video", mediaWho(41), ms.Session)
	assert.Equal(t, wire.MediaEndedClosed, st.Ended)
	assert.Equal(t, 2, st.Runs)
}

// ⚠ Task #385: an ffmpeg killed by a signal filex did not send (the kernel's
// out-of-memory killer under a container's memory limit) read like the
// browser leaving (last_exit -1), and the player opened the stream again and
// again. exit_reason tells the two apart: "killed", and "out_of_memory" when
// the memory cgroup's oom_kill count rose while it ran.
func TestMediaTranscode_AKillIsToldApartFromFilexsOwnStop(t *testing.T) {
	old := mediaOOMKills
	defer func() { mediaOOMKills = old }()
	for _, c := range []struct {
		counts []uint64
		ok     bool
		want   string
	}{
		{[]uint64{3, 3}, true, wire.MediaExitKilled},
		{[]uint64{3, 4}, true, wire.MediaExitOutOfMemory},
		{nil, false, wire.MediaExitKilled},
	} {
		reads := 0
		mediaOOMKills = func() (uint64, bool) {
			if !c.ok {
				return 0, false
			}
			v := c.counts[min(reads, len(c.counts)-1)]
			reads++
			return v, true
		}
		f := newMediaFix(t)
		ff := newFakeFFmpeg(t)
		ff.mode(t, "killed")
		srv := mediaServer(t, f)
		ms, err := f.openTranscode("video", 7, 41)
		require.NoError(t, err)
		res, body := mediaGet(t, srv.URL+ms.URL, nil)
		assert.Equal(t, http.StatusOK, res.StatusCode)
		assert.Equal(t, "HEAD", string(body))
		st := f.waitRunEnded(t, ms.Session)
		assert.Equal(t, -1, *st.LastExit)
		assert.Equal(t, c.want, st.ExitReason, "oom_kill counts %v (readable: %v)", c.counts, c.ok)
		assert.True(t, st.Open, "a killed run does not end the session")
	}
}
