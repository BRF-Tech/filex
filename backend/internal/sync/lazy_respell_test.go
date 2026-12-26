package sync

import (
	"context"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// foldingCase answers for a path as a disk does that holds its folder top in
// another letter case.
type foldingCase struct {
	storage.Driver
	was, now string
}

func (d foldingCase) Stat(ctx context.Context, p string) (storage.Object, error) {
	first, rest, _ := strings.Cut(strings.Trim(p, "/"), "/")
	if first != d.was {
		return d.Driver.Stat(ctx, p)
	}
	return storage.Object{}, storage.NotThere(storage.AsHeld(ctx, path.Join(first, rest),
		func(context.Context, string, string) (string, error) { return d.now, nil }))
}

func TestLazy_AFolderInAnotherLetterCaseKeepsWhatIsInIt(t *testing.T) {
	l := newLazyLab(t, nil)
	l.write(t, "reports/May.txt", "x")
	top := l.seed(t, "/Reports", model.NodeTypeDirectory)
	may := l.seed(t, "/Reports/May.txt", model.NodeTypeFile)
	l.lc.s.driver = foldingCase{l.lc.s.driver, "Reports", "reports"}

	l.reconcile(t, "/")
	require.NotNil(t, l.row("/reports"))
	assert.Equal(t, top.ID, l.row("/reports").ID)
	assert.Nil(t, l.row("/Reports"))
	res := l.reconcile(t, "/reports")
	assert.Zero(t, res.Removed)
	require.NotNil(t, l.row("/reports/May.txt"))
	assert.Equal(t, may.ID, l.row("/reports/May.txt").ID)
}

// windowsNames refuses the names a Windows disk has none of, whatever the disk
// of the test host is.
type windowsNames struct{ storage.Driver }

func (d windowsNames) Stat(ctx context.Context, p string) (storage.Object, error) {
	if err := storage.WindowsName(p); err != nil {
		return storage.Object{}, err
	}
	return d.Driver.Stat(ctx, p)
}

func TestLazy_ARefusedNameKeepsItsRowsAndIsMovedToTheOneThatOpens(t *testing.T) {
	l := newLazyLab(t, nil)
	l.write(t, "Acme Ltd/May.txt", "x")
	top := l.seed(t, "/Acme Ltd.", model.NodeTypeDirectory)
	may := l.seed(t, "/Acme Ltd./May.txt", model.NodeTypeFile)
	alone := l.seed(t, "/Other Ltd.", model.NodeTypeDirectory)
	below := l.seed(t, "/Other Ltd./June.txt", model.NodeTypeFile)
	l.lc.s.driver = windowsNames{l.lc.s.driver}

	res := l.reconcile(t, "/")
	assert.Zero(t, res.Removed)
	require.NotNil(t, l.row("/Acme Ltd"))
	assert.Equal(t, top.ID, l.row("/Acme Ltd").ID)
	require.NotNil(t, l.row("/Acme Ltd/May.txt"))
	assert.Equal(t, may.ID, l.row("/Acme Ltd/May.txt").ID)
	assert.Zero(t, l.reconcile(t, "/Acme Ltd").Removed)
	require.NotNil(t, l.row("/Other Ltd."), "nothing in the listing is it: kept")
	assert.Equal(t, alone.ID, l.row("/Other Ltd.").ID)
	require.NotNil(t, l.row("/Other Ltd./June.txt"))
	assert.Equal(t, below.ID, l.row("/Other Ltd./June.txt").ID)
}
