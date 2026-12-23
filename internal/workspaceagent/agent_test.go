package workspaceagent

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"compile-sidecar/internal/cirepro"
)

const broken = "def add(a, b) -> int:\n    return a - b\n"
const fixed = "def add(a, b) -> int:\n    return a + b\n"

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		".gitignore":    "discarded.txt\n",
		".env":          "TEST_SECRET=hidden-test-value\n",
		"discarded.txt": "hidden-ignored-value\n",
		"calc.py":       broken,
		"test_calc.py":  "import unittest\nfrom calc import add\n\nclass Tests(unittest.TestCase):\n    def test_add(self):\n        self.assertEqual(add(2, 3), 5)\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-f", ".env", "calc.py", "test_calc.py", ".gitignore"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

func scripted(t *testing.T, actions []action, inspect func(int, string)) Completer {
	t.Helper()
	step := 0
	return func(_ context.Context, prompt string) (string, error) {
		if step >= len(actions) {
			t.Fatalf("unexpected provider call %d", step+1)
		}
		if strings.Contains(prompt, "hidden-test-value") || strings.Contains(prompt, "hidden-ignored-value") {
			t.Fatal("provider prompt included an excluded file")
		}
		if inspect != nil {
			inspect(step, prompt)
		}
		out, err := json.Marshal(actions[step])
		step++
		return string(out), err
	}
}

func repairActions() []action {
	return []action{
		{Tool: "search", Query: "calc.py"},
		{Tool: "read", Path: "calc.py"},
		{Tool: "test"},
		{Tool: "edit", Path: "calc.py", Search: "a - b", Replacement: "a + b"},
		{Tool: "finish", Summary: "Corrected the addition function."},
	}
}

func checkResult(t *testing.T, result Result, dir string) {
	t.Helper()
	if result.Baseline == nil || result.Baseline.Status != "failed" || result.Verification.Status != "passed" ||
		result.Verification.Executed != 1 || len(result.Edits) != 1 || result.Edits[0].After != fixed {
		t.Fatalf("unexpected repair outcome: %+v", result)
	}
	if current, err := os.ReadFile(filepath.Join(dir, "calc.py")); err != nil || string(current) != broken {
		t.Fatalf("task modified the checkout: %s (%v)", current, err)
	}
}

func TestWorkspaceRepairsInDocker(t *testing.T) {
	if os.Getenv("COMPILE_WORKSPACE_DOCKER_TEST") != "1" {
		t.Skip("set COMPILE_WORKSPACE_DOCKER_TEST=1 to test with local Docker")
	}
	dir := newRepo(t)
	result, err := Run(t.Context(), dir, Request{Task: "Fix adding two numbers", Runner: "auto"},
		scripted(t, repairActions(), func(step int, prompt string) {
			if step == 3 && !strings.Contains(prompt, `"status":"failed"`) {
				t.Fatal("the model did not receive the real failure")
			}
		}), nil)
	if err != nil {
		t.Fatal(err)
	}
	checkResult(t, result, dir)
	t.Logf("Python suite: baseline %d failed, proposed snapshot %d passed", result.Baseline.Failed, result.Verification.Executed)
}

func TestWorkspaceVerifiesLatestProposal(t *testing.T) {
	dir := newRepo(t)
	actions := repairActions()
	actions[3].Replacement = "a * b"
	actions = append(actions,
		action{Tool: "edit", Path: "calc.py", Search: "a * b", Replacement: "a + b"},
		action{Tool: "finish", Summary: "Corrected the addition function."})
	calls := 0
	tests := func(_ context.Context, archive io.Reader, runner, dir string) (cirepro.WorkspaceTestResult, error) {
		if runner != "python" || dir != "." {
			t.Fatalf("unexpected runner: %s at %s", runner, dir)
		}
		tr := tar.NewReader(archive)
		calls++
		want := []string{broken, strings.Replace(broken, "a - b", "a * b", 1), fixed}[calls-1]
		out := cirepro.WorkspaceTestResult{Executed: 1}
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			switch hdr.Name {
			case ".git", ".env", "discarded.txt":
				t.Fatalf("unexpected archive entry %q", hdr.Name)
			case "calc.py":
				actual, err := io.ReadAll(tr)
				if err != nil || string(actual) != want {
					t.Fatalf("test %d ran wrong revision: %s (%v)", calls, actual, err)
				}
				if string(actual) != fixed {
					out.Failures = []cirepro.Failure{{Name: "test_add"}}
				}
			}
		}
		return out, nil
	}
	result, err := run(t.Context(), dir, Request{Task: "Fix the addition bug", Runner: "auto"},
		scripted(t, actions, func(step int, prompt string) {
			if step == 2 {
				if !strings.Contains(prompt, `read result at revision 0 for "calc.py":`) {
					t.Fatal("the read result was not distinguished from a tool call")
				}
				if !strings.Contains(prompt, "def add(a, b) -> int:") {
					t.Fatal("the model did not receive literal source punctuation")
				}
			}
			if (step == 3 || step == 5) && !strings.Contains(prompt, `"status":"failed"`) {
				t.Fatal("the model did not receive the failed run")
			}
		}), nil, tests)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("expected baseline and two proposal test runs, got %d", calls)
	}
	checkResult(t, result, dir)
}

func TestWorkspaceReviewRejectsStaleEdits(t *testing.T) {
	dir := newRepo(t)
	edit := Edit{Path: "calc.py", Before: broken, After: fixed}
	stale := edit
	stale.Before = "outdated file"
	if err := Apply(dir, stale); !errors.Is(err, errStale) {
		t.Fatalf("expected stale edit rejection, got %v", err)
	}
	if err := Apply(dir, edit); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, edit.Path)); err != nil || string(got) != fixed {
		t.Fatalf("approved change was not saved: %s (%v)", got, err)
	}
	newFile := Edit{Path: "nested/new.py", New: true, After: "# added\n"}
	if err := Apply(dir, newFile); err != nil {
		t.Fatal(err)
	}
	if err := Apply(dir, newFile); !errors.Is(err, errStale) {
		t.Fatalf("existing file should reject creation: %v", err)
	}
	for _, name := range []string{"../outside", "/absolute", "C:/Windows/file", ".git/config", ".env", "nested/id_rsa"} {
		if err := Apply(dir, Edit{Path: name, New: true, After: "invalid"}); err == nil {
			t.Fatalf("accepted excluded path %q", name)
		}
	}
}

func TestWorkspaceSnapshotSkipsSymlinks(t *testing.T) {
	dir := newRepo(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("private"), 0o644); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias.txt")
	if err := os.Symlink(outside, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	s, err := capture(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := s.files["alias.txt"]; exists {
		t.Fatal("snapshot included link outside the checkout")
	}
	if err := Apply(dir, Edit{Path: "alias.txt", Before: "private", After: "changed"}); err == nil {
		t.Fatal("review applied an edit through a link")
	}
}
