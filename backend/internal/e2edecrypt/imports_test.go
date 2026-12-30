package e2edecrypt

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The server must never decrypt anything. docs/E2E-ENCRYPTION.md promises
// "no encryption or decryption anywhere in the server", and this package is
// the one place in the repository that can decrypt: it exists for what runs on
// a user's machine - `filex decrypt`, a drive of an unlocked folder.
//
// The CLI and the server are the same binary, so the promise cannot be kept
// at the binary level; it is kept at the import level instead: no package may
// reach this one, directly or through any other, unless it is one of
// clientOnly. A server package that imports one of those reaches it too, and
// fails here, before review has to notice.

// clientOnly is the packages that run on a user's machine and never in the
// server. ⚠ A package the server also uses does not belong here, whatever it
// needs the decryptor for.
var clientOnly = []string{
	"cmd/filex", // the CLI's commands; nothing can import a main package
	"internal/coeditclient",
	"internal/e2edecrypt",
	"internal/e2eview",
	"internal/mountctl",
	"internal/mountunlock",
	"internal/mountfs/e2etest", // for tests
	"internal/mountfs/mountrig",
	"internal/mountfs/mounttest",
}

func TestTheServerCannotReachTheDecryptor(t *testing.T) {
	backend, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(backend, "go.mod"))

	imports := map[string][]string{} // by the package's folder
	scanned := 0
	fset := token.NewFileSet()
	err = filepath.WalkDir(backend, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(backend, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && (rel == "embed" || strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(fset, p, src, parser.ImportsOnly)
		if err != nil {
			return err
		}
		scanned++
		for _, imp := range f.Imports {
			name, _ := strconv.Unquote(imp.Path.Value)
			if in, ours := strings.CutPrefix(name, modulePath+"/"); ours {
				imports[path.Dir(rel)] = append(imports[path.Dir(rel)], in)
			}
		}
		return nil
	})
	require.NoError(t, err)
	require.Greater(t, scanned, 200, "the scan must actually cover the server code")
	require.Contains(t, imports, "internal/api/handlers")
	require.Empty(t, reachDecryptor(imports), "packages that are not clientOnly reach the offline decryptor")
}

// reachDecryptor is the packages, clientOnly aside, that import the decryptor
// directly or through others, each with the way it gets there.
func reachDecryptor(imports map[string][]string) []string {
	var way func(pkg string, seen map[string]bool) string
	way = func(pkg string, seen map[string]bool) string {
		if importsDecryptor(modulePath + "/" + pkg) {
			return pkg
		}
		if seen[pkg] {
			return ""
		}
		seen[pkg] = true
		for _, next := range imports[pkg] {
			if w := way(next, seen); w != "" {
				return pkg + " -> " + w
			}
		}
		return ""
	}
	var out []string
	for pkg := range imports {
		if slices.Contains(clientOnly, pkg) || importsDecryptor(modulePath+"/"+pkg) {
			continue
		}
		if w := way(pkg, map[string]bool{}); w != "" {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return out
}

func TestReachDecryptor_ThroughAClientPackageToo(t *testing.T) {
	require.Equal(t, []string{
		"internal/api -> internal/api/handlers -> internal/e2eview -> internal/e2edecrypt",
		"internal/api/handlers -> internal/e2eview -> internal/e2edecrypt",
		"internal/queue -> internal/e2edecrypt",
	}, reachDecryptor(map[string][]string{
		"cmd/filex":             {"internal/api", "internal/e2eview", "internal/e2edecrypt"},
		"internal/e2eview":      {"internal/cliclient", "internal/e2edecrypt"},
		"internal/api":          {"internal/api/handlers"},
		"internal/api/handlers": {"internal/e2e", "internal/e2eview", "internal/api"},
		"internal/queue":        {"internal/e2edecrypt"},
		"internal/e2e":          {"internal/model"},
	}))
}

const modulePath = "github.com/brf-tech/filex/backend"

// decryptorPkg is this package's import path.
const decryptorPkg = modulePath + "/internal/e2edecrypt"

// importsDecryptor reports whether an import path is the decryptor or one of
// its subpackages. An exact match alone let a subpackage (a vault WebDAV
// server under e2edecrypt/, say) carry decryption into the server unnoticed.
func importsDecryptor(path string) bool {
	return path == decryptorPkg || strings.HasPrefix(path, decryptorPkg+"/")
}

func TestImportsDecryptor_CountsSubpackages(t *testing.T) {
	require.True(t, importsDecryptor(decryptorPkg))
	require.True(t, importsDecryptor(decryptorPkg+"/vaultdav"), "a subpackage decrypts too")
	require.False(t, importsDecryptor(decryptorPkg+"x"), "a sibling with a longer name is not the decryptor")
	require.False(t, importsDecryptor("github.com/brf-tech/filex/backend/internal/e2e"))
}
