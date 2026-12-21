package cirepro

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseJUnit(t *testing.T) {
	result, err := parseJUnit([]byte(`<testsuite>
      <testcase name="sum.valid" status="run"><system-out>7</system-out></testcase>
      <testcase name="sum.regression+case" status="fail">
        <failure message="Wrong result">Expected 8</failure>
        <system-out>Got 7</system-out>
      </testcase>
      <testcase name="sum.disabled" status="notrun"><skipped/></testcase>
    </testsuite>`))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.failures) != 1 || !hasFailure(result.failures, "sum.regression+case") ||
		!result.tests["sum.valid"] || result.tests["sum.disabled"] {
		t.Fatalf("unexpected result: %#v", result)
	}
	if !strings.Contains(result.failures[0].Detail, "Got 7") {
		t.Fatal("recorded test output was lost")
	}
}

func testManifest() manifest {
	return manifest{
		Version:  1,
		Platform: platform,
		Commit:   strings.Repeat("a", 40),
		Config:   runConfig{Image: defaultImage, ProjectDir: "src/cpp", BuildType: "Debug"},
		Failures: []Failure{{Name: "sum.regression+case", Detail: "Compiler reported <missing>"}},
	}
}

func TestManifestRejectsUnsupportedValues(t *testing.T) {
	cases := map[string]func(*manifest){
		"relative parent":             func(m *manifest) { m.Config.ProjectDir = "../src" },
		"mutable image":               func(m *manifest) { m.Config.Image = "gcc:latest" },
		"other architecture":          func(m *manifest) { m.Platform = "linux/arm64" },
		"multiple names in one field": func(m *manifest) { m.Failures[0].Name = "one\ntwo" },
		"duplicate name":              func(m *manifest) { m.Failures = append(m.Failures, m.Failures[0]) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := testManifest()
			mutate(&m)
			if err := m.validate(); err == nil {
				t.Fatal("invalid manifest was accepted")
			}
		})
	}
}

func TestBundleRoundTripAndNoClobber(t *testing.T) {
	out := filepath.Join(t.TempDir(), "bundle")
	before := testManifest()
	if err := writeBundle(out, before); err != nil {
		t.Fatal(err)
	}
	after, err := readManifest(filepath.Join(out, "repro.json"))
	if err != nil {
		t.Fatal(err)
	}
	if after.Commit != before.Commit || after.Config != before.Config || len(after.Failures) != 1 || after.Failures[0] != before.Failures[0] {
		t.Fatalf("unexpected manifest: %#v", after)
	}
	page, err := os.ReadFile(filepath.Join(out, "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), "Compiler reported &lt;missing&gt;") {
		t.Fatal("the HTML report did not render test output as text")
	}
	if err := writeBundle(out, before); err == nil {
		t.Fatal("existing bundle was overwritten")
	}
}

func TestOutputScrubsCommonCredentialLines(t *testing.T) {
	result := summarize("expected 8, got 7\nAuthorization: placeholder-auth\npassword = placeholder-secret\n")
	if strings.Contains(result, "placeholder-") || !strings.Contains(result, "expected 8, got 7") {
		t.Fatalf("unexpected diagnostics: %q", result)
	}
}

func TestRunnerSelectionAndLegacyCTest(t *testing.T) {
	legacy := testManifest()
	if legacy.Config.defaultImage() != defaultImage || legacy.Config.runnerName() != "ctest" {
		t.Fatal("a manifest without a runner must select CTest")
	}
	m := testManifest()
	m.Config = runConfig{Runner: "node", ProjectDir: ".", Image: nodeImage}
	m.Failures[0].Name = "test/sum.test.cjs"
	if err := m.validate(); err != nil {
		t.Fatal(err)
	}
	m.Failures[0].Name = "../outside.test.cjs"
	if err := m.validate(); err == nil {
		t.Fatal("Node replay accepted a path outside the recorded project")
	}
}

func TestAdapterResults(t *testing.T) {
	config := runConfig{Runner: "node"}
	result, err := parseAdapterResults(config, []byte(`{"tests":[
      {"name":"passes.test.cjs","status":"passed"},
      {"name":"fails.test.cjs","status":"failed","detail":"Incorrect total"},
      {"name":"skips.test.cjs","status":"skipped"}
    ]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.failures) != 1 || result.failures[0].Name != "fails.test.cjs" ||
		!result.tests["passes.test.cjs"] || result.tests["skips.test.cjs"] {
		t.Fatalf("unexpected test result: %#v", result)
	}
}
