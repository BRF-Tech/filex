package sftpsrv_test

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// GitHub #191: what an SFTP client does is in the file activity log, one row
// per operation - a file read through to its end is one download, however
// many reads the client split it into - with the protocol, the account and
// the address.
func TestFileActivityOverSFTP(t *testing.T) {
	recDB, _ := dbtest.NewTestDB(t)
	rec := activity.New(recDB, "sqlite")
	restore := activity.SetDefault(rec)
	t.Cleanup(func() {
		rec.Close()
		restore()
	})
	ctx := context.Background()
	hz := newHarness(t)
	hz.user(t, "carol@example.test")
	st := hz.storage(t, "main")
	big := make([]byte, 300<<10)
	for i := range big {
		big[i] = byte(i)
	}
	hz.writeFile(t, st, "docs/report.bin", big)
	cl := hz.mustDial(t, "carol@example.test", testPassword)

	rows := func() []activity.Entry {
		rec.Flush()
		got, _, err := rec.List(ctx, activity.Query{Limit: 50})
		require.NoError(t, err)
		for i, j := 0, len(got)-1; i < j; i, j = i+1, j-1 {
			got[i], got[j] = got[j], got[i]
		}
		return got
	}
	waitFor := func(n int) {
		t.Helper()
		require.Eventually(t, func() bool { return len(rows()) >= n }, 5*time.Second, 20*time.Millisecond)
	}

	f, err := cl.Open("/main/docs/report.bin")
	require.NoError(t, err)
	got, err := io.ReadAll(f)
	require.NoError(t, err)
	require.Len(t, got, len(big))
	require.NoError(t, f.Close())
	waitFor(1)

	w, err := cl.Create("/main/docs/new.txt")
	require.NoError(t, err)
	_, err = w.Write([]byte("written over sftp"))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	waitFor(2)
	require.NoError(t, cl.Mkdir("/main/docs/sub"))
	waitFor(3)
	require.NoError(t, cl.Rename("/main/docs/new.txt", "/main/docs/renamed.txt"))
	waitFor(4)
	require.NoError(t, cl.Remove("/main/docs/renamed.txt"))
	waitFor(5)

	all := rows()
	var said []string
	for _, e := range all {
		said = append(said, e.Action+" "+e.Path+">"+e.DestPath)
		require.Equal(t, activity.ProtocolSFTP, e.Protocol, "%+v", e)
		require.Equal(t, "carol@example.test", e.User, "%+v", e)
		require.Equal(t, "127.0.0.1", e.IP, "%+v", e)
	}
	require.Len(t, all, 5, "one row per operation: %v", said)
	require.Equal(t, "download /docs/report.bin>", said[0])
	require.Equal(t, activity.ResultOK, all[0].Result)
	require.Equal(t, "create /docs/new.txt>", said[1])
	require.EqualValues(t, len("written over sftp"), *all[1].SizeAfter)
	require.Equal(t, "mkdir /docs/sub>", said[2])
	require.Equal(t, "rename /docs/new.txt>/docs/renamed.txt", said[3])
	require.Contains(t, []string{"delete /docs/renamed.txt>", "trash /docs/renamed.txt>"}, said[4])
}
