package dbtest

import (
	"context"
	"testing"

	"github.com/brf-tech/filex/backend/internal/recovery"
)

// NoProtection turns the protection period (internal/recovery) off, for a test
// that deletes something for good right after it made it. It is on by default,
// as on a new install.
func NoProtection(t *testing.T, store interface {
	recovery.Getter
	recovery.Setter
}) {
	t.Helper()
	if err := recovery.Set(context.Background(), store, 0); err != nil {
		t.Fatalf("dbtest: turn the protection period off: %v", err)
	}
}
