package handlers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
)

// listedTools is tools/list as a client gets it: the file tools, or with admin
// the admin_* ones.
func listedTools(t *testing.T, admin bool) []*mcp.Tool {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "hints-test", Version: "0"}, nil)
	if admin {
		registerAdminTools(srv, &AIAdmin{}, &model.User{})
	} else {
		registerFilexTools(srv, &aiOps{}, nil)
	}
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "hints-test", Version: "0"}, nil).Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, res.NextCursor, "one page")
	return res.Tools
}

// TestToolHints_EveryToolHasARow - the table and the registration name the
// same tools, and what the table says is what a client is told.
func TestToolHints_EveryToolHasARow(t *testing.T) {
	registered := map[string]bool{}
	titles := map[string]string{}
	for _, tool := range append(listedTools(t, false), listedTools(t, true)...) {
		registered[tool.Name] = true
		row, ok := mcpToolHints[tool.Name]
		if !ok {
			t.Errorf("%s has no row in mcpToolHints: say what it does to what is there", tool.Name)
			continue
		}
		a := tool.Annotations
		if a == nil || a.OpenWorldHint == nil || (!a.ReadOnlyHint && a.DestructiveHint == nil) {
			t.Errorf("%s: annotations %+v leave a hint to its default, which is true", tool.Name, a)
			continue
		}
		require.NotEmpty(t, row.title, tool.Name)
		require.Equal(t, row.title, a.Title, tool.Name)
		require.Equal(t, row.hints&hintRead != 0, a.ReadOnlyHint, tool.Name)
		require.Equal(t, row.hints&hintOutside != 0, *a.OpenWorldHint, tool.Name)
		if a.ReadOnlyHint {
			require.Zero(t, row.hints&(hintLoses|hintRepeats), "%s: a read has no other hint than hintOutside", tool.Name)
		} else {
			require.Equal(t, row.hints&hintLoses != 0, *a.DestructiveHint, tool.Name)
			require.Equal(t, row.hints&hintRepeats != 0, a.IdempotentHint, tool.Name)
		}
		if other, taken := titles[a.Title]; taken {
			t.Errorf("%s and %s have one title, %q", tool.Name, other, a.Title)
		}
		titles[a.Title] = tool.Name
	}
	for name := range mcpToolHints {
		if !registered[name] {
			t.Errorf("mcpToolHints names %s, which no server offers", name)
		}
	}
	for name := range mcpInputSchemas {
		if !registered[name] {
			t.Errorf("mcpInputSchemas names %s, which no server offers", name)
		}
	}
}

// TestToolHints_ReadOnlyIsWhatTheOtherTablesSay - a tool that writes for the
// audit log, asks a verb other than read, or changes something for the
// assistant is not told to a client as read-only.
func TestToolHints_ReadOnlyIsWhatTheOtherTablesSay(t *testing.T) {
	// Needs `read` alone and still changes something: the caller's bell.
	marks := map[string]bool{"notification_read": true}
	for name, verb := range fileToolVerb {
		readOnly := mcpToolHints[name].hints&hintRead != 0
		_, writes := mcpWriteTwin[name]
		require.Equal(t, !writes && !marks[name], readOnly, "%s: mcpWriteTwin", name)
		if verb != "" && verb != "read" {
			require.False(t, readOnly, "%s asks for %q", name, verb)
		}
		if class, ok := assistantToolClass[name]; ok {
			require.Equal(t, class == toolRead, readOnly, "%s: assistantToolClass %q", name, class)
		}
	}
	require.False(t, mcpToolHints["file_tags"].hints&hintRead != 0, "file_tags also sets")
}

// adminToolMethod reads the HTTP method of every admin tool's request out of
// the source: name, then the first method after it.
func adminToolMethod(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("ai_admin*.go")
	require.NoError(t, err)
	method := regexp.MustCompile(`method:\s*http\.Method(\w+)`)
	out := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		for _, part := range strings.Split(string(src), `regAdminTool(r, "`)[1:] {
			name, _, _ := strings.Cut(part, `"`)
			m := method.FindStringSubmatch(part)
			require.NotNil(t, m, "%s: no method", name)
			out[name] = m[1]
		}
	}
	return out
}

// TestToolHints_AdminReadsAreGets - an admin tool is read-only exactly when
// its request is a GET; one that deletes says it is destructive.
func TestToolHints_AdminReadsAreGets(t *testing.T) {
	methods := adminToolMethod(t)
	for _, tool := range listedTools(t, true) {
		m, ok := methods[tool.Name]
		require.True(t, ok, "%s: not found in the source", tool.Name)
		require.Equal(t, m == "Get", mcpToolHints[tool.Name].hints&hintRead != 0, "%s sends %s", tool.Name, m)
		if m == "Delete" {
			require.NotZero(t, mcpToolHints[tool.Name].hints&hintLoses, "%s sends Delete", tool.Name)
		}
	}
}

