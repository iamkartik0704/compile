# Reproduce a C++ CI failure

Compile CTest Repro captures failed tests from GitHub Actions and reruns a chosen failure from the same Git commit in the same pinned **Linux x64** container. The bundle contains a read-only HTML report and a JSON manifest. Replay rebuilds the committed source in Docker.

## Add it to a C++ repository

Use a GitHub-hosted Ubuntu runner for a Git repository that builds with CMake and registers tests with CTest. The default Linux image includes GCC and CMake/CTest 3.25. Projects with additional dependencies can use their own trusted image pinned by digest. Set it in CI and use the same value when replaying. The build and test run with the network disabled, so build dependencies and test fixtures must be in the image or committed with the source.

Add this workflow in the C++ repository, replacing `<compile-commit>` with the reviewed commit ID of this integration.

```yaml
name: Record a C++ test failure

on:
  push:
  pull_request:

permissions:
  contents: read

jobs:
  ctest:
    runs-on: ubuntu-24.04
    timeout-minutes: 25
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1
        with:
          persist-credentials: false
      - uses: iamkartik0704/compile/.github/actions/ctest-repro@<compile-commit>
        with:
          project-dir: .
```

The action configures, builds and runs CTest. Failed tests leave the check red and create a **compile-ctest-repro** artifact in the run summary. Open its `report.html` in a browser and keep `repro.json` for replay. The report includes test names, source commit and build settings. Set `include-output: 'true'` to add bounded diagnostic excerpts. Review these excerpts before sharing because the filter masks common credential labels and arbitrary output can still contain sensitive data.

The action also accepts `build-type`, `artifact-name` and `image`. Give each matrix job its own artifact name.

## Rerun on a developer machine

Install Git and Docker with Linux containers enabled. Docker must be able to run Linux x64 images, including through emulation on ARM hosts. Get the CLI package for your machine from the integration workflow's **compile-ctest-repro-cli** artifact, or build it from this repository with the Go version in `go.mod`:

```sh
go build -o compile-ctest-repro ./cmd/ctest-repro
```

On Windows, use `-o compile-ctest-repro.exe` and invoke that filename. From a trusted clone of the C++ repository that contains the recorded commit, run:

```sh
compile-ctest-repro replay --bundle ./compile-ctest-repro/repro.json
```

Use an explicit path to the executable if it is outside `PATH`. Use `--repo` to select another clone and `--test '<exact name>'` to choose a failed test. Replay defaults to the first failure. If CI used a custom image, provide the same independently verified digest with `--image`. If the commit is missing, fetch it from your trusted Git remote and rerun the command.

- **0** means a capture run passed.
- **1** means capture produced a failed-test bundle, or the selected test failed again on replay.
- **2** means setup, input, build, or reporting failed.
- **3** means the selected test passed on replay.

Replay uses an archive of the recorded commit, so working-tree edits are out of scope for that run. Code runs with no Docker socket, no host project mounts, and no inherited host secrets. Use only trusted repositories and images. This MVP covers single-configuration CMake projects with tracked inputs and CTest tests. Repositories that need Git submodules, Git LFS files, private credentials, host devices or network services need a separate setup. Profiling, native crash replay and snapshots of live process state are outside this feature; the result tells you whether the selected test failed again.

## Try the example locally

After cloning this branch and building the CLI, run from the Compile checkout:

```sh
./compile-ctest-repro capture --project-dir dev-fixtures/ctest-repro --include-output --out output/example-repro
./compile-ctest-repro replay --bundle output/example-repro/repro.json
```

Both commands return **1** for the example. The test reports `Expected 8, got 7`. Capture creates the output directory on a recorded failure, so use a fresh directory when capturing again.
