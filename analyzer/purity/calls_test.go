package purity

import (
	"go/importer"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

// A misspelled name in the list would never match anything.
func TestForbiddenCallsExist(t *testing.T) {
	imp := importer.ForCompiler(token.NewFileSet(), "source", nil)
	for path, funcs := range forbiddenCalls() {
		pkg, err := imp.Import(path)
		if err != nil {
			t.Fatal(err)
		}
		for name := range funcs {
			typ, method, isMethod := strings.Cut(name, ".")
			obj := pkg.Scope().Lookup(typ)
			if obj != nil && isMethod {
				obj, _, _ = types.LookupFieldOrMethod(obj.Type(), true, pkg, method)
			}
			if fn, ok := obj.(*types.Func); !ok || funcKey(fn) != name {
				t.Errorf("%s has no function %s", path, name)
			}
		}
	}
}
