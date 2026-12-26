package smb

import (
	"errors"
	"testing"

	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/storage"
)

func TestOnePath_AColonIsInNoName(t *testing.T) {
	for _, p := range []string{"a.txt:b", "a.txt::$DATA", "a:b/c.txt"} {
		err := onePath("ok.txt", p)
		if !errors.Is(err, leafname.ErrRefused) || !errors.Is(err, storage.ErrNotFound) || leafname.Reason(err) != leafname.Host {
			t.Errorf("%q: %v", p, err)
		}
	}
	if err := onePath("a/b.txt", ""); err != nil {
		t.Error(err)
	}
}
