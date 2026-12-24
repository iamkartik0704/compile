# comπle Editor

comπle is a Wails v3 desktop IDE with a Go backend and a React/Monaco editor. This branch builds native Windows and macOS apps, plus Linux desktop packages and a containerized desktop.

To pilot account-based hosted AI usage, see [AI token credits](docs/ai-credits.md).

## Build from source

Install Git, the Go version in [go.mod](go.mod), and the Node.js version in the [build workflow](.github/workflows/build.yml). Build the frontend before calling Go because the executable embeds `dist-wails`.

```sh
npm ci --ignore-scripts
npm run build
go test . ./internal/... ./cmd/...
go vet . ./internal/... ./cmd/...
go run .
```

For accounts and settings sync, copy `.env.example` to `.env` and set your Supabase project URL and publishable client key. Vite embeds these public values in the app. Keep service-role, secret, and signing keys outside `VITE_*`. Add `comiple://auth-callback` to the Supabase project's allowed redirect URLs. OAuth uses the system browser and PKCE.

### macOS

Install Xcode or run `xcode-select --install` for Command Line Tools. Use native arm64 Go and Node on Apple Silicon, or x86_64 tools on an Intel Mac. macOS 13 is the bundle's declared minimum.

```sh
npm ci --ignore-scripts
npm run wails:dist:mac
open output/macos-$(go env GOARCH)/Compile.app
```

The packaging script creates `Compile.app` and a ZIP for the current architecture. The app registers the OAuth URL scheme through its bundle. Local and pull request builds are ad hoc signed. Use a signed and notarized release ZIP for distribution. Test launch, workspace editing, terminal, and browser sign-in on both architectures before publishing.

For C/C++, use the system Clang and SDK from Xcode. If `xcrun --find clangd` is unavailable, install LLVM with Homebrew. For Docker runs from a Terminal-launched editor, enable Docker Desktop's default socket or export `DOCKER_HOST=unix://$HOME/.docker/run/docker.sock` if that is your local Docker Desktop socket. On Apple Silicon and Intel, pull runtime images for the local architecture.

### Windows

Install WebView2 Runtime, NSIS, PowerShell 7, and the Wails CLI version from `go.mod`.

```powershell
$wailsVersion = go list -m -f '{{.Version}}' github.com/wailsapp/wails/v3
go install "github.com/wailsapp/wails/v3/cmd/wails3@$wailsVersion"
npm ci --ignore-scripts
npm run wails:dist:win
```

Make the Go bin directory available on `PATH`. The installer is in `output/windows/`. Preview builds use unsigned installers. Windows and Electron installations share the `comiple://` scheme. Use the intended installation as the protocol handler when testing login.

### Linux and containers

On Debian 13, the native build needs `build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev` and CGO. Build the Linux packages in Docker to use the same dependencies as CI.

```sh
docker buildx build --target artifacts --output type=local,dest=output/linux .
docker build --target runtime -t compile-wails:local .
bash docker/smoke-test.sh compile-wails:local
```

The artifact target exports a `.deb`, a standalone-binary tarball, and the raw binary. Install the desktop package with `sudo apt install ./output/linux/compile-linux-*.deb` on a compatible Debian or Ubuntu system with GTK 4 and WebKitGTK 6. The native app uses optional toolchains on `PATH`, including `typescript-language-server`, `pyright-langserver`, and compiler/debugger tools.

The noVNC desktop is single-user and binds to host loopback. Generate an x11vnc password file before starting it. These commands use a POSIX shell.

```sh
mkdir -p output
docker run --rm -it --entrypoint x11vnc \
  --mount "type=bind,source=$PWD/output,target=/secrets" \
  compile-wails:local -storepasswd /secrets/vnc.passwd
docker compose up -d --wait
docker compose logs ide
```

