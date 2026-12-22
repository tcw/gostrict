// Package purity enforces that packages marked //strict:pure contain only
// deterministic, side-effect-free code: no I/O, no clock, no randomness, no
// goroutines and no mutable global state.
package purity

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"reflect"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/tcw/gostrict/internal/directive"
)

const doc = `enforce side-effect-free code in //strict:pure packages

In a package whose file header contains the line

	//strict:pure

this analyzer reports:

  - imports of standard packages that do I/O, read ambient state or add
    concurrency (os, net, net/http, log, context, sync, math/rand, ...);
  - imports of non-standard packages that are not themselves marked
    //strict:pure (unless listed in -allow);
  - uses of functions that read the clock, write to stdout or read files
    (time.Now, fmt.Println, filepath.Glob, template.ParseFiles, ...), called
    or passed as values, in functions and in package-level initializers;
  - go statements;
  - package-level variables, except error sentinels and blank (_) assertions.

This approximates an effect system at package granularity: the pure core
holds the domain rules, and a thin shell package around it does the I/O.
Test files are not checked. Suppress a single finding with
//strict:allow purity <reason> in the doc comment of the declaration.`

// Analyzer is the purity analyzer.
//
//nolint:gochecknoglobals // analysis.Analyzer values are package-level by convention; drivers compare them by pointer.
var Analyzer = newAnalyzer()

// contractPkg is always allowed: contracts panic, but do no I/O.
const contractPkg = "github.com/tcw/gostrict/contract"

type config struct {
	allow string // comma-separated import path prefixes treated as pure
}

func newAnalyzer() *analysis.Analyzer {
	cfg := &config{}
	a := &analysis.Analyzer{
		Name:       "purity",
		Doc:        doc,
		FactTypes:  []analysis.Fact{new(isPure)},
		ResultType: reflect.TypeFor[*directive.Used](),
	}
	a.Flags.StringVar(&cfg.allow, "allow", cfg.allow, "comma-separated import path prefixes to treat as pure, besides gostrict's contract package (e.g. third-party geometry libraries)")
	a.Run = func(pass *analysis.Pass) (any, error) { return run(pass, cfg) }
	return a
}

// isPure is the package fact exported by every //strict:pure package, so
// that importing packages can verify their dependencies.
type isPure struct{}

func (*isPure) AFact()         {}
func (*isPure) String() string { return "pure" }

type forbidden struct {
	path   string
	prefix bool // also forbid sub-packages
	why    string
}

// forbiddenStd lists standard library packages a pure package may not import.
func forbiddenStd() []forbidden {
	return []forbidden{
		{"os", true, "file system, environment and process I/O"},
		{"net", false, "network I/O"},
		{"net/http", true, "network I/O"},
		{"net/rpc", true, "network I/O"},
		{"net/smtp", true, "network I/O"},
		{"net/textproto", true, "network I/O"},
		{"io/ioutil", true, "file system I/O"},
		{"io/fs", true, "file system I/O"},
		{"syscall", true, "system calls"},
		{"log", true, "logging is output"},
		{"database/sql", true, "database I/O"},
		{"math/rand", true, "nondeterminism"},
		{"crypto/rand", true, "nondeterminism"},
		{"context", true, "cancellation and deadlines belong to the shell"},
		{"sync", true, "shared mutable state and concurrency"},
		{"runtime", true, "runtime introspection"},
		{"unsafe", true, "unchecked memory access"},
		{"plugin", true, "dynamic loading"},
		{"go/build", false, "reads the file system and environment"},
		{"expvar", true, "global mutable state"},
	}
}

