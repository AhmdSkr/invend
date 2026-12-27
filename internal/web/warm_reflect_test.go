package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A page left out of pageTypes would fill reflect's caches during a render,
// where it can race, so the list is checked against the source.
func TestEveryPageIsWarmed(t *testing.T) {
	t.Parallel()
	listed := map[string]bool{}
	for _, p := range pageTypes {
		listed[reflect.TypeOf(p).Name()] = true
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name.Name != "templateName" {
				continue
			}
			typ := fn.Recv.List[0].Type
			if star, ok := typ.(*ast.StarExpr); ok {
				typ = star.X
			}
			name, ok := typ.(*ast.Ident)
			if !ok {
				t.Fatalf("%s: cannot read the receiver of a templateName method", file)
			}
			found++
			if !listed[name.Name] {
				t.Errorf("%s: %s is missing from pageTypes", file, name.Name)
			}
		}
	}
	if found == 0 {
		t.Error("no page types found in the source")
	}
}
