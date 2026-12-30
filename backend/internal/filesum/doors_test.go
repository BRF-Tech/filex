package filesum_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// straightToTheDriver are the files that may call a driver's own Write, and
// why the file they write needs no checksum from here.
var straightToTheDriver = map[string]string{
	"internal/api/handlers/upload_staged.go": "the staged transfer: hashed part by part as it arrived, or while it is sent",
	"internal/doctor/storage.go":             "a probe file, removed at once",
	"internal/plugin/conformance.go":         "a plugin's own test files",
	"internal/plugin/driver.go":              "a driver's own copy",
	"internal/storage/driver.go":             "the door WriteWithMime itself",
	"internal/storage/replicated.go":         "a driver writing to its two halves",
	"internal/versioning/keep.go":            "a version's bytes: its row takes the file's digest",
	"internal/versioning/service.go":         "a restore: the row takes the version's digest",
}

// notADriver are packages whose own four-argument Write is no storage's.
var notADriver = map[string]bool{"filesum": true, "zipstream": true}

// A write surface that calls the driver itself still stores the file, and the
// file has no checksum for good: this finds it. A driver's Write takes
// (ctx, path, body, size).
func TestWritesGoThroughFilesum(t *testing.T) {
	root := filepath.Join("..", "..")
	seen := map[string]bool{}
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel == "internal/filesum" || rel == "internal/testutil" || rel == "internal/mountfs/e2etest" || rel == "internal/mountfs/mountrig" { // tests' own helpers
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			set := token.NewFileSet()
			file, err := parser.ParseFile(set, p, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && notADriver[x.Name] {
					return true
				}
				direct := sel.Sel.Name == "Write" && len(call.Args) == 4 ||
					sel.Sel.Name == "WriteWithMime" || sel.Sel.Name == "UploadPart" && len(call.Args) == 6
				if !direct || strings.HasPrefix(rel, "internal/storage/drivers/") || rel == "internal/storage/replicated_shape.go" {
					return true
				}
				seen[rel] = true
				if straightToTheDriver[rel] == "" {
					t.Errorf("%s: writes to the storage itself; write through internal/filesum, or the file has no checksum", set.Position(call.Pos()))
				}
				return true
			})
			return nil
		})
		require.NoError(t, err)
	}
	for rel := range straightToTheDriver {
		if !seen[rel] {
			t.Errorf("%s is on the list and writes nothing: take it off", rel)
		}
	}
}