// forbiddenCalls maps package path and function name (Type.Method for
// methods) to the reason it is impure.
func forbiddenCalls() map[string]map[string]string {
	clock := "reads the clock; take the time as a parameter"
	timer := "depends on wall-clock time; schedule work in the shell"
	stdout := "writes to stdout; return values (or take an io.Writer) instead"
	stdin := "reads stdin; take the input as a parameter"
	files := "reads the file system; read the files in the shell and pass the data in"
	network := "does network I/O; move it to the shell"
	templates := map[string]string{
		"ParseFiles": files, "ParseGlob": files,
		"Template.ParseFiles": files, "Template.ParseGlob": files,
	}
	return map[string]map[string]string{
		"time": {
			"Now": clock, "Since": clock, "Until": clock,
			"Sleep": timer, "After": timer, "AfterFunc": timer, "Tick": timer,
			"NewTimer": timer, "NewTicker": timer, "LoadLocation": files,
		},
		"path/filepath": {
			"Abs": "reads the working directory; pass absolute paths in", "EvalSymlinks": files,
			"Glob": files, "Walk": files, "WalkDir": files,
		},
		"text/template":   templates,
		"html/template":   templates,
		"go/parser":       {"ParseDir": files},
		"archive/zip":     {"OpenReader": files},
		"debug/buildinfo": {"ReadFile": files},
		"debug/elf":       {"Open": files},
		"debug/macho":     {"Open": files, "OpenFat": files},
		"debug/pe":        {"Open": files},
		"debug/plan9obj":  {"Open": files},
		"mime":            {"TypeByExtension": files, "ExtensionsByType": files},
		"crypto/x509":     {"SystemCertPool": files},
		"crypto/tls": {
			"LoadX509KeyPair": files, "Dial": network, "DialWithDialer": network,
			"Listen": network, "Dialer.Dial": network, "Dialer.DialContext": network,
		},
		"hash/maphash": {"MakeSeed": "is random; take the seed as a parameter"},
		"fmt": {
			"Print": stdout, "Printf": stdout, "Println": stdout,
			"Scan": stdin, "Scanf": stdin, "Scanln": stdin,
		},
	}
}

type checker struct {
	pass  *analysis.Pass
	used  *directive.Used
	allow []string
	calls map[string]map[string]string
}

func run(pass *analysis.Pass, cfg *config) (any, error) {
	used := directive.NewUsed()
	if !directive.Package(pass.Files, "pure") {
		return used, nil
	}
	pass.ExportPackageFact(new(isPure))
	c := &checker{pass: pass, used: used, allow: []string{contractPkg}, calls: forbiddenCalls()}
	for _, p := range strings.Split(cfg.allow, ",") {
		if p = strings.TrimSpace(p); p != "" {
			c.allow = append(c.allow, p)
		}
	}
	for _, f := range pass.Files {
		if strings.HasSuffix(pass.Fset.Position(f.Pos()).Filename, "_test.go") {
			continue
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				c.genDecl(d)
			case *ast.FuncDecl:
				c.funcDecl(d)
			}
		}
	}
	return used, nil
}

func (c *checker) genDecl(gd *ast.GenDecl) {
	for _, s := range gd.Specs {
		if is, ok := s.(*ast.ImportSpec); ok {
			c.importSpec(gd, is)
		}
		if vs, ok := s.(*ast.ValueSpec); ok && gd.Tok == token.VAR {
			c.globalVar(gd, vs)
		}
	}
}

func (c *checker) importSpec(gd *ast.GenDecl, is *ast.ImportSpec) {
	path, err := strconv.Unquote(is.Path.Value)
	if err != nil || c.allowed(path) {
		return
	}
	var msg string
	if isStd(path) {
		for _, f := range forbiddenStd() {
			if path == f.path || (f.prefix && strings.HasPrefix(path, f.path+"/")) {
				msg = fmt.Sprintf("imports %q (%s); move this to the shell package and pass the data in as values", path, f.why)
				break
			}
		}
	} else if !c.importedIsPure(path) {
		msg = fmt.Sprintf("imports %q, which is not marked //strict:pure; mark it pure if it has no side effects, list it in -purity.allow, or move the dependency to the shell", path)
	}
	if msg == "" || c.used.Suppressed(c.pass, "purity", gd.Doc, is.Doc, is.Comment) {
		return
	}
	c.pass.ReportRangef(is, "package %s is //strict:pure but %s", c.pass.Pkg.Name(), msg)
}

