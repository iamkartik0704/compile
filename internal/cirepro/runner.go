package cirepro

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	maxResults = 8 << 20
	maxLog     = 64 << 10
	maxArchive = 512 << 20
)

var commitPattern = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

func resolveCommit(ctx context.Context, repo, ref string) (string, error) {
	raw, err := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}").Output()
	if err != nil {
		return "", fmt.Errorf("commit %q is unavailable in the checkout; use a trusted clone containing that commit: %w", ref, err)
	}
	commit := strings.TrimSpace(string(raw))
	if !commitPattern.MatchString(commit) || (ref != "HEAD" && ref != commit) {
		return "", errors.New("Git did not resolve the expected full commit ID")
	}
	return commit, nil
}

//go:embed adapters/unittest.py
var pythonAdapter string

//go:embed adapters/node.cjs
var nodeAdapter string

const unpackSource = `
mkdir /work/source
tar --no-same-owner --no-same-permissions -xf - -C /work/source >&2 || exit 20
`

const pythonScript = unpackSource + `
cd "/work/source/$1"
exec python -B -c "$4" "$3"
`

const nodeScript = unpackSource + `
cd "/work/source/$1"
printf '%s\n' "$4" > /tmp/compile-test-adapter.cjs
exec node /tmp/compile-test-adapter.cjs "$3"
`

const ctestScript = unpackSource + `
cmake -S "/work/source/$1" -B /work/build "-DCMAKE_BUILD_TYPE=$2" >&2 || exit 21
cmake --build /work/build --parallel 2 >&2 || exit 22
selection=$3
set -- --test-dir /work/build --output-junit /work/ctest.xml --output-on-failure --no-tests=error --parallel 1
if [ -n "$selection" ]; then
    set -- "$@" -R "$selection"
fi
status=0
ctest "$@" >&2 || status=$?
test -s /work/ctest.xml || exit 23
cat /work/ctest.xml
exit "$status"
`

type suiteResult struct {
	failures []Failure
	tests    map[string]bool
}

func runSuite(ctx context.Context, repo, commit string, config runConfig, selected string) (suiteResult, error) {
	archive, err := os.CreateTemp("", "compile-ctest-source-*.tar")
	if err != nil {
		return suiteResult{}, err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()

	git := exec.CommandContext(ctx, "git", "-C", repo, "archive", "--format=tar", commit)
	git.Stdout = archive
	git.Stderr = &limitedBuffer{limit: maxLog}
	if err := git.Run(); err != nil {
		return suiteResult{}, fmt.Errorf("cannot archive committed sources: %w", err)
	}
	info, err := archive.Stat()
	if err != nil {
		return suiteResult{}, err
	}
	if info.Size() > maxArchive {
		return suiteResult{}, errors.New("the committed source archive exceeds 512 MiB")
	}
	if _, err := archive.Seek(0, 0); err != nil {
		return suiteResult{}, err
	}

	return runArchiveSuite(ctx, archive, config, selected, nil)
}

func runArchiveSuite(ctx context.Context, archive io.Reader, config runConfig, selected string, target *localDocker) (suiteResult, error) {
	script, adapter := ctestScript, ""
	selection := selected
	switch config.runnerName() {
	case "go":
		script = goScript
		selection, adapter = goTarget(selected)
	case "rust":
		script = rustScript
	case "python":
		script, adapter = pythonScript, pythonAdapter
	case "node":
		script, adapter = nodeScript, nodeAdapter
	default:
		if selected != "" {
			selection = "^" + regexp.QuoteMeta(selected) + "$"
		}
	}
	name := "compile-ctest-" + strings.ToLower(rand.Text())
	args := []string{"run", "--rm", "--interactive",
		"--name", name, "--platform", platform,
		"--network", "none", "--read-only", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--user", "65532:65532",
		"--pids-limit", "256", "--memory", "3g", "--cpus", "2",
		"--tmpfs", "/work:rw,exec,nosuid,nodev,size=2g,mode=1777",
		"--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=512m,mode=1777",
		"--env", "HOME=/tmp", "--env", "LANG=C.UTF-8",
		"--entrypoint", "/bin/sh", config.Image, "-ceu", script, "compile-repro",
		config.ProjectDir, config.BuildType, selection, adapter}
	docker := target.command(ctx, args...)
	stdout := &limitedBuffer{limit: maxResults}
	stderr := &limitedBuffer{limit: maxLog}
	docker.Stdout, docker.Stderr, docker.Stdin = stdout, stderr, archive
	runErr := docker.Run()
	if ctx.Err() != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = target.command(cleanup, "rm", "--force", name).Run()
		return suiteResult{}, fmt.Errorf("container test run stopped: %w", ctx.Err())
	}
	if stdout.truncated {
		return suiteResult{}, errors.New("structured test results exceeded 8 MiB")
	}
	if stdout.data.Len() == 0 {
		return suiteResult{}, fmt.Errorf("%s could not produce a test result: %v\n%s", config.runnerLabel(), runErr, diagnostic(stderr.data.String()))
	}
	var result suiteResult
	var err error
	switch config.runnerName() {
	case "ctest":
		result, err = parseJUnit(stdout.data.Bytes())
	case "go":
		result, err = parseGoResults(stdout.data.Bytes())
	case "rust":
		result, err = parseRustResults(stdout.data.Bytes())
	default:
		result, err = parseAdapterResults(config, stdout.data.Bytes())
	}
	if err != nil {
		return suiteResult{}, err
	}
	if (runErr == nil) != (len(result.failures) == 0) {
		return suiteResult{}, fmt.Errorf("%s exit status and recorded results disagree: %v\n%s", config.runnerLabel(), runErr, diagnostic(stderr.data.String()))
	}
	return result, nil
}

