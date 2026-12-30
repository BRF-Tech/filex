package rewind

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
)

// Without ETags only the time says which version of one size the file held.
func TestPick_SavesInOneMillisecond(t *testing.T) {
	v := func(id, ms int64) *model.NodeVersion {
		return &model.NodeVersion{ID: id, Size: 7, StorageKey: "k", CreatedAt: time.UnixMilli(ms)}
	}
	held := content{size: 7, at: 100, from: 50}
	for name, c := range map[string]struct {
		all   []*model.NodeVersion
		want  int64
		exact bool
	}{
		"right before the change":                    {[]*model.NodeVersion{v(1, 20), v(2, 98), v(3, 130)}, 2, true},
		"the next save shares the change's moment":   {[]*model.NodeVersion{v(1, 99), v(2, 100), v(3, 100)}, 1, true},
		"so does its own":                            {[]*model.NodeVersion{v(1, 100), v(2, 100)}, 1, true},
		"the version of the change before is not it": {[]*model.NodeVersion{v(1, 50), v(2, 51)}, 2, true},
		"none was made":                              {[]*model.NodeVersion{v(1, 130)}, 1, false},
	} {
		got, exact := pick(c.all, held, 40)
		require.NotNil(t, got, name)
		assert.Equal(t, c.want, got.ID, name)
		assert.Equal(t, c.exact, exact, name)
	}
}