func (c *checker) importedIsPure(path string) bool {
	for _, p := range c.pass.Pkg.Imports() {
		if p.Path() == path {
			return c.pass.ImportPackageFact(p, new(isPure))
		}
	}
	return false
}

func (c *checker) allowed(path string) bool {
	for _, a := range c.allow {
		if path == a || strings.HasPrefix(path, a+"/") {
			return true
		}
	}
	return false
}

// isStd reports whether path looks like a standard library package: its
// first element contains no dot.
func isStd(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

func (c *checker) globalVar(gd *ast.GenDecl, vs *ast.ValueSpec) {
	for _, v := range vs.Values {
		c.uses(v, c.reporter("package-level var "+vs.Names[0].Name, gd.Doc, vs.Doc, vs.Comment))
	}
	for _, id := range vs.Names {
		if id.Name == "_" {
			continue
		}
		obj := c.pass.TypesInfo.Defs[id]
		if obj == nil || isErrorType(obj.Type()) {
			continue
		}
		if c.used.Suppressed(c.pass, "purity", gd.Doc, vs.Doc, vs.Comment) {
			return
		}
		c.pass.ReportRangef(id, "package %s is //strict:pure but declares package-level var %s, which is mutable global state; use a const, a func returning the value, or pass it in", c.pass.Pkg.Name(), id.Name)
	}
}

func isErrorType(t types.Type) bool {
	errType, ok := types.Universe.Lookup("error").Type().Underlying().(*types.Interface)
	return ok && types.Implements(t, errType)
}

func (c *checker) funcDecl(fd *ast.FuncDecl) {
	if fd.Body != nil {
		c.uses(fd.Body, c.reporter(fd.Name.Name, fd.Doc))
	}
}

type reportFunc func(n ast.Node, format string, args ...any)

// reporter returns a function that reports findings in the declaration
// called name, unless one of docs suppresses them.
func (c *checker) reporter(name string, docs ...*ast.CommentGroup) reportFunc {
	return func(n ast.Node, format string, args ...any) {
		if !c.used.Suppressed(c.pass, "purity", docs...) {
			c.pass.ReportRangef(n, "package %s is //strict:pure but %s %s", c.pass.Pkg.Name(), name, fmt.Sprintf(format, args...))
		}
	}
}

// uses reports go statements and uses of forbidden functions under root,
// whether they are called or used as values (f := time.Now).
func (c *checker) uses(root ast.Node, report reportFunc) {
	called := map[*ast.Ident]bool{}
	ast.Inspect(root, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			report(n, "starts a goroutine; concurrency belongs in the shell, keep the core sequential")
		case *ast.CallExpr:
			switch fun := ast.Unparen(n.Fun).(type) {
			case *ast.Ident:
				called[fun] = true
			case *ast.SelectorExpr:
				called[fun.Sel] = true
			}
		case *ast.Ident:
			verb := "uses"
			if called[n] {
				verb = "calls"
			}
			c.ident(n, verb, report)
		}
		return true
	})
}

func (c *checker) ident(id *ast.Ident, verb string, report reportFunc) {
	switch obj := c.pass.TypesInfo.Uses[id].(type) {
	case *types.Builtin:
		if obj.Name() == "print" || obj.Name() == "println" {
			report(id, "calls %s, which writes to stderr; return values instead", obj.Name())
		}
	case *types.Func:
		if obj.Pkg() == nil {
			return
		}
		if why, ok := c.calls[obj.Pkg().Path()][funcKey(obj)]; ok {
			report(id, "%s %s.%s, which %s", verb, obj.Pkg().Name(), funcKey(obj), why)
		}
	}
}

// funcKey returns the name of a function, or Type.Method for a method, so
// that time.Time.After is not taken for time.After.
func funcKey(fn *types.Func) string {
	recv := fn.Signature().Recv()
	if recv == nil {
		return fn.Name()
	}
	t := types.Unalias(recv.Type())
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}
	if named, ok := t.(*types.Named); ok {
		return named.Obj().Name() + "." + fn.Name()
	}
	return "?." + fn.Name() // a method of an unnamed interface
}
