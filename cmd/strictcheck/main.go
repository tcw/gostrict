// Command strictcheck runs every check on a Go module and prints one JSON
// report: compile errors, analyzer findings and failing tests, all in the
// same shape. Nothing else needs to be installed.
//
//	strictcheck [flags] [packages]      (default ./...)
//
// The exit code is 0 when everything passes, 1 when there are findings or a
// step failed, and 2 for usage errors.
//
// Steps, in order:
//
//	compile   load and type-check all packages, tests included
//	analyze   gostrict analyzers (argswap, units, purity, contracts,
//	          directives), plus the go vet suite unless -vet off
//	format    files gofmt would change
//	tidy      go.mod and go.sum changes go mod tidy would make
//	review    changes since the default branch that weaken checks (advisory)
//	test      go test -json, with the race detector and in shuffled order
//	coverage  changed functions that no test runs (advisory)
//
// When compile fails, the later steps are skipped: fix those errors first.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/appends"
	"golang.org/x/tools/go/analysis/passes/assign"
	"golang.org/x/tools/go/analysis/passes/atomic"
	"golang.org/x/tools/go/analysis/passes/bools"
	"golang.org/x/tools/go/analysis/passes/composite"
	"golang.org/x/tools/go/analysis/passes/copylock"
	"golang.org/x/tools/go/analysis/passes/defers"
	"golang.org/x/tools/go/analysis/passes/directive"
	"golang.org/x/tools/go/analysis/passes/errorsas"
	"golang.org/x/tools/go/analysis/passes/httpresponse"
	"golang.org/x/tools/go/analysis/passes/ifaceassert"
	"golang.org/x/tools/go/analysis/passes/loopclosure"
	"golang.org/x/tools/go/analysis/passes/lostcancel"
	"golang.org/x/tools/go/analysis/passes/nilfunc"
	"golang.org/x/tools/go/analysis/passes/nilness"
	"golang.org/x/tools/go/analysis/passes/printf"
	"golang.org/x/tools/go/analysis/passes/shift"
	"golang.org/x/tools/go/analysis/passes/sigchanyzer"
	"golang.org/x/tools/go/analysis/passes/slog"
	"golang.org/x/tools/go/analysis/passes/stdmethods"
	"golang.org/x/tools/go/analysis/passes/stdversion"
	"golang.org/x/tools/go/analysis/passes/stringintconv"
	"golang.org/x/tools/go/analysis/passes/structtag"
	"golang.org/x/tools/go/analysis/passes/testinggoroutine"
	"golang.org/x/tools/go/analysis/passes/tests"
	"golang.org/x/tools/go/analysis/passes/timeformat"
	"golang.org/x/tools/go/analysis/passes/unmarshal"
	"golang.org/x/tools/go/analysis/passes/unreachable"
	"golang.org/x/tools/go/analysis/passes/unsafeptr"
	"golang.org/x/tools/go/analysis/passes/unusedresult"
	"golang.org/x/tools/go/analysis/passes/unusedwrite"
	"golang.org/x/tools/go/analysis/passes/waitgroup"

	"github.com/tcw/gostrict/analyzer/argswap"
	"github.com/tcw/gostrict/analyzer/contracts"
	"github.com/tcw/gostrict/analyzer/directives"
	"github.com/tcw/gostrict/analyzer/purity"
	"github.com/tcw/gostrict/analyzer/units"
)

func strictAnalyzers() []*analysis.Analyzer {
	return []*analysis.Analyzer{argswap.Analyzer, units.Analyzer, purity.Analyzer, contracts.Analyzer, directives.Analyzer}
}

// vetAnalyzers is the go vet suite plus nilness and unusedwrite.
func vetAnalyzers() []*analysis.Analyzer {
	return []*analysis.Analyzer{
		appends.Analyzer, assign.Analyzer, atomic.Analyzer, bools.Analyzer,
		composite.Analyzer, copylock.Analyzer, defers.Analyzer, directive.Analyzer,
		errorsas.Analyzer, httpresponse.Analyzer, ifaceassert.Analyzer,
		loopclosure.Analyzer, lostcancel.Analyzer, nilfunc.Analyzer, nilness.Analyzer,
		printf.Analyzer, shift.Analyzer, sigchanyzer.Analyzer, slog.Analyzer,
		stdmethods.Analyzer, stdversion.Analyzer, stringintconv.Analyzer,
		structtag.Analyzer, testinggoroutine.Analyzer, tests.Analyzer,
		timeformat.Analyzer, unmarshal.Analyzer, unreachable.Analyzer,
		unsafeptr.Analyzer, unusedresult.Analyzer, unusedwrite.Analyzer,
		waitgroup.Analyzer,
	}
}

// allSteps lists the steps in the order they run.
func allSteps() []string {
	return []string{"compile", "analyze", "format", "tidy", "review", "test", "coverage"}
}

type options struct {
	dir      string
	steps    []string
	format   string
	max      int
	short    bool
	race     bool
	vet      string
	base     string
	review   string
	coverage string
	timeout  time.Duration
	patterns []string
}

func main() {
	os.Exit(realMain(os.Args[1:], os.Stdout, os.Stderr))
}

