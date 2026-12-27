# Background workspace tasks

In a configured desktop build, open **Workspace task** and choose **Run in background · Compile AI** under **Execution**. Submit the task and wait for the queued confirmation before closing Compile. Reopen the IDE with the same account and use **Cloud tasks** to see the status, cancel, or review the result. Open the original workspace on the device that submitted the task to apply edits. The same account can read results on a different device.

The pilot supports Node.js projects that can use Node's built-in test runner with offline dependencies. It accepts up to 4 MiB of eligible saved files from the Git worktree, including working-tree edits and non-ignored untracked files. The capture excludes symlinks, Git metadata, common credentials and dependency directories. A file with embedded secrets can still be included. Only submit repositories you have permission to send to Compile and Nirvana.

The trusted Go worker stages text edits and stores the result. Each test pass runs in a separate ephemeral Nirvana sandbox, reusing the current Node.js test adapter. The trusted bridge accepts the signed upload. A Linux seccomp policy blocks network connections for the archive extractor, tests, and their descendants. They execute as a separate unprivileged user. The bridge runs a kernel probe before declaring itself ready, and the worker requires the isolation response before sending the snapshot. The sandbox receives no model, Supabase or Nirvana credentials. The worker deletes the sandbox after the test and sets an expiration as a fallback. It removes source snapshots after the task ends and retains task results for up to 24 hours. Only the account that submitted the task can read or cancel it.

The worker uses the same inference queue and wallet as interactive Compile AI. A single task can make multiple independently metered model calls. Queue waiting and sandbox test time do not consume AI tokens. Canceling stops further calls. A model call already in progress may settle for tokens it used. The initial worker runs one job at a time, accepts at most eight active or queued jobs in total, and allows one active or queued job per account. Client disconnects do not stop accepted jobs. A worker restart keeps queued jobs and completed results and marks interrupted jobs failed so their model calls are never replayed by the worker.

## Use a personal model key in the pilot

Choose **Run in background · Personal API key** and buy a cloud day pass for **20,000 Compile credits**. The pass provides four task starts over 24 hours from purchase, shared across supported providers. Purchase requires a separate click every time. A task canceled while queued uses no start. A task that reaches the worker can use one start even if it fails or is canceled during execution.

Create a dedicated inference key, select its provider, and opt in for the task. The worker verifies key and model access before accepting the job. Direct providers bill inference to your provider account and apply their own data policies.

