# Background workspace tasks

In a configured desktop build, choose **Compile AI (credits)**, open **Workspace task**, and choose **Run in background**. Submit the task and wait for the queued confirmation before closing Compile. Reopen the IDE with the same account and use **Cloud tasks** to see the status, cancel, or review the result. Open the original workspace on the device that submitted the task to apply edits. The same account can read results on a different device.

The pilot supports Node.js projects that can use Node's built-in test runner with offline dependencies. It accepts up to 4 MiB of eligible saved files from the Git worktree, including working-tree edits and non-ignored untracked files. The capture excludes symlinks, Git metadata, common credentials and dependency directories. A file with embedded secrets can still be included. Only submit repositories you have permission to send to Compile and Nirvana.

The trusted Go worker stages text edits and stores the result. Each test pass runs in a separate ephemeral Nirvana sandbox, reusing the current Node.js test adapter. The trusted bridge accepts the signed upload. A Linux seccomp policy blocks network connections for the archive extractor, tests, and their descendants. They execute as a separate unprivileged user. The bridge runs a kernel probe before declaring itself ready, and the worker requires the isolation response before sending the snapshot. The sandbox receives no model, Supabase or Nirvana credentials. The worker deletes the sandbox after the test and sets an expiration as a fallback. It removes source snapshots after the task ends and retains task results for up to 24 hours. Only the account that submitted the task can read or cancel it.

The worker uses the same inference queue and wallet as interactive Compile AI. A single task can make multiple independently metered model calls. Queue waiting and sandbox test time do not consume AI tokens. Canceling stops further calls. A model call already in progress may settle for tokens it used. The initial worker runs one job at a time, accepts at most eight active or queued jobs in total, and allows one active or queued job per account. Client disconnects do not stop accepted jobs. A worker restart keeps queued jobs and completed results and marks interrupted jobs failed so their model calls are never replayed by the worker.

## Deploy a staging pilot

1. Provision a Nirvana **Agent Sandbox VM** in its own VPC, separate from the inference VM and other private services. Use a project-scoped API key with Sandbox Edit access. Verify on that VM with the synthetic `internal/cloudworkspace/runner/smoke.cjs` test fixture that signed ingress works and the protected Node test process and its descendants cannot open TCP or UDP connections. The runner uses a digest-pinned Linux x86-64 image and a local seccomp policy so it can run when the provider's optional OpenSandbox egress component is unavailable. Keep the VM private and check its billing before expanding the pilot.
2. Build and install the worker on a trusted Linux host with systemd. Use a private local state directory and one worker process. The desktop connects over HTTPS through a reverse proxy to loopback port 8090. Give the proxy at least a 6 MiB request body limit. Keep the signed test endpoints server-side.

   ```sh
   go build -o /tmp/compile-cloud-workspace ./cmd/cloud-workspace
   sudo install -m 0755 /tmp/compile-cloud-workspace /usr/local/bin/compile-cloud-workspace
   sudo install -m 0644 vm/compile-cloud-workspace.service /etc/systemd/system/compile-cloud-workspace.service
   sudoedit /etc/compile-cloud-workspace.env
   sudo chmod 0600 /etc/compile-cloud-workspace.env
   ```

   Configure the worker environment file with these values.

   ```dotenv
   COMPILE_SUPABASE_URL=https://<staging-project-ref>.supabase.co
   COMPILE_SUPABASE_PUBLISHABLE_KEY=<staging publishable key>
   COMPILE_BACKGROUND_TASK_KEY=<dedicated randomly generated 64-character lowercase hexadecimal value>
   COMPILE_CLOUD_ALLOWED_USERS=<comma-separated verified staging account UUIDs>
   NIRVANA_API_KEY=<project-scoped key>
   NIRVANA_SANDBOX_VM_ID=<ready Agent Sandbox VM ID>
   COMPILE_CLOUD_EGRESS_VERIFIED=true
   ```

3. In the staging Supabase project, set `COMPILE_BACKGROUND_TASK_KEY` and `COMPILE_CLOUD_ALLOWED_USERS` to the same values using Edge Function secrets. Keep the worker key separate from the inference queue key and outside the repository and desktop builds. The staging credits function must have the shared inference queue configured. Deploy the function update and start the worker.

   ```sh
   npx supabase functions deploy ai-credits --project-ref <staging-project-ref>
   sudo systemctl daemon-reload
   sudo systemctl enable --now compile-cloud-workspace
   curl -fsS https://<staging-cloud-workspace-host>/healthz
   ```

4. Set `VITE_COMPILE_CLOUD_WORKSPACE_URL` to the staging worker's HTTPS origin in the desktop build, alongside the existing Supabase and credits settings. Leave the URL empty in public builds during the pilot. Submit a small Node.js fixture with a failing test. Close Compile once the task is queued. Reopen it, check the diff and test result, then verify the ledger against the model calls. Also check cancellation while waiting behind occupied inference slots, another account's access, stale local edits, and removal of the test sandbox.

Nirvana references: [Agent Sandbox VMs](https://docs.nirvanalabs.io/cloud/compute/agent-sandboxes/agent-sandboxes-vm/) and [Sandbox lifecycle API](https://docs.nirvanalabs.io/cloud/compute/agent-sandboxes/api-reference).