func realMain(args []string, stdout, stderr io.Writer) int {
	opts, err := parseFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "strictcheck:", err)
		return 2
	}
	// An interrupt cancels the running commands; a second one ends
	// strictcheck itself at once.
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(sig, stop)
	ctx, cancel := context.WithTimeout(sig, opts.timeout)
	defer cancel()
	rep := check(ctx, opts)
	finalize(rep, opts.max)
	if opts.format == "text" {
		err = writeText(stdout, rep)
	} else {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		err = enc.Encode(rep)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "strictcheck:", err)
		return 2
	}
	if !rep.OK {
		return 1
	}
	return 0
}

func parseFlags(args []string, stderr io.Writer) (options, error) {
	fs := flag.NewFlagSet("strictcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts options
	var steps string
	fs.StringVar(&opts.dir, "C", ".", "run in this directory (the module root)")
	fs.StringVar(&steps, "steps", strings.Join(allSteps(), ","), "comma-separated steps to run")
	fs.StringVar(&opts.format, "format", "json", "output format: json or text")
	fs.IntVar(&opts.max, "max", 200, "maximum findings to print (0 = all); counts still cover everything")
	fs.BoolVar(&opts.short, "short", false, "pass -short to go test")
	fs.BoolVar(&opts.race, "race", true, "run tests with the race detector (needs cgo; skipped when cgo is off)")
	fs.StringVar(&opts.vet, "vet", "on", "run the go vet suite in the analyze step: on, off")
	fs.StringVar(&opts.base, "base", "", "git ref the review step compares with (default: origin/HEAD, else main or master)")
	fs.StringVar(&opts.review, "review", "warn", "review findings: warn (reported, ok unaffected) or fail")
	fs.StringVar(&opts.coverage, "coverage", "warn", "coverage findings: warn (reported, ok unaffected) or fail")
	fs.DurationVar(&opts.timeout, "timeout", 10*time.Minute, "overall time limit")
	// Expose analyzer flags as -<analyzer>.<flag>, like go vet does.
	for _, a := range strictAnalyzers() {
		a.Flags.VisitAll(func(f *flag.Flag) {
			fs.Var(f.Value, a.Name+"."+f.Name, f.Usage)
		})
	}
	fs.Usage = func() {
		_, _ = fmt.Fprintln(fs.Output(), "usage: strictcheck [flags] [packages]\n\nflags:")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return opts, fmt.Errorf("parse flags: %w", err)
	}
	for _, s := range strings.Split(steps, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		if !slices.Contains(allSteps(), s) {
			return opts, fmt.Errorf("unknown step %q (have %s)", s, strings.Join(allSteps(), ", "))
		}
		opts.steps = append(opts.steps, s)
	}
	if opts.format != "json" && opts.format != "text" {
		return opts, fmt.Errorf("unknown format %q", opts.format)
	}
	if opts.vet != "on" && opts.vet != "off" {
		return opts, fmt.Errorf("-vet must be on or off, not %q", opts.vet)
	}
	if opts.review != "warn" && opts.review != "fail" {
		return opts, fmt.Errorf("-review must be warn or fail, not %q", opts.review)
	}
	if opts.coverage != "warn" && opts.coverage != "fail" {
		return opts, fmt.Errorf("-coverage must be warn or fail, not %q", opts.coverage)
	}
	opts.patterns = fs.Args()
	for _, p := range opts.patterns {
		if strings.HasPrefix(p, "-") {
			return opts, fmt.Errorf("flag %s comes after a package; flags go before the packages", p)
		}
	}
	if len(opts.patterns) == 0 {
		opts.patterns = []string{"./..."}
	}
	return opts, nil
}

// moduleRoot returns the absolute form of the -C directory.
func moduleRoot(opts options) rootDir {
	abs, err := filepath.Abs(opts.dir)
	if err != nil {
		abs = opts.dir
	}
	return rootDir(abs)
}

// check runs the selected steps in order and collects their results.
func check(ctx context.Context, opts options) *Report {
	root := moduleRoot(opts)
	want := func(s string) bool { return slices.Contains(opts.steps, s) }
	r := &runner{
		root: root, patterns: opts.patterns, short: opts.short, race: opts.race,
		cover: want("coverage"), base: opts.base, analyzers: strictAnalyzers(),
	}
	if opts.vet == "on" {
		r.analyzers = append(r.analyzers, vetAnalyzers()...)
	}

	rep := &Report{Root: string(root)}
	add := func(s Step, d []Diagnostic) {
		rep.Steps = append(rep.Steps, s)
		rep.Diagnostics = append(rep.Diagnostics, d...)
	}
	steps := map[string]stepFunc{
		"compile": r.compile, "analyze": r.analyze, "format": r.format, "tidy": r.tidy,
		"review": r.review, "test": r.test, "coverage": r.coverage,
	}
	// Advisory steps report findings for a person to look at; with warn
	// they do not fail the run.
	advisory := map[string]bool{"review": opts.review == "warn", "coverage": opts.coverage == "warn"}
	blocked := ""
	for _, name := range allSteps() {
		// compile always runs: every later step needs the loaded packages.
		if name != "compile" && !want(name) {
			continue
		}
		if blocked != "" {
			add(Step{Name: name, Status: statusSkipped, Detail: blocked}, nil)
			continue
		}
		s, d := timed(ctx, name, steps[name])
		if advisory[name] {
			s.Advisory = true
			if s.Status == statusFail {
				s.Status = statusWarn
			}
		}
		add(s, d)
		if name == "compile" && s.Status != statusPass {
			blocked = "compile step did not pass; fix it first"
		}
	}
	return rep
}
