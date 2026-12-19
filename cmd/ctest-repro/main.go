package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"
)

const (
	defaultImage = "mcr.microsoft.com/devcontainers/cpp@sha256:49a08fb3871da2fd63108773c662e6c739027982215491494995ba12f2fbb29b"
	platform     = "linux/amd64"

	exitTestFailed    = 1
	exitToolError     = 2
	exitNotReproduced = 3
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(stdout, "compile-ctest-repro capture [--runner ctest|python|node] [--repo .] [--project-dir .] [--out compile-ctest-repro]")
		fmt.Fprintln(stdout, "compile-ctest-repro replay --bundle compile-ctest-repro/repro.json [--repo .] [--test NAME]")
		fmt.Fprintln(stdout, "compile-ctest-repro mcp --repo PATH --bundle PATH [--include-output]")
		return 0
	}

	var code int
	var err error
	switch args[0] {
	case "capture":
		code, err = capture(ctx, args[1:], stdout, stderr)
	case "replay":
		code, err = replay(ctx, args[1:], stdout, stderr)
	case "mcp":
		err = serveAgent(ctx, args[1:], stderr)
	default:
		err = fmt.Errorf("unknown command %q; use --help", args[0])
	}
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitToolError
	}
	return code
}

func capture(ctx context.Context, args []string, stdout, stderr io.Writer) (int, error) {
	cli := flag.NewFlagSet("capture", flag.ContinueOnError)
	cli.SetOutput(stderr)
	repo := cli.String("repo", ".", "path to the trusted Git checkout")
	projectDir := cli.String("project-dir", ".", "tracked project directory, relative to repo root")
	runner := cli.String("runner", "ctest", "ctest, python (unittest), or node (node:test)")
	image := cli.String("image", "", "trusted Linux image pinned by digest (defaults to the runner image)")
	buildType := cli.String("build-type", "", "CMake configuration for CTest (default Debug)")
	output := cli.String("out", "compile-ctest-repro", "new directory for the failure bundle")
	includeOutput := cli.Bool("include-output", false, "include bounded, partially redacted failure details in the shareable report")
	if err := parseOptions(cli, args); err != nil {
		return 0, err
	}

	config := runConfig{Runner: *runner, Image: *image, ProjectDir: *projectDir, BuildType: *buildType}
	if config.Runner == "ctest" {
		config.Runner = "" // Keep the original CTest manifest readable by existing CLI builds.
		if config.BuildType == "" {
			config.BuildType = "Debug"
		}
	}
	if config.Image == "" {
		config.Image = config.defaultImage()
	}
	if err := config.validate(); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	commit, err := resolveCommit(ctx, *repo, "HEAD")
	if err != nil {
		return 0, err
	}
	result, err := runSuite(ctx, *repo, commit, config, "")
	if err != nil {
		return 0, err
	}
	if len(result.failures) == 0 {
		fmt.Fprintf(stdout, "%s passed. No failure bundle was created.\n", config.runnerLabel())
		return 0, nil
	}

	for i := range result.failures {
		if !*includeOutput {
			result.failures[i].Detail = ""
		}
	}
	metadata := manifest{
		Version: 1, Commit: commit, Platform: platform, Config: config, Failures: result.failures,
	}
	if err := writeBundle(*output, metadata); err != nil {
		return 0, err
	}
	fmt.Fprintf(stdout, "Captured %d %s failure(s) in %s\n", len(result.failures), config.runnerLabel(), *output)
	return exitTestFailed, nil
}

func replay(ctx context.Context, args []string, stdout, stderr io.Writer) (int, error) {
	cli := flag.NewFlagSet("replay", flag.ContinueOnError)
	cli.SetOutput(stderr)
	repo := cli.String("repo", ".", "path to the trusted Git checkout containing the recorded commit")
	bundle := cli.String("bundle", "compile-ctest-repro/repro.json", "path to the replay manifest")
	test := cli.String("test", "", "exact test name or Node.js file from the bundle; defaults to the first failure")
	image := cli.String("image", "", "independently trusted image; must match the bundle")
	if err := parseOptions(cli, args); err != nil {
		return 0, err
	}

	metadata, err := readManifest(*bundle)
	if err != nil {
		return 0, err
	}
	if err := checkReplayImage(metadata, *image); err != nil {
		return 0, err
	}
	selected, err := selectFailure(metadata, *test)
	if err != nil {
		return 0, err
	}
	result, err := runReplay(ctx, *repo, metadata, selected)
	if err != nil {
		return 0, err
	}
	if result.Status == "reproduced" {
		fmt.Fprintf(stdout, "%q failed again at commit %s.\n", result.Test, result.Commit)
		if result.Detail != "" {
			fmt.Fprintln(stdout, diagnostic(result.Detail))
		}
		return exitTestFailed, nil
	}
	fmt.Fprintf(stdout, "%q passed this time. The recorded failure did not reproduce.\n", result.Test)
	return exitNotReproduced, nil
}

type replayOutcome struct {
	Test   string `json:"test"`
	Commit string `json:"commit"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

func checkReplayImage(metadata manifest, image string) error {
	if image == "" {
		image = metadata.Config.defaultImage()
	}
	if metadata.Config.Image != image {
		return errors.New("the bundle uses a different image; verify its source and pass the exact trusted digest with --image")
	}
	return nil
}

func selectFailure(metadata manifest, selected string) (string, error) {
	if selected == "" {
		return metadata.Failures[0].Name, nil
	}
	if !hasFailure(metadata.Failures, selected) {
		return "", errors.New("choose a failed selection listed in the bundle")
	}
	return selected, nil
}

func runReplay(ctx context.Context, repo string, metadata manifest, selected string) (replayOutcome, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if _, err := resolveCommit(ctx, repo, metadata.Commit); err != nil {
		return replayOutcome{}, err
	}
	result, err := runSuite(ctx, repo, metadata.Commit, metadata.Config, selected)
	if err != nil {
		return replayOutcome{}, err
	}
	outcome := replayOutcome{Test: selected, Commit: metadata.Commit}
	for _, failed := range result.failures {
		if failed.Name == selected {
			outcome.Status = "reproduced"
			outcome.Detail = failed.Detail
			return outcome, nil
		}
	}
	if !result.tests[selected] {
		return replayOutcome{}, fmt.Errorf("%s did not run the recorded selection %q", metadata.Config.runnerLabel(), selected)
	}
	if len(result.failures) > 0 {
		return replayOutcome{}, errors.New("a different test or fixture failed before the recorded failure could be reproduced")
	}
	outcome.Status = "passed"
	return outcome, nil
}

func parseOptions(cli *flag.FlagSet, args []string) error {
	if err := cli.Parse(args); err != nil {
		return err
	}
	if cli.NArg() > 0 {
		return errors.New("unexpected positional arguments; use --help")
	}
	return nil
}

func hasFailure(failures []failure, name string) bool {
	for _, failed := range failures {
		if failed.Name == name {
			return true
		}
	}
	return false
}
