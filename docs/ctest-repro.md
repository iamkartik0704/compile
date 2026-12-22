# Reproduce a CI test failure

Compile captures failures from GitHub Actions and reruns a selected failure from the same Git commit in the same pinned **Linux x64** container. Each bundle has a JSON manifest and an offline HTML report.

| Set `runner` to | What CI runs | What replay runs |
| --- | --- | --- |
| `ctest` (default) | CMake and CTest using GCC and CMake 3.25 in the default image | The recorded CTest test |
| `python` | `unittest` discovery from the project directory using Python 3.13 in the default image | The recorded test method, including its subtests |
| `node` | Built-in `node:test` discovery using Node.js 24 in the default image | The recorded failing test file, including its suites and hooks |
| `go` | `go test -json -count=1 ./...` in a Go module | The recorded package and top-level test, including its subtests |
| `rust` | `cargo test --locked --offline --lib` in one Cargo library crate | The exact recorded library unit test |

Existing CTest bundles still work. The executable and action path still use `ctest-repro`.

## Add it to a repository

Use a GitHub-hosted Ubuntu runner. Set `project-dir` relative to the checkout. Replace `<compile-commit>` with the reviewed commit ID of this integration and set `runner` for the project.

```yaml
name: Record a test failure

on:
  push:
  pull_request:

permissions:
  contents: read

jobs:
  tests:
    runs-on: ubuntu-24.04
    timeout-minutes: 25
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1
        with:
          persist-credentials: false
      - uses: iamkartik0704/compile/.github/actions/ctest-repro@<compile-commit>
        with:
          runner: python
          project-dir: .
```

Failures leave the check red and create a **compile-ctest-repro** artifact. Open `report.html` for the selected runner, failure names, commit, and image. Keep `repro.json` for replay. Use `include-output: 'true'` to include bounded diagnostic excerpts. Review excerpts before sharing since the filter masks common credential labels and arbitrary output can still contain sensitive data.

Projects with more dependencies can supply a trusted `image` pinned by digest. Tests run offline, so dependencies and fixtures must be available in the image or checked in. The Node adapter requires Node 24.20 or newer within the Node 24 series for per-file test events. Python uses the standard `unittest` discovery rules. Go uses the toolchain in the selected image. Rust expects a tracked Cargo lockfile and uses the standard library test harness. `build-type` applies to CTest. Set a distinct `artifact-name` when a workflow runs multiple matrix entries.

## Rerun on a developer machine

Install Git and Docker with Linux containers enabled. Docker must be able to run Linux x64 images, including through emulation on ARM hosts. Download the CLI package for your platform from the workflow's **compile-ctest-repro-cli** artifact, or build it with the version of Go in `go.mod`:

```sh
go build -o compile-ctest-repro ./cmd/ctest-repro
```

On Windows, use `-o compile-ctest-repro.exe` and invoke that filename. From a trusted clone containing the recorded commit, run:

```sh
compile-ctest-repro replay --bundle ./compile-ctest-repro/repro.json
```

The bundle selects the runner automatically. Use an explicit path to the executable if it is outside `PATH`. Use `--repo` to select another clone and `--test '<exact name from the report>'` to choose a recorded selection. Replay defaults to the first failure. For a custom image, supply the same independently verified digest with `--image`. If the commit is missing, fetch it from your trusted Git remote.

- **0** means a capture run passed.
- **1** means capture produced a failure bundle, or the recorded selection failed again on replay.
- **2** means setup, input, build, or reporting failed.
- **3** means the selected test passed on replay.

Replay uses committed sources and leaves working-tree edits out of that run. Tests run with no Docker socket, no host project mounts, and no inherited host secrets. Use trusted repositories and images. Projects that need Git submodules, Git LFS assets, private credentials, host devices, or network services need a separate setup. A repeat failure establishes that the selected test or file failed again. It does not establish that the causes match.

## Investigate a CI failure inside Compile

Open the repository in Compile and download its CI replay artifact. Open the AI Agent panel and choose **Attach CI replay**, or choose **AI: Investigate CI Failure** in the command palette. Select the artifact's `repro.json`. Expand the **CI replay** row to switch the recorded failure or change sharing options. An empty prompt asks the agent to investigate and propose a fix.

The native harness reads the manifest, replays the chosen failure from its recorded commit, and passes the actual outcome to the configured AI provider. Chat displays the replay status independently of the answer. Open editor buffers are current workspace context and can differ from that commit. The model can explain the evidence and use Compile's existing review flow to propose edits. A proposed edit requires review before it is applied.

The workspace and bundle fix the scope of the tool. For a custom image, enter the digest you independently trust. Diagnostic excerpts are private by default. Turn on **Share diagnostic excerpts with the AI provider** to give the model the captured and rerun output. Local replay needs Git, Docker and the recorded commit. AI analysis uses your existing model configuration or available chat allowance.

## Give an AI agent access to a replay

The CLI can run as a local Model Context Protocol (MCP) server. Configure an MCP-capable coding agent with the executable and a trusted checkout and replay bundle. Each server session is scoped to that checkout and bundle.

- `inspect_ci_replay` lists the recorded commit, runner, image and failures. Pass a recorded `test` name to inspect just that selection.
- `replay_failed_test` reruns a recorded selection inside the pinned container and reports `reproduced` or `passed`. Omitting `test` selects the first failure.

For a client that supports `mcp.json`, use absolute paths. Substitute the executable for your platform.

```json
{
  "mcpServers": {
    "compile-ci-repro": {
      "command": "/absolute/path/to/compile-ctest-repro",
      "args": ["mcp", "--repo", "/absolute/path/to/checkout", "--bundle", "/absolute/path/to/repro.json"]
    }
  }
}
```

In Codex, you can use this configuration instead:

```toml
[mcp_servers.compile_ci_repro]
command = "/absolute/path/to/compile-ctest-repro"
args = ["mcp", "--repo", "/absolute/path/to/checkout", "--bundle", "/absolute/path/to/repro.json"]
tool_timeout_sec = 960
```

For a custom container, include the independently trusted `--image` digest in the arguments. Add `--include-output` only when you want the client to receive diagnostic excerpts. With that flag, inspection shows captured diagnostics for a specifically named test, and replay returns new diagnostics for that test. An AI host may pass those excerpts to its model. Restart the MCP server after changing the bundle or configuration. [Codex MCP configuration](https://developers.openai.com/codex/mcp)

Ask the agent to inspect the CI replay, rerun the recorded failure, and tell you whether it reproduced.

## Try an example locally

After checking out this branch and building the CLI, run:

```sh
./compile-ctest-repro capture --runner python --project-dir dev-fixtures/python-repro --include-output --out output/example-python
./compile-ctest-repro replay --bundle output/example-python/repro.json
```

Both commands return **1** and the fixture reports `Expected 8, got 7`. To try CTest, use `--runner ctest --project-dir dev-fixtures/ctest-repro`. For Node.js, use `--runner node --project-dir dev-fixtures/node-repro`. Use a fresh output directory for each capture.
