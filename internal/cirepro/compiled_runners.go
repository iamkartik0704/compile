package cirepro

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const goScript = unpackSource + `
cd "/work/source/$1"
export GOTOOLCHAIN=local GOPROXY=off GOCACHE=/tmp/go-build
if [ -n "$3" ]; then
    exec go test -json -count=1 -run "$4" "$3"
fi
exec go test -json -count=1 ./...
`

const rustScript = unpackSource + `
cd "/work/source/$1"
export CARGO_TARGET_DIR=/work/target
if [ -n "$3" ]; then
    set -- "$3" --exact
else
    set --
fi
exec cargo test --locked --offline --lib --color never -- --test-threads=1 "$@"
`

func goTarget(selection string) (pkg, pattern string) {
	pkg, name, _ := strings.Cut(selection, "::")
	if selection == "" {
		return "", ""
	}
	return pkg, "^" + regexp.QuoteMeta(name) + "$"
}

func parseGoResults(raw []byte) (suiteResult, error) {
	result := suiteResult{tests: make(map[string]bool)}
	logs := make(map[string]string)
	failedPackages := make(map[string]bool)
	packagesWithFailure := make(map[string]bool)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), maxResults+1)
	for scanner.Scan() {
		var event struct {
			Action  string
			Package string
			Test    string
			Output  string
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return suiteResult{}, fmt.Errorf("read Go test event: %w", err)
		}
		if event.Action == "build-fail" {
			return suiteResult{}, errors.New("Go could not build a test package")
		}
		if event.Test == "" {
			if event.Action == "fail" {
				failedPackages[event.Package] = true
			}
			continue
		}
		name, _, isSubtest := strings.Cut(event.Test, "/")
		key := event.Package + "::" + name
		if event.Action == "output" && len(logs[key]) < 4096 {
			logs[key] += event.Output[:min(len(event.Output), 4096-len(logs[key]))]
		}
		if isSubtest {
			continue
		}
		switch event.Action {
		case "pass", "skip":
			result.tests[key] = event.Action == "pass"
		case "fail":
			result.tests[key] = true
			packagesWithFailure[event.Package] = true
			result.failures = append(result.failures, Failure{Name: key, Detail: summarize(logs[key])})
		}
	}
	if err := scanner.Err(); err != nil {
		return suiteResult{}, err
	}
	for pkg := range failedPackages {
		if !packagesWithFailure[pkg] {
			return suiteResult{}, fmt.Errorf("Go package %q failed outside a recorded test", pkg)
		}
	}
	return result.checkRan("Go")
}

var rustTestLine = regexp.MustCompile(`(?m)^test (\S+) \.\.\. (ok|FAILED|ignored)(?:, [^\r\n]*)?\r?$`)

func parseRustResults(raw []byte) (suiteResult, error) {
	result := suiteResult{tests: make(map[string]bool)}
	report := string(raw)
	if !strings.Contains(report, "\ntest result:") {
		return suiteResult{}, errors.New("Cargo did not complete a library test run")
	}
	for _, match := range rustTestLine.FindAllStringSubmatch(report, -1) {
		name, status := match[1], match[2]
		result.tests[name] = status != "ignored"
		if status == "FAILED" {
			_, section, _ := strings.Cut(report, "---- "+name+" stdout ----")
			detail, _, _ := strings.Cut(section, "\n---- ")
			detail, _, _ = strings.Cut(detail, "\nfailures:")
			result.failures = append(result.failures, Failure{Name: name, Detail: summarize(detail)})
		}
	}
	return result.checkRan("Rust")
}
