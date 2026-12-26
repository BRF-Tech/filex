package local

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// The disk itself: one path for one file on Windows.
func TestWindowsDisk_OnePathForOneFile(t *testing.T) {
	d := newDriver(t)
	ctx := context.Background()
	const p = "Yearly Reports/December Report.txt"
	require.NoError(t, d.Write(ctx, p, strings.NewReader("text"), 4))
	_, err := d.Stat(ctx, p)
	require.NoError(t, err)
	for _, other := range []string{
		"yearly reports/December Report.txt", "Yearly Reports/december report.txt",
		"Yearly Reports./December Report.txt", "Yearly Reports /December Report.txt",
		"Yearly Reports/December Report.txt.", "Yearly Reports/December Report.txt::$DATA",
		"YEARLY~1/December Report.txt", "Yearly Reports/DECEMB~1.TXT",
	} {
		_, err := d.Stat(ctx, other)
		assert.ErrorIs(t, err, storage.ErrNotFound, other)
		_, err = d.Read(ctx, other)
		assert.ErrorIs(t, err, storage.ErrNotFound, other)
	}
	assert.ErrorIs(t, d.Write(ctx, "yearly reports/x.txt", strings.NewReader("x"), 1), storage.ErrOtherSpelling)

	require.NoError(t, d.Move(ctx, p, "Yearly Reports/december report.txt"))
	require.NoError(t, d.Move(ctx, "Yearly Reports", "yearly reports"))
	entries, err := os.ReadDir(filepath.Join(d.root, "yearly reports"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "december report.txt", entries[0].Name())
	_, err = d.Stat(ctx, "yearly reports/december report.txt")
	assert.NoError(t, err)
}