// TestFileTools_EveryParameterIsDescribed - every field a file tool takes,
// nested ones included, says what goes in it.
func TestFileTools_EveryParameterIsDescribed(t *testing.T) {
	var walk func(tool, at string, schema map[string]any)
	walk = func(tool, at string, schema map[string]any) {
		props, _ := schema["properties"].(map[string]any)
		for name, p := range props {
			prop, ok := p.(map[string]any)
			require.True(t, ok, "%s %s%s", tool, at, name)
			// A rule's conditions are described where the object is.
			if d, _ := prop["description"].(string); d == "" && !strings.HasPrefix(at, "rule.conditions.") && at != "rule.actions[].tags[]." {
				t.Errorf("%s: %s%s has no description", tool, at, name)
			}
			walk(tool, at+name+".", prop)
			if items, ok := prop["items"].(map[string]any); ok {
				walk(tool, at+name+"[].", items)
			}
		}
	}
	for _, tool := range listedTools(t, false) {
		schema, ok := tool.InputSchema.(map[string]any)
		require.True(t, ok, tool.Name)
		walk(tool.Name, "", schema)
	}
}

// fileToolsMaxBytes bounds the file tools' tools/list. It is in the context of
// every agent that connects, whatever it then does: a sentence added to one
// tool is paid for by all. Raise it for a new tool, not for a longer text.
const fileToolsMaxBytes = 64000

func TestFileTools_ListStaysSmall(t *testing.T) {
	size := func(tools []*mcp.Tool) int {
		b, err := json.Marshal(tools)
		require.NoError(t, err)
		if f := os.Getenv("FILEX_TOOLS_DUMP"); f != "" {
			require.NoError(t, os.WriteFile(filepath.Join(f, tools[0].Name+".json"), b, 0o644))
		}
		return len(b)
	}
	file, admin := size(listedTools(t, false)), size(listedTools(t, true))
	t.Logf("tools/list: file tools %d bytes, admin tools %d bytes", file, admin)
	require.LessOrEqual(t, file, fileToolsMaxBytes)
}

// TestToolBounds_RefuseOnlyWhatWasRefused - the bounds in mcpInputSchemas
// take every value the handlers take, and an input that breaks one is a tool
// error the agent can read.
func TestToolBounds_RefuseOnlyWhatWasRefused(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "hints-test", Version: "0"}, nil)
	registerFilexTools(srv, &aiOps{}, nil)
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "hints-test", Version: "0"}, nil).Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	// refused: by the schema, before the handler. A server without doors
	// answers everything it lets through with its own sentence.
	refused := func(tool string, args map[string]any) bool {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		require.NoError(t, err, "%s %v: a tool error, not a protocol one", tool, args)
		b, err := json.Marshal(res.Content)
		require.NoError(t, err)
		return res.IsError && strings.Contains(string(b), "validating")
	}
	set := func(level any) map[string]any {
		return map[string]any{"path": "main://a", "user_id": 1, "level": level}
	}
	for _, l := range []string{model.GrantViewer, model.GrantEditor, model.GrantOwner} {
		require.False(t, refused("file_permission_set", set(l)), l)
	}
	require.True(t, refused("file_permission_set", set("admin")))

	for _, s := range []string{"enable", "pause", "run"} {
		require.False(t, refused("rule_state", map[string]any{"id": 1, "state": s}), s)
	}
	require.True(t, refused("rule_state", map[string]any{"id": 1, "state": "off"}))

	pack := func(level any) map[string]any {
		return map[string]any{"sources": []string{"main://a"}, "dest": "main://b.zip", "compression": level}
	}
	for _, l := range []any{0, 9, nil} {
		require.False(t, refused("archive_create", pack(l)), "%v", l)
	}
	require.True(t, refused("archive_create", pack(10)))
	require.True(t, refused("archive_create", pack(-1)))

	rule := func(trigger string, actions ...string) map[string]any {
		acts := make([]map[string]any, 0, len(actions))
		for _, a := range actions {
			acts = append(acts, map[string]any{"type": a})
		}
		return map[string]any{"rule": map[string]any{
			"name": "r", "trigger": map[string]any{"type": trigger, "folder": "main://in"},
			"conditions": map[string]any{}, "actions": acts,
		}}
	}
	for _, tool := range []string{"rule_save", "rule_preview"} {
		require.False(t, refused(tool, rule("arrive", "tag", "notify", "copy", "move", "trash")), tool)
		require.False(t, refused(tool, rule("schedule")), tool)
		require.True(t, refused(tool, rule("sometimes", "tag")), tool)
		require.True(t, refused(tool, rule("arrive", "delete")), tool)
	}
}
