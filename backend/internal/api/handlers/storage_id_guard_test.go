package handlers_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestStorageID_EveryHandlerThatTakesOneAsksWhoseItIs holds one rule: a handler
// that reads a storage id out of the request - a `storage_id` field of its
// body, a query parameter, a route parameter - also asks whether the caller's
// tenant has that storage. Nothing below the handler asks it: GetStorage and
// the storage resolver take any id, and the ACL does not know about tenants.
//
// Asking is a call to one of `asks` in the handler itself. A handler whose
// question is asked by a function it calls names that function in `via`, and
// the test checks that it does; one that is confined some other way is in
// `elsewhere` with how.
func TestStorageID_EveryHandlerThatTakesOneAsksWhoseItIs(t *testing.T) {
	asks := map[string]bool{
		"ownsStorage": true, "ownsStorageQuiet": true, "CanAccessStorage": true,
		"requireSupertenant": true, "confineNodesToTenant": true,
		// The archive handlers' one way to a storage; that it asks is held below.
		"resolveStorage": true,
	}
	via := map[string]string{
		"(*AppPlugins).Run":          "(*AppPlugins).authorise",
		"(*AppPlugins).View":         "(*AppPlugins).viewEvent",
		"(*AppPlugins).ViewEvent":    "(*AppPlugins).viewEvent",
		"(*AppPluginsAdmin).Locks":   "(*AppPluginsAdmin).gate",
		"(*AppPluginsAdmin).Unlock":  "(*AppPluginsAdmin).gate",
		"(*Ops).Submit":              "(*Ops).submitChecked",
		"(*Providers).LinkStorage":   "(*Providers).mayWrite",
		"(*Providers).UnlinkStorage": "(*Providers).mayWrite",
		"(*Trash).List":              "(*Trash).trashListKeep",
		"(*Trash).StraysList":        "(*Trash).strayStorage",
		"(*Trash).strayRequest":      "(*Trash).strayStorage",
	}
	elsewhere := map[string]string{
		"(*AI).TrashList":       "aiOps.TrashList runs Trash.List",
		"(*FileActivity).query": "auditTenant pins the tenant, whatever storage is named",
		"emptyRequest":          "its callers narrow the job to trash.Reach",
		"(*Rewinds).Create":     "(*Rewinds).storage asks rewindRefusal: the tenant's own storage, shared with no other",
		"(*Rewinds).place":      "as (*Rewinds).Create",
	}

	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, err, name)
		files = append(files, f)
	}

	// The package's struct types that carry a storage id in JSON.
	carries := map[string]bool{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			if ts, ok := n.(*ast.TypeSpec); ok && hasStorageIDField(ts.Type) {
				carries[ts.Name.Name] = true
			}
			return true
		})
	}

	takes := map[string]string{}
	called := map[string]map[string]bool{}
	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			key := lookupCallerName(fn)
			calls := map[string]bool{}
			reads := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.CallExpr:
					name := calleeName(v)
					calls[name] = true
					if (name == "Get" || name == "URLParam" || name == "FormValue") && len(v.Args) > 0 && namesStorageID(v.Args[len(v.Args)-1]) {
						reads = true
					}
				case *ast.ValueSpec:
					// `var req T` in a function that is handed the request: T is
					// what the body is decoded into.
					if v.Type != nil && len(v.Values) == 0 && takesRequest(fn) {
						if id, ok := v.Type.(*ast.Ident); (ok && carries[id.Name]) || hasStorageIDField(v.Type) {
							reads = true
						}
					}
				}
				return true
			})
			called[key] = calls
			if reads {
				takes[key] = fset.Position(fn.Pos()).String()
			}
		}
	}

	// What is known to take one. If the scan stops seeing these, it has gone
	// blind and the rest proves nothing.
	for _, fn := range []string{"(*Archive).List", "(*Archive).Extract", "(*Archive).Add", "(*Archive).Create", "(*Manager).List", "(*Meta).GetTags", "emptyRequest"} {
		assert.Contains(t, takes, fn, "the scan no longer sees that %s takes a storage id", fn)
	}
	assert.True(t, called["(*Archive).resolveStorage"]["CanAccessStorage"], "Archive.resolveStorage must ask whose storage an explicit id is")

	asksItself := func(fn string) bool {
		for name := range asks {
			if called[fn][name] {
				return true
			}
		}
		return false
	}
	var silent []string
	for fn, at := range takes {
		if _, ok := elsewhere[fn]; ok || asksItself(fn) {
			continue
		}
		by, ok := via[fn]
		if !ok || !called[fn][by[strings.LastIndex(by, ".")+1:]] || !asksItself(by) {
			silent = append(silent, fn+" at "+at)
		}
	}
	sort.Strings(silent)
	assert.Empty(t, silent, "these take a storage id from the request and never ask whether the caller's tenant has it: call ownsStorage(w, r, id, \"storage\") before anything is read, queued or written, or name in `via` the function it calls that asks")
	for fn := range via {
		assert.Contains(t, takes, fn, "%s no longer takes a storage id: take it off the list", fn)
	}
	for fn := range elsewhere {
		assert.Contains(t, takes, fn, "%s no longer takes a storage id: take it off the list", fn)
	}
}

func calleeName(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

func namesStorageID(e ast.Expr) bool {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	s, _ := strconv.Unquote(lit.Value)
	return isStorageIDName(s) || s == "storage" || s == "storageID"
}

func isStorageIDName(s string) bool {
	return strings.HasSuffix(s, "storage_id") || strings.HasSuffix(s, "storage_ids")
}

func hasStorageIDField(e ast.Expr) bool {
	st, ok := e.(*ast.StructType)
	if !ok {
		return false
	}
	for _, f := range st.Fields.List {
		if f.Tag == nil {
			continue
		}
		tag, _ := strconv.Unquote(f.Tag.Value)
		name, _, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")
		if isStorageIDName(name) {
			return true
		}
	}
	return false
}

// takesRequest reports whether fn has an *http.Request parameter.
func takesRequest(fn *ast.FuncDecl) bool {
	for _, p := range fn.Type.Params.List {
		if star, ok := p.Type.(*ast.StarExpr); ok {
			if sel, ok := star.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Request" {
				return true
			}
		}
	}
	return false
}
