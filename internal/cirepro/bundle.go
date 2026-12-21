package cirepro

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

const maxManifestBytes = 2 << 20

var pinnedImagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*@sha256:[a-f0-9]{64}$`)

type runConfig struct {
	Runner     string `json:"runner,omitempty"`
	Image      string `json:"image"`
	ProjectDir string `json:"projectDir"`
	BuildType  string `json:"buildType,omitempty"`
}

const (
	goImage     = "golang@sha256:d0734662b38262ef9459e5e277c06ecc8764b0e0fe423832aad928f1be565a65"
	rustImage   = "rust@sha256:0a933300da219c824fb1c34a4ffef9a6579eaab7ddbf175c3f8db68ddab345c6"
	pythonImage = "python@sha256:2250ab58be81eeb3fc8bf1aed26c0cf3f3067a82646d2d769e032613e7432d7f"
	nodeImage   = "node@sha256:1e2a191da7ef812346099744c3eabe9206ad21fdde53e9c2f5d2eaa76aeb60e0"
)

func (config runConfig) runnerName() string {
	if config.Runner == "" {
		return "ctest"
	}
	return config.Runner
}

func (config runConfig) defaultImage() string {
	switch config.runnerName() {
	case "go":
		return goImage
	case "rust":
		return rustImage
	case "python":
		return pythonImage
	case "node":
		return nodeImage
	case "ctest":
		return defaultImage
	default:
		return ""
	}
}

func (config runConfig) runnerLabel() string {
	switch config.runnerName() {
	case "go":
		return "Go"
	case "rust":
		return "Rust"
	case "python":
		return "Python unittest"
	case "node":
		return "Node.js"
	default:
		return "CTest"
	}
}

func (config runConfig) validate() error {
	if config.defaultImage() == "" {
		return errors.New("choose ctest, python, node, go or rust for the test runner")
	}
	if len(config.Image) > 512 || !pinnedImagePattern.MatchString(config.Image) {
		return errors.New("use an image reference pinned by a SHA-256 digest")
	}
	if !fs.ValidPath(config.ProjectDir) || len(config.ProjectDir) > 512 ||
		strings.ContainsRune(config.ProjectDir, '\\') || strings.ContainsFunc(config.ProjectDir, unicode.IsControl) {
		return errors.New("project directory must be a clean path relative to the Git checkout")
	}
	if config.runnerName() != "ctest" {
		if config.BuildType != "" {
			return errors.New("build type is available for CTest only")
		}
		return nil
	}
	switch config.BuildType {
	case "Debug", "Release", "RelWithDebInfo", "MinSizeRel":
		return nil
	default:
		return errors.New("choose Debug, Release, RelWithDebInfo or MinSizeRel for the build type")
	}
}

type manifest struct {
	Version  int       `json:"version"`
	Commit   string    `json:"commit"`
	Platform string    `json:"platform"`
	Config   runConfig `json:"config"`
	Failures []Failure `json:"failures"`
}

type Failure struct {
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
}

func validTestName(name string) bool {
	return strings.TrimSpace(name) != "" && len(name) <= 512 && !strings.ContainsFunc(name, unicode.IsControl)
}

func (config runConfig) validateSelection(name string) bool {
	if !validTestName(name) {
		return false
	}
	if config.runnerName() == "go" {
		pkg, test, ok := strings.Cut(name, "::")
		return ok && fs.ValidPath(pkg) && pkg != "." && !strings.HasPrefix(pkg, "-") &&
			!strings.ContainsAny(pkg, " \\@") && test != "" && !strings.ContainsAny(test, "/:")
	}
	if config.runnerName() == "rust" {
		return !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, " \\/")
	}
	if config.runnerName() == "node" {
		return fs.ValidPath(name) && name != "." && !strings.ContainsRune(name, '\\')
	}
	return true
}

func (m manifest) RunnerLabel() string { return m.Config.runnerLabel() }

func (m manifest) validate() error {
	if m.Version != 1 || m.Platform != platform || !commitPattern.MatchString(m.Commit) {
		return errors.New("expected a version 1 Linux x64 replay with a full Git commit")
	}
	if err := m.Config.validate(); err != nil {
		return err
	}
	if len(m.Failures) == 0 || len(m.Failures) > 200 {
		return errors.New("a replay bundle must contain between 1 and 200 test failures")
	}

	seen := make(map[string]bool, len(m.Failures))
	for _, failed := range m.Failures {
		if !m.Config.validateSelection(failed.Name) || seen[failed.Name] || len(failed.Detail) > 4096 {
			return errors.New("the bundle contains invalid or duplicate test details")
		}
		seen[failed.Name] = true
	}
	return nil
}

func readManifest(file string) (manifest, error) {
	var m manifest
	info, err := os.Stat(file)
	if err != nil {
		return m, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxManifestBytes {
		return m, errors.New("choose a regular repro.json file no larger than 2 MiB")
	}
	f, err := os.Open(file)
	if err != nil {
		return m, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return m, err
	}
	if len(raw) > maxManifestBytes {
		return m, errors.New("repro.json exceeds 2 MiB")
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return m, fmt.Errorf("read repro.json: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return m, errors.New("repro.json contains data after the manifest")
	}
	return m, m.validate()
}

func writeBundle(dir string, m manifest) error {
	if err := m.validate(); err != nil {
		return err
	}
	dest, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("bundle directory already exists: %s", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if len(raw)+1 > maxManifestBytes {
		return errors.New("replay manifest exceeds 2 MiB")
	}
	var report bytes.Buffer
	if err := reportTemplate.Execute(&report, m); err != nil {
		return err
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(parent, ".compile-ctest-")
	if err != nil {
		return err
	}
	defer os.Remove(staging)
	jsonFile := filepath.Join(staging, "repro.json")
	pageFile := filepath.Join(staging, "report.html")
	defer os.Remove(jsonFile)
	defer os.Remove(pageFile)
	if err := os.WriteFile(jsonFile, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(pageFile, report.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(staging, dest)
}

var reportTemplate = template.Must(template.New("report").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>CI failure · Compile</title>
<style>
  :root { color-scheme: dark; background: #11161c; color: #eaf1f2; font: 16px/1.55 system-ui, sans-serif; }
  * { box-sizing: border-box; }
  body { margin: 0; padding: clamp(1rem, 4vw, 3rem); }
  main { max-width: 62rem; margin: 0 auto; }
  header { margin-bottom: 1.3rem; }
  h1 { font-size: clamp(1.65rem, 4vw, 2.5rem); letter-spacing: -0.03em; margin: 0.25rem 0; }
  h2 { font-size: 1.1rem; margin: 0 0 0.8rem; }
  p { margin: 0 0 0.55rem; color: #b4c0c8; }
  .brand { color: #8ce3d0; font-size: 0.85rem; font-weight: 650; }
  section { padding: 1rem 1.2rem; margin: 0 0 1rem; border: 1px solid #34424c; border-radius: 0.7rem; background: #171e25; }
  ol, dl { margin: 0; }
  li { margin: 0.55rem 0; }
  dl { display: grid; grid-template-columns: minmax(6rem, 8rem) minmax(0, 1fr); gap: 0.4rem 0.6rem; }
  dt { color: #b4c0c8; }
  dd { margin: 0; overflow-wrap: anywhere; }
  code, pre { font: 0.9rem/1.6 ui-monospace, monospace; overflow-wrap: anywhere; }
  pre { white-space: pre-wrap; padding: 0.65rem; background: #10161b; border-radius: 0.4rem; }
</style>
</head>
<body><main>
  <header><p class="brand">Compile</p><h1>CI failure report</h1><p>Recorded failures and the matching test environment.</p></header>
  <section><h2>Failed selections</h2>
    <ol>{{range .Failures}}<li><code>{{.Name}}</code>{{if .Detail}}<pre>{{.Detail}}</pre>{{end}}</li>{{end}}</ol>
  </section>
  <section><h2>Environment</h2>
    <dl>
      <dt>Git commit</dt><dd><code>{{.Commit}}</code></dd>
      <dt>Platform</dt><dd><code>{{.Platform}}</code></dd>
      <dt>Project</dt><dd><code>{{.Config.ProjectDir}}</code></dd>
      <dt>Runner</dt><dd>{{.RunnerLabel}}</dd>
      {{if .Config.BuildType}}<dt>Build type</dt><dd><code>{{.Config.BuildType}}</code></dd>{{end}}
      <dt>Image digest</dt><dd><code>{{.Config.Image}}</code></dd>
    </dl>
  </section>
  <section><h2>Rerun the first failure</h2>
    <p>In your trusted clone, point the Compile CTest CLI at the downloaded manifest.</p>
    <pre>compile-ctest-repro replay --bundle ./compile-ctest-repro/repro.json</pre>
    <p>Use <code>--test</code> to choose a different selection listed above. Custom images require the same independently verified <code>--image</code> value.</p>
  </section>
</main></body>
</html>
`))