func parseAdapterResults(config runConfig, raw []byte) (suiteResult, error) {
	var parsed struct {
		Tests []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Detail string `json:"detail"`
		} `json:"tests"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return suiteResult{}, fmt.Errorf("read %s results: %w", config.runnerLabel(), err)
	}
	result := suiteResult{tests: make(map[string]bool)}
	for _, item := range parsed.Tests {
		if !config.validateSelection(item.Name) {
			return suiteResult{}, fmt.Errorf("%s returned an unsupported selection", config.runnerLabel())
		}
		if _, duplicate := result.tests[item.Name]; duplicate {
			return suiteResult{}, fmt.Errorf("duplicate test result for %q", item.Name)
		}
		switch item.Status {
		case "passed", "skipped":
			result.tests[item.Name] = item.Status == "passed"
		case "failed":
			result.tests[item.Name] = true
			result.failures = append(result.failures, Failure{Name: item.Name, Detail: summarize(item.Detail)})
		default:
			return suiteResult{}, fmt.Errorf("invalid test status for %q", item.Name)
		}
	}
	return result.checkRan(config.runnerLabel())
}

func (result suiteResult) checkRan(runner string) (suiteResult, error) {
	for _, ran := range result.tests {
		if ran {
			return result, nil
		}
	}
	return suiteResult{}, fmt.Errorf("%s did not run any tests", runner)
}

type junitCase struct {
	Name    string `xml:"name,attr"`
	Status  string `xml:"status,attr"`
	Failure *struct {
		Message string `xml:"message,attr"`
		Text    string `xml:",chardata"`
	} `xml:"failure"`
	Error *struct {
		Text string `xml:",chardata"`
	} `xml:"error"`
	Skipped     *struct{} `xml:"skipped"`
	Output      string    `xml:"system-out"`
	Diagnostics string    `xml:"system-err"`
}

func parseJUnit(raw []byte) (suiteResult, error) {
	var suite struct {
		XMLName xml.Name    `xml:"testsuite"`
		Cases   []junitCase `xml:"testcase"`
	}
	if err := xml.Unmarshal(raw, &suite); err != nil {
		return suiteResult{}, fmt.Errorf("read CTest JUnit report: %w", err)
	}
	result := suiteResult{tests: make(map[string]bool)}
	for _, test := range suite.Cases {
		if !validTestName(test.Name) {
			return suiteResult{}, errors.New("CTest returned an unsupported test name")
		}
		if _, duplicate := result.tests[test.Name]; duplicate {
			return suiteResult{}, fmt.Errorf("CTest returned multiple results named %q", test.Name)
		}
		result.tests[test.Name] = test.Skipped == nil && test.Status != "notrun"
		if !result.tests[test.Name] {
			continue
		}
		if test.Failure != nil || test.Error != nil || test.Status == "fail" {
			parts := []string{test.Output, test.Diagnostics}
			if test.Failure != nil {
				parts = append(parts, test.Failure.Message, test.Failure.Text)
			}
			if test.Error != nil {
				parts = append(parts, test.Error.Text)
			}
			result.failures = append(result.failures, Failure{
				Name:   test.Name,
				Detail: summarize(strings.Join(parts, "\n")),
			})
		}
	}
	return result.checkRan("CTest")
}

type limitedBuffer struct {
	data      bytes.Buffer
	limit     int
	truncated bool
}

func (buffer *limitedBuffer) Write(p []byte) (int, error) {
	size := len(p)
	remaining := buffer.limit - buffer.data.Len()
	if len(p) > remaining {
		buffer.truncated = true
		p = p[:remaining]
	}
	_, _ = buffer.data.Write(p)
	return size, nil
}

var credentialLine = regexp.MustCompile(`(?im)(\b(?:authorization|password|passwd|secret|token|api[_ -]?key)\b\s*[:=]\s*)[^\r\n]+`)

func summarize(s string) string {
	text := strings.TrimSpace(credentialLine.ReplaceAllString(s, "${1}[redacted]"))
	runes := []rune(text)
	if len(runes) > 1000 {
		text = string(runes[:1000]) + "\n[Output shortened]"
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func diagnostic(s string) string {
	cleaned := summarize(s)
	if cleaned == "" {
		return "No detailed output recorded."
	}
	// Avoid letting output from the test be interpreted as a GitHub workflow command.
	return "| " + strings.ReplaceAll(cleaned, "\n", "\n| ")
}
