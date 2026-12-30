package e2enote

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The server passes notes on and must never be able to open one
// (docs/E2E-ENCRYPTION.md: nothing is decrypted in the server). The CLI and
// the server are one binary, so it is held where the server's code is.
func TestTheServerDoesNotImportThis(t *testing.T) {
	const pkg = "github.com/brf-tech/filex/backend/internal/e2enote"
	scanned := 0
	for _, dir := range []string{"../api", "../realtime", "../server"} {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			scanned++
			for _, imp := range f.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				require.NotEqual(t, pkg, path, p)
			}
			return nil
		})
		require.NoError(t, err)
	}
	require.Greater(t, scanned, 100, "the scan must actually cover the server code")
}
