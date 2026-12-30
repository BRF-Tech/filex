package mountctl

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWithin(t *testing.T) {
	apart := "/Users/a/filex-drives/docs/Tu\u0308rk/S\u0327.docx" // as macOS takes names apart
	for _, c := range []struct{ goos, root, file, want string }{
		{"windows", `Z:\`, `Z:\Accounts\a.docx`, "Accounts/a.docx"},
		{"windows", `Z:\`, `z:/Accounts/a.docx`, "Accounts/a.docx"},
		{"windows", `Z:\`, `\\?\Z:\a.docx`, "a.docx"},
		{"windows", `Z:\`, `Z:`, ""},
		{"windows", `Z:\`, `Y:\a.docx`, "no"},
		{"windows", `\\127.0.0.1\docs`, `\\?\UNC\127.0.0.1\docs\a.docx`, "a.docx"},
		{"linux", "/home/a/docs", "/home/a/docs/x/y", "x/y"},
		{"linux", "/home/a/docs", "/home/a/docs2/x", "no"},
		{"linux", "/home/a/docs", "/home/a/Docs/x", "no"},
		{"linux", "/home/a/docs", "/home/a/docs/../secret", "no"},
		{"linux", "", "/home/a", "no"},
		{"darwin", "/Users/a/filex-drives/Docs", apart, "Tu\u0308rk/S\u0327.docx"},
	} {
		parts, ok := within(c.root, c.file, c.goos)
		got := strings.Join(parts, "/")
		if !ok {
			got = "no"
		}
		require.Equal(t, c.want, got, "%s in %s on %s", c.file, c.root, c.goos)
	}
	require.True(t, same("T\u00fcrk.docx", "Tu\u0308rk.docx", "darwin"))
	require.False(t, same("Plan", "plan", "linux"))
}
