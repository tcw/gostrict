// Package units reports raw float64 (and optionally int) values in the
// exported API of packages marked //strict:units.
package units

import (
	"go/ast"
	"go/types"
	"reflect"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/tcw/gostrict/internal/directive"
)

const doc = `require unit types in the exported API of //strict:units packages

In a package whose file header contains the line

	//strict:units

every exported function, method (interface methods included), struct field,
composite or function type, variable and typed constant must use defined
types (type Meters float64, type Degrees float64) instead of raw
float32/float64, including inside slices, arrays, maps, channels, pointers
and function types. The compiler then rejects
code that passes degrees where meters are expected.

With -ints, raw integer types are reported as well, except byte slices and
byte arrays ([]byte, [32]byte), which hold data rather than a quantity.
Suppress a single declaration with //strict:allow units <reason> in its doc
comment.`

// Analyzer is the units analyzer.
//
//nolint:gochecknoglobals // analysis.Analyzer values are package-level by convention; drivers compare them by pointer.
var Analyzer = newAnalyzer()

type config struct {
	ints bool
}

func newAnalyzer() *analysis.Analyzer {
	cfg := &config{}
	a := &analysis.Analyzer{Name: "units", Doc: doc, ResultType: reflect.TypeFor[*directive.Used]()}
	a.Flags.BoolVar(&cfg.ints, "ints", false, "also report raw integer types")
	a.Run = func(pass *analysis.Pass) (any, error) { return run(pass, cfg) }
	return a
}

func run(pass *analysis.Pass, cfg *config) (any, error) {
	used := directive.NewUsed()
	if !directive.Package(pass.Files, "units") {
		return used, nil
	}
	for _, f := range pass.Files {
		if strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
			continue
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				checkFunc(pass, cfg, used, d)
			case *ast.GenDecl:
				checkGenDecl(pass, cfg, used, d)
			}
		}
	}
	return used, nil
}

func checkFunc(pass *analysis.Pass, cfg *config, used *directive.Used, fd *ast.FuncDecl) {
	if !fd.Name.IsExported() || (fd.Recv != nil && !exportedRecv(fd.Recv)) {
		return
	}
	checkSignature(pass, cfg, used, fd.Type, fd.Name.Name, fd.Doc)
}

// checkSignature reports raw types in the parameters and results of the
// exported function or interface method called name.
func checkSignature(pass *analysis.Pass, cfg *config, used *directive.Used, ft *ast.FuncType, name string, docs ...*ast.CommentGroup) {
	check := func(fl *ast.FieldList, what string) {
		if fl == nil {
			return
		}
		for _, field := range fl.List {
			if raw := rawUnit(pass.TypesInfo.TypeOf(field.Type), cfg.ints); raw != "" {
				if used.Suppressed(pass, "units", docs...) {
					return
				}
				report(pass, field.Type, what+" of exported "+name, raw)
			}
		}
	}
	check(ft.Params, "parameter")
	check(ft.Results, "result")
}

// report reports raw type raw in what.
//
//strict:allow argswap a mix-up would show in the first message printed
func report(pass *analysis.Pass, n ast.Node, what, raw string) {
	pass.ReportRangef(n,
		"%s uses raw %s; declare a unit type (e.g. type Meters float64) so the compiler catches unit mix-ups, or add //strict:allow units <reason>",
		what, raw)
}

func checkGenDecl(pass *analysis.Pass, cfg *config, used *directive.Used, gd *ast.GenDecl) {
	for _, spec := range gd.Specs {
		switch spec := spec.(type) {
		case *ast.TypeSpec:
			if spec.Name.IsExported() {
				checkType(pass, cfg, used, gd, spec)
			}
		case *ast.ValueSpec:
			checkValues(pass, cfg, used, gd, spec)
		}
	}
}