Open [the local noVNC desktop](http://127.0.0.1:6080/vnc.html). Reuse the password chosen at the prompt. Classic VNC uses only the first eight characters. Keep the endpoint on loopback and use a private, trusted workspace. Compose keeps workspace and config in named volumes. The container has no host Docker socket or desktop Secret Service, so use the native installation for Docker-backed code execution and keyring features.

Compose enables `COMPILE_CONTAINER_WEBKIT_FALLBACK=1` because Docker Desktop's default profile blocks WebKit's nested sandbox. The local noVNC session relies on Docker's outer isolation for the WebView. Set the variable to `0` on a runtime that supports WebKit's nested namespaces. Native Linux packages use WebKit's platform default.

## Share a C++ replay

Open **View: DSA Explainer** from the command palette, select **C++**, and run a snippet with sample input. Once the Explainer captures steps, choose **Export Replay**. Add expected output if relevant and review the included code, input, recorded values and output before sharing.

- **Export browser replay** saves a self-contained HTML file. Open it in a browser to inspect the source and move through the captured steps offline.
- **Export JSON** saves the replay data. Open it using **Open replay JSON** in the browser replay or in the standalone `replay.html` viewer included in the frontend build.

The viewer displays recorded values locally. Exporting a replay saves the source and inputs from that run, even if you edit them afterward.

## GitHub Actions and releases

The Wails workflow checks pull requests and branch pushes, builds the Linux packages, runs the noVNC smoke test, and builds Windows x64 and both macOS architectures. The build steps have read-only repository access. Dependabot proposes updates for npm, Go, Docker bases, and GitHub Actions.

For the first public Wails release from this workflow:

1. Protect `main` with the Wails policy, Linux, Windows, and both macOS checks. In repository settings, restrict `v*` tag creation and configure approvals and tag-only access for the `release-signing` and `github-release` environments. Enable immutable GitHub releases before publishing.
2. In `release-signing`, set `COMPILE_WINDOWS_PFX_BASE64`, `COMPILE_WINDOWS_PFX_PASSWORD`, `MAC_CERTIFICATE_BASE64`, `MAC_CERTIFICATE_PASSWORD`, `MAC_SIGNING_IDENTITY`, `APPLE_ID`, `APPLE_TEAM_ID`, and `APPLE_APP_PASSWORD`. The Mac identity is the Developer ID Application identity name. Use repository variables for optional public Supabase values.
3. Update `package.json` and its lockfile together. Use a fresh stable version such as `2.0.1` because the `v2.0.0` tag already exists. Tag a reviewed commit contained in `main`. The workflow validates the tag, signs the Windows app and installer, notarizes and staples each Mac app, then creates a GitHub draft with checksums. After testing the installers and reviewing the checksums, publish the draft.
4. The desktop updater opens release downloads in the system browser. Retain the last known-good release and prefer a new higher-version fix if a release must be replaced.

When publisher credentials are unavailable, a maintainer can approve unsigned stable packages for one exact tag by setting the repository variable `COMPILE_UNSIGNED_STABLE_TAG` to that tag before creating it. The workflow keeps the normal signing requirement for other tags, smoke-tests the approved unsigned packages, and includes the signing limitations in the release draft. Verify all packages and their checksums before publishing. Keep the same signing notices beside the website downloads. The existing preview process remains available for testing.

Download the exact Windows installer and checksum manifest from the draft. Use a Windows machine with current Microsoft Defender protections enabled and run the check before publishing the release or changing website links.

```powershell
pwsh -NoProfile -File scripts/verify-windows-release.ps1 -Installer ./compile-setup-2.0.7.exe -ChecksumFile ./SHA256SUMS.txt
```

Keep the draft unpublished if Defender quarantines the file, the scan fails, or the checksum differs. Record the package SHA-256 and detection name for investigation. The GitHub Actions install smoke test does not replace this check.

## Reproduce a CI test failure

The reproduction CLI and GitHub Action capture CTest, Python unittest, Node.js, Go and Rust test failures into a shareable report. Rerun the failed test in the same pinned Linux container from its recorded commit. Compile’s AI Agent can investigate a failure directly from its manifest. [Setup and usage](docs/ctest-repro.md).

## Run a workspace task with the AI Agent

Open the root of a Git repository you trust, configure an AI provider in Settings, and open **AI Agent → Workspace task**. Enter a coding task and choose a test runner and project directory. Compile searches saved repository files, prepares a patch, and tests the proposed snapshot before you inspect and apply the edits. [Runner setup and review](docs/workspace-agent.md).

## Self-host the Qwen inference endpoint

Run Qwen2.5-Coder on a Linux VM and expose it through a token-metered Cloudflare Worker. [VM and Worker deployment guide](worker/README.md).

## Workbench themes

Open **Extensions → Installed → Themes** to see the five bundled theme extensions and their palettes. Choose **Use theme**, or open **Preferences: Color Theme** from the command palette to preview a theme with the arrow keys. Settings and Extensions both show the active theme, and Compile restores it when reopened.

## Jenkins

Create a Multibranch Pipeline for `https://github.com/iamkartik0704/compile.git` using the GitHub Branch Source and Pipeline plugins. Set the script path to `Jenkinsfile` and scan trusted branches. Set up a disposable Linux agent labeled `compile-linux-docker` with Git, Bash, curl, Docker Engine, and Buildx. Run jobs on that agent, with zero executors on the Jenkins controller. Grant Docker daemon access to the dedicated build agent and keep it away from fork builds and production credentials.

The pipeline builds the same Linux image, checks that a real Wails window and noVNC start, and archives fingerprinted packages and checksums. GitHub Actions owns GitHub releases and desktop signing. Jenkins needs no signing or publishing credentials. Use Jenkins branch indexing or an approved GitHub webhook for automatic builds.

## Preserve Electron and migrate

The reviewed Electron baseline is `a4b680db6e04b400b1327cded10eb9bed5bbc412` (Electron 1.1.17). The current checkout has a local `legacy/electron` branch and annotated `electron-legacy-baseline` tag at that commit. Existing [v1.1.17 release downloads](https://github.com/iamkartik0704/compile/releases/tag/v1.1.17) remain available.

A repository maintainer can publish the archival refs with `git push origin refs/heads/legacy/electron refs/tags/electron-legacy-baseline`. Protect the tag and keep Electron maintenance on the legacy branch if needed. Use a separate release workflow and Electron-specific tag names for new legacy builds. Give any maintained Electron installer and update feed their own identity before publishing alongside Wails.

Merge the Wails migration after CI passes on all platforms and the native app passes a workspace, Git, terminal, Docker, and OAuth acceptance check. The reviewed `origin/main` is already an ancestor of Wails. Leave it active until the checks and archival refs are in place.
