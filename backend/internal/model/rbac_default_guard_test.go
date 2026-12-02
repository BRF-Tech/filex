package model

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// insertIntoStorages finds a SQL statement that adds a storage row.
var insertIntoStorages = regexp.MustCompile("(?is)insert\\s+into\\s+[\"`]?storages[\"`]?\\s*\\(([^)]*)\\)")

// TestEveryWayAStorageIsMadeAsksRBACEnabledFor holds task #381's one default:
// a new storage is born with per-item access control on (RBACEnabledFor), on
// every way one is made. The zero value of Storage.RBACEnabled is false, so a
// new path that builds a Storage and hands it to CreateStorage without asking
// makes a storage every signed-in account opens - the default this task
// removed, back on one path, with nothing failing.
//
// The database column's default was deliberately not changed (no migration):
// every engine's INSERT names rbac_enabled, so the default lives here, one
// place for every engine. This keeps both halves true:
//
//   - every function outside the stores that calls CreateStorage asks
//     RBACEnabledFor itself, or calls a function of its own package that does
//     (cmd/filex's storageAddRow); a store's own CreateStorage, which hands
//     the row on, is the store, not a way in;
//   - every SQL statement that inserts into storages names rbac_enabled.
//
// A new way in fails here until it asks RBACEnabledFor (or, if it really must
// copy a saved storage's value, is added to the list with the reason).
func TestEveryWayAStorageIsMadeAsksRBACEnabledFor(t *testing.T) {
	// A way in that keeps a value it was given rather than choosing one.
	// Empty today: every way in is a new storage.
	allowed := map[string]string{}

	type fn struct {
		pkg, name, at string
		asks, creates bool
		calls         map[string]bool
	}
	var fns []*fn
	var inserts, badInserts []string
	fset := token.NewFileSet()
	roots := []string{filepath.Join(".."), filepath.Join("..", "..", "cmd")} // backend/internal, backend/cmd
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "testutil" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			f, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				return err
			}
			pkg := filepath.Dir(path)
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				for _, m := range insertIntoStorages.FindAllStringSubmatch(lit.Value, -1) {
					at := fset.Position(lit.Pos()).String()
					inserts = append(inserts, at)
					if !strings.Contains(strings.ToLower(m[1]), "rbac_enabled") {
						badInserts = append(badInserts, at)
					}
				}
				return true
			})
			for _, decl := range f.Decls {
				fd, ok := decl.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				// A store's CreateStorage (the engine's, or a wrapper handing
				// the row to the next store) is where a row goes, not a way in.
				if fd.Name.Name == "CreateStorage" {
					continue
				}
				one := &fn{pkg: pkg, name: fd.Name.Name, at: fset.Position(fd.Pos()).String(), calls: map[string]bool{}}
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.SelectorExpr:
						switch x.Sel.Name {
						case "RBACEnabledFor":
							one.asks = true
						case "CreateStorage":
							one.creates = true
						}
					case *ast.Ident:
						if x.Name == "RBACEnabledFor" {
							one.asks = true
						}
					case *ast.CallExpr:
						if id, ok := x.Fun.(*ast.Ident); ok {
							one.calls[id.Name] = true
						}
					}
					return true
				})
				fns = append(fns, one)
			}
			return nil
		})
		require.NoError(t, err, root)
	}

	asks := map[string]bool{} // pkg + "." + func
	for _, f := range fns {
		if f.asks {
			asks[f.pkg+"."+f.name] = true
		}
	}
	var stray []string
	creators := 0
	for _, f := range fns {
		if !f.creates {
			continue
		}
		creators++
		if f.asks {
			continue
		}
		helped := false
		for callee := range f.calls {
			if asks[f.pkg+"."+callee] {
				helped = true
				break
			}
		}
		if !helped {
			if _, ok := allowed[f.name]; !ok {
				stray = append(stray, f.name+" at "+f.at)
			}
		}
	}
	sort.Strings(stray)
	assert.Empty(t, stray, "these make a storage without asking model.RBACEnabledFor, so a body that says nothing gets the zero value (false: open to every signed-in account) instead of the default (task #381): set RBACEnabled from model.RBACEnabledFor(<what the caller said, or nil>)")
	assert.Empty(t, badInserts, "these insert a storage without naming rbac_enabled, so the column's own default (off) decides, not model.RBACEnabledFor")

	// Not passing on nothing: the panel/REST/MCP handler, the environment's
	// seed and the CLI, and the engines' INSERTs, are what this reads today.
	assert.GreaterOrEqual(t, creators, 3, "the scan found the ways a storage is made")
	assert.NotEmpty(t, inserts, "the scan found the engines' INSERTs")
}