func checkType(pass *analysis.Pass, cfg *config, used *directive.Used, gd *ast.GenDecl, ts *ast.TypeSpec) {
	switch t := ts.Type.(type) {
	case *ast.StructType:
		for _, field := range t.Fields.List {
			if !anyExported(field.Names) {
				continue
			}
			raw := rawUnit(pass.TypesInfo.TypeOf(field.Type), cfg.ints)
			if raw == "" || used.Suppressed(pass, "units", gd.Doc, ts.Doc, field.Doc, field.Comment) {
				continue
			}
			report(pass, field.Type, "field "+ts.Name.Name+"."+field.Names[0].Name, raw)
		}
	case *ast.InterfaceType:
		for _, m := range t.Methods.List {
			if ft, ok := m.Type.(*ast.FuncType); ok && anyExported(m.Names) {
				checkSignature(pass, cfg, used, ft, ts.Name.Name+"."+m.Names[0].Name, gd.Doc, ts.Doc, m.Doc, m.Comment)
			}
		}
	default:
		typ := pass.TypesInfo.TypeOf(ts.Type)
		if _, ok := types.Unalias(typ).(*types.Basic); ok {
			return // type Meters float64 is the remedy
		}
		if raw := rawUnit(typ, cfg.ints); raw != "" && !used.Suppressed(pass, "units", gd.Doc, ts.Doc, ts.Comment) {
			report(pass, ts.Type, "exported type "+ts.Name.Name, raw)
		}
	}
}

// checkValues reports exported variables and constants of a raw type.
// Untyped constants are fine: they take the unit of where they are used.
func checkValues(pass *analysis.Pass, cfg *config, used *directive.Used, gd *ast.GenDecl, vs *ast.ValueSpec) {
	for _, id := range vs.Names {
		obj := pass.TypesInfo.Defs[id]
		if !id.IsExported() || obj == nil {
			continue
		}
		if b, ok := obj.Type().(*types.Basic); ok && b.Info()&types.IsUntyped != 0 {
			continue
		}
		if raw := rawUnit(obj.Type(), cfg.ints); raw != "" && !used.Suppressed(pass, "units", gd.Doc, vs.Doc, vs.Comment) {
			report(pass, id, "exported "+gd.Tok.String()+" "+id.Name, raw)
		}
	}
}

func anyExported(ids []*ast.Ident) bool {
	for _, id := range ids {
		if id.IsExported() {
			return true
		}
	}
	return false
}

// exportedRecv reports whether a method receiver's base type is exported.
func exportedRecv(fl *ast.FieldList) bool {
	if len(fl.List) == 0 {
		return false
	}
	e := fl.List[0].Type
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		case *ast.Ident:
			return x.IsExported()
		default:
			return false
		}
	}
}

// rawUnit returns the name of the raw numeric type found in t (looking
// through slices, arrays, pointers, maps, channels, function types and the
// exported fields of unnamed structs), or "" if there is none.
// Byte slices and arrays are data, not quantities, so they never count.
func rawUnit(t types.Type, ints bool) string {
	switch t := types.Unalias(t).(type) {
	case *types.Basic:
		info := t.Info()
		if info&types.IsFloat != 0 || (ints && info&types.IsInteger != 0) {
			return t.Name()
		}
	case *types.Slice:
		if isByte(t.Elem()) {
			return ""
		}
		return rawUnit(t.Elem(), ints)
	case *types.Array:
		if isByte(t.Elem()) {
			return ""
		}
		return rawUnit(t.Elem(), ints)
	case *types.Pointer:
		return rawUnit(t.Elem(), ints)
	case *types.Map:
		if r := rawUnit(t.Key(), ints); r != "" {
			return r
		}
		return rawUnit(t.Elem(), ints)
	case *types.Chan:
		return rawUnit(t.Elem(), ints)
	case *types.Signature:
		for _, vars := range []*types.Tuple{t.Params(), t.Results()} {
			for v := range vars.Variables() {
				if r := rawUnit(v.Type(), ints); r != "" {
					return r
				}
			}
		}
	case *types.Struct:
		for f := range t.Fields() {
			if !f.Exported() {
				continue
			}
			if r := rawUnit(f.Type(), ints); r != "" {
				return r
			}
		}
	}
	return ""
}

// isByte reports whether t is byte (uint8).
func isByte(t types.Type) bool {
	b, ok := types.Unalias(t).(*types.Basic)
	return ok && b.Kind() == types.Uint8
}
