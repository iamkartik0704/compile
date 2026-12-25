# AI workspace tasks

1. Open a Git worktree at its root. Save any editor buffers the task should see.
2. Open **AI Agent** and select **Workspace task** in the composer. Choose your configured AI model.
3. Expand the **Workspace task** row above the prompt to choose a test runner and, for a nested project, enter its directory relative to the worktree. Leave the directory empty to use the repository root. **Auto-detect** selects a runner when the directory has one matching project type. Pick the runner explicitly in a mixed-language project.
4. Describe the task. The activity log shows when Compile searches, reads, stages edits, and launches tests. The stop button cancels the provider call and any active test container.
5. Read the verification result and open each proposed diff. **Apply edit** writes that file after checking its original content against the snapshot. **Reject** discards the proposal for that file. Review results and proposed diffs are held in the current app session.

For a configured desktop build, **Compile AI (credits)** also offers [background Node.js tasks](cloud-workspace.md).

## Test runners

| Runner | Suite |
| --- | --- |
| C/C++ | CMake configure and build in Debug mode, followed by CTest |
| Go | `go test -json -count=1 ./...` |
| Node.js | Node's built-in test runner on supported test files. Results count files. |
| Python | Standard-library `unittest` discovery |
| Rust | Cargo library tests using the existing lockfile and offline dependencies |

Start a local Docker Engine or Docker Desktop in Linux container mode. The first run can download the built-in image from its pinned digest. Compile executes tests with outbound networking disabled, an unprivileged container user, and no workspace bind mounts. The project's dependencies must be included in the snapshot or available in the runner image. Choose **Skip tests** when the project cannot use these runners. Compile then marks the snapshot unverified.

Compile reports test outcomes independently of the model summary. A passing proposal result covers the complete snapshot and its staged edits. Applying only part of the patch or changing other inputs can change the outcome. A build error, an empty suite, or an unavailable Docker engine cannot mark a proposal as passed.

## Workspace access

Use this feature with repositories you trust. The task captures saved Git-visible files, including non-ignored untracked files and working-tree edits. It excludes symlinks, Git metadata, common credential filenames, and common dependency directories. The configured AI provider receives the task and the excerpts it requests, along with bounded test diagnostics. Keep private material outside that provider's scope.

The task can propose changes to UTF-8 text files and add new files. It cannot invoke host shell commands. Workspace tests use a single pinned runner per task. Repositories are limited to 16,000 Git-visible paths and 128 MiB of captured file contents. File review is limited to 12 proposed paths and 256 KiB per text file. The model receives up to 18 turns and can run up to four test passes, including the final verification.