| Provider | Model | Key setup |
| --- | --- | --- |
| OpenRouter | Qwen3 Coder Next | [Set a spending limit on the OpenRouter inference key](https://openrouter.ai/docs/api_reference/authentication). Compile sets OpenRouter's data collection preference to deny. |
| Anthropic | Claude Haiku 5.5 | Create an inference key in a dedicated Claude workspace and [set a workspace spend limit](https://platform.claude.com/docs/en/manage-claude/spend-limits). |
| Groq | Qwen 3.8 27B | Create a [dedicated project key](https://console.groq.com/docs/projects) and review [Groq's data controls](https://console.groq.com/docs/your-data). |

| Qwen | Qwen Plus | Use an Alibaba Cloud Model Studio Beijing DashScope inference key. For a different region or workspace-specific URL, configure a private Custom endpoint. |
| Mistral | Mistral Small 4 | Use a Mistral workspace inference key. |
| Meta | Muse Spark 1.3 | Use a Meta Model API key. |
| NVIDIA | Qwen4 35B A3B | Use an NVIDIA API Catalog inference key. |
| Hugging Face | Qwen3 Coder Next | Use a fine-grained Hugging Face token with Inference Providers permission. Hugging Face routes the request to Parasail. |

The day pass covers Compile's cloud execution and workspace queue. The provider bills inference separately. Compile caps output at 2,048 tokens per model call and limits tasks to 18 steps and 10 minutes. Compile can check the spending limit on OpenRouter keys. For the other providers, the provider manages account and project spending outside Compile. A model listing can be public. For these catalogs, the inference request is where the provider enforces key access and quota.

Compile sends the key to its cloud worker over HTTPS. The application holds the credential only in process memory for that task and does not send it to the test sandbox. Close Compile after you see the queued confirmation. If the cloud worker restarts, queued and running personal-key jobs fail because there is no saved key. You can review completed results afterward. An API call already in flight can still be billed after cancellation.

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
5. For the personal-key pilot, apply `20261226000000_cloud_byok_passes.sql` to staging and set `COMPILE_CLOUD_BYOK_ENABLED=true` on both the worker and the credits Edge Function. Use the same pilot account allowlist on both services. Set `VITE_COMPILE_CLOUD_BYOK=true` when building the dedicated client. Keep HTTPS request-body logging and crash dumps disabled for the worker and reverse proxy. Use encrypted swap or disable swap on the worker host. Verify the pass debit, cancel a queued task to confirm its allowance is unchanged, then close and reopen the IDE after submitting an authorized task. Verify one pass start, the OpenRouter activity record, and the proposed edit.

6. To add Anthropic, Groq, Qwen, Mistral, Meta, NVIDIA, and Hugging Face to the staging pilot, configure `COMPILE_CLOUD_BYOK_DIRECT_ENABLED=true` on the worker and `VITE_COMPILE_CLOUD_BYOK_DIRECT=true` when building the dedicated client. The existing pass migration and credits function cover all supported models. Confirm the coordinator can reach the selected provider APIs over HTTPS while keeping the test sandboxes offline. Use small provider budgets to repeat the close-and-reopen test with each direct provider. Confirm the same pass is reused, each executed task uses one start, and each inference request appears on the selected provider account.

Nirvana references: [Agent Sandbox VMs](https://docs.nirvanalabs.io/cloud/compute/agent-sandboxes/agent-sandboxes-vm/) and [Sandbox lifecycle API](https://docs.nirvanalabs.io/cloud/compute/agent-sandboxes/api-reference).

## Use Gemini, DeepSeek, or OpenAI on a private pilot worker

Run a dedicated worker on a host you administer. Set `COMPILE_CLOUD_BYOK_ENABLED=true` and set `COMPILE_CLOUD_ALLOWED_USERS` to your single verified Compile account. The worker refuses to start with private provider credentials and multiple allowed accounts. It sends inference calls directly to the chosen provider, which bills the project that owns the key. The same Compile day pass covers the workspace run.

Install only the provider credentials you intend to use. Store each key in a root-owned file readable only by root. Use a restricted paid Gemini project key, a DeepSeek key from your own project, or an OpenAI project service-account key with only the inference and model-read permissions the worker needs. [Gemini API keys](https://ai.google.dev/gemini-api/docs/api-key) · [DeepSeek API](https://api-docs.deepseek.com/) · [OpenAI service accounts](https://developers.openai.com/api/docs/guides/api-keys)

Add the relevant lines to a systemd drop-in with `sudo systemctl edit compile-cloud-workspace`.

```ini
[Service]
LoadCredential=gemini-api-key:/etc/compile-workspace-credentials/gemini
LoadCredential=deepseek-api-key:/etc/compile-workspace-credentials/deepseek
LoadCredential=openai-api-key:/etc/compile-workspace-credentials/openai
```

Restart the worker. Build the dedicated client with `VITE_COMPILE_CLOUD_PRIVATE_PROVIDERS=gemini,deepseek,openai`, listing only the providers configured on your worker. In **Run in background · Personal API key**, choose Gemini 3.5 Flash-Lite, DeepSeek V4.1 Flash, or GPT-5.4 mini. The worker reads the credential from its service credentials directory. The desktop sends the model selection and task consent. Keep this configuration private and test each provider with a synthetic workspace before expanding use.


## Use a Custom or Open Source endpoint on a private pilot worker

Set `COMPILE_CLOUD_CUSTOM_BASE_URL` and `COMPILE_CLOUD_CUSTOM_MODEL` for a custom model, or `COMPILE_CLOUD_OSS_BASE_URL` and `COMPILE_CLOUD_OSS_MODEL` for an open-source model. Give the worker an HTTPS OpenAI-compatible API base URL that exposes authenticated `GET /models` and `POST /chat/completions`. The model must be listed by its configured ID and accept bounded, non-streaming chat requests. An open-source runtime on the laptop needs to be hosted somewhere the worker can reach while the laptop is off.

Load the matching worker credential with systemd, using a dedicated inference token. Add only the lines for the profiles you configured.

```ini
[Service]
LoadCredential=custom-api-key:/etc/compile-workspace-credentials/custom
LoadCredential=oss-api-key:/etc/compile-workspace-credentials/oss
```

Add `custom`, `oss`, or both to `VITE_COMPILE_CLOUD_PRIVATE_PROVIDERS` in the dedicated pilot build. The worker takes the URL, model and key from its own configuration and serves a single approved account. The desktop sends task consent and a provider selection. Run a synthetic workspace task with each configured endpoint before allowing real project data.
