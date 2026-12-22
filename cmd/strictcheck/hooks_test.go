package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stopHook runs check-before-stop.sh in a repository with a stand-in for
// strictcheck that prints the file report and exits with the code in exit.
type stopHook struct {
	repo, tools string
}

func newStopHook(t *testing.T) stopHook {
	t.Helper()
	for _, tool := range []string{"bash", "git", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	h := stopHook{repo: t.TempDir(), tools: t.TempDir()}
	writeFiles(t, h.repo, map[string]string{"a.go": "package a\n", "testdata/in.txt": "good\n"})
	git(t, h.repo, "init", "-q", "-b", "main")
	git(t, h.repo, "add", ".")
	git(t, h.repo, "commit", "-q", "-m", "base")
	writeFiles(t, h.tools, map[string]string{
		"check.sh": "d=$(dirname \"$0\")\necho run >>\"$d/runs\"\ncat \"$d/report\"\nexit \"$(cat \"$d/exit\")\"\n",
	})
	return h
}

// run returns the hook's exit code, its stderr and whether it ran strictcheck.
func (h stopHook) run(t *testing.T, report, exit string) (int, string, bool) {
	t.Helper()
	runs := filepath.Join(h.tools, "runs")
	_ = os.Remove(runs)
	writeFiles(t, h.tools, map[string]string{"report": report, "exit": exit})
	script, err := filepath.Abs("../../claude-code/hooks/check-before-stop.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", script)
	cmd.Dir = h.repo
	cmd.Env = append(os.Environ(), "CLAUDE_PROJECT_DIR="+h.repo, "STRICTCHECK=bash "+filepath.Join(h.tools, "check.sh"))
	cmd.Stdin = strings.NewReader("{}")
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	err = cmd.Run()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatal(err)
	}
	_, statErr := os.Stat(runs)
	return cmd.ProcessState.ExitCode(), errOut.String(), statErr == nil
}

func TestStopHookCache(t *testing.T) {
	h := newStopHook(t)
	if code, _, ran := h.run(t, "OK\n", "0"); code != 0 || !ran {
		t.Fatalf("first run: code %d, ran %v", code, ran)
	}
	if code, _, ran := h.run(t, "OK\n", "0"); code != 0 || ran {
		t.Errorf("nothing changed: code %d, ran %v, want the remembered result", code, ran)
	}
	writeFiles(t, h.repo, map[string]string{"testdata/in.txt": "broken\n"})
	if code, errOut, ran := h.run(t, "FAIL\n", "1"); code != 2 || !ran || !strings.Contains(errOut, "FAIL") {
		t.Errorf("testdata changed: code %d, ran %v, stderr %q", code, ran, errOut)
	}
	if code, _, ran := h.run(t, "OK\n", "0"); code != 0 || !ran {
		t.Errorf("a failure must not be remembered: code %d, ran %v", code, ran)
	}
	writeFiles(t, h.repo, map[string]string{"testdata/new.txt": "x\n"})
	if _, _, ran := h.run(t, "OK\n", "0"); !ran {
		t.Error("an untracked file did not cause a run")
	}
	git(t, h.repo, "mv", "a.go", "b.go")
	if _, _, ran := h.run(t, "OK\n", "0"); !ran {
		t.Error("a rename did not cause a run")
	}
}

func TestStopHookAdvisoryFindings(t *testing.T) {
	h := newStopHook(t)
	const finding = "a.go:3: [review/suppression] adds a suppression\n"
	code, errOut, _ := h.run(t, finding+"review   warn       1 findings\nOK\n", "0")
	if code != 2 || !strings.Contains(errOut, finding) {
		t.Errorf("new finding: code %d, stderr %q; want it handed to Claude", code, errOut)
	}
	if code, errOut, _ := h.run(t, finding+"OK\n", "0"); code != 0 {
		t.Errorf("same state: code %d, stderr %q", code, errOut)
	}
	writeFiles(t, h.repo, map[string]string{"a.go": "package a\n\n// moved\n"})
	if code, errOut, ran := h.run(t, strings.Replace(finding, ":3:", ":5:", 1)+"OK\n", "0"); code != 0 || !ran {
		t.Errorf("finding only moved: code %d, ran %v, stderr %q", code, ran, errOut)
	}
	writeFiles(t, h.repo, map[string]string{"a.go": "package a\n\n// more\n"})
	if code, _, _ := h.run(t, finding+"b.go:1: [coverage/untested] F was added\nOK\n", "0"); code != 2 {
		t.Errorf("another finding: code %d, want 2", code)
	}
}
