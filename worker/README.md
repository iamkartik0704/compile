# Serve Compile's Qwen model

The VM runs Qwen2.5-Coder 7B Instruct (Q4_K_M) on CPU in llama.cpp. Caddy terminates TLS for a public origin. On an existing Nginx host, Cloudflare Tunnel carries Worker requests to a private origin. Both routes require the Worker's origin secret. The Worker exposes text chat completions for API keys you issue. The default is two concurrent requests across the VM, one per account, and a maximum of 2,048 output tokens per request. This is a separate endpoint from Compile's existing AI credits and payments.

## 1. Set up the Linux VM

Use an x86-64 Debian or Ubuntu VM with 8 vCPUs, 16 GiB RAM and at least 12 GiB of free disk space. Keep SSH restricted and leave port 8080 closed in the VM and provider firewalls. Run these commands from the repository root on the VM.

```bash
sudo bash vm/setup-llama.sh
sudo install -m 0644 vm/llama-server.service /etc/systemd/system/llama-server.service
sudo systemctl daemon-reload
sudo systemctl enable llama-server
sudo systemctl restart llama-server
curl --retry 30 --retry-delay 2 --retry-connrefused -fsS http://127.0.0.1:8080/health
```

The installer builds a pinned llama.cpp revision using the VM's CPU instruction set and verifies the model's SHA-256, including when the model is already on disk. The unit sets an aggregate context of 16,384 across two slots with Q8 KV caches, a 12 GiB soft memory limit and a 14 GiB hard limit.

For a VM already running Nginx, continue to [Deploy the Worker](#2-deploy-the-worker) and follow the private-origin instructions there. For a public origin, point a DNS hostname you control to the VM using a DNS-only record and allow inbound TCP 80 and 443. Install Caddy 2.10 or newer using the official Caddy APT repository.

```bash
sudo apt-get update
sudo apt-get install -y curl gnupg debian-keyring debian-archive-keyring apt-transport-https openssl
curl -fsSL https://dl.cloudsmith.io/public/caddy/stable/gpg.key |
  sudo gpg --dearmor --yes -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
curl -fsSL https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt |
  sudo tee /etc/apt/sources.list.d/caddy-stable.list >/dev/null
sudo chmod a+r /usr/share/keyrings/caddy-stable-archive-keyring.gpg /etc/apt/sources.list.d/caddy-stable.list
sudo apt-get update
sudo apt-get install -y caddy
```

Set the hostname without a scheme. On an existing Caddy VM, confirm the hostname is unused and append the import below to its current Caddyfile. The include preserves other sites. Keep the generated secret file root-only.

```bash
inference_host=inference.example.com # Replace with your DNS hostname.
sudo install -d -m 0755 /etc/caddy/conf.d /etc/systemd/system/caddy.service.d
sudo install -m 0644 vm/Caddyfile /etc/caddy/conf.d/compile-inference.caddy
sudo sh -c 'grep -qxF "import /etc/caddy/conf.d/compile-inference.caddy" /etc/caddy/Caddyfile ||
  printf "\nimport /etc/caddy/conf.d/compile-inference.caddy\n" >> /etc/caddy/Caddyfile'
sudo sh -c 'umask 077; if [ ! -e /etc/caddy/compile-inference.env ]; then
  secret=$(openssl rand -hex 32) || exit 1
  printf "INFERENCE_HOST=%s\nINTERNAL_SECRET=%s\n" "$1" "$secret" > /etc/caddy/compile-inference.env
fi' sh "$inference_host"
printf '[Service]\nEnvironmentFile=/etc/caddy/compile-inference.env\n' |
  sudo tee /etc/systemd/system/caddy.service.d/compile-inference.conf >/dev/null
sudo bash -c 'set -a; . /etc/caddy/compile-inference.env; set +a
  caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile'
sudo systemctl daemon-reload
sudo systemctl enable caddy
sudo systemctl restart caddy
curl -sS -o /dev/null -w '%{http_code}\n' -X POST "https://$inference_host/v1/chat/completions"
```

Expect `403` from the last command. If TLS is still provisioning, check DNS and `sudo journalctl -u caddy -n 50` and retry. View llama.cpp startup or memory errors with `sudo journalctl -u llama-server -n 50`. [Caddy installation guide](https://caddyserver.com/docs/install).

## 2. Deploy the Worker

From a machine with Node.js 22 or newer and access to your Cloudflare account, run these commands from the repository root.

```bash
cd worker
npm ci
npm run check
npm test
npm run test:integration
npx wrangler login
npx wrangler kv namespace create USERS_KV
```

Set the returned KV namespace ID in `wrangler.toml`. Keep the `METER` binding and its migration. For Caddy, set the VM's `https://` hostname, deploy, and paste the `INTERNAL_SECRET` from the VM's `/etc/caddy/compile-inference.env` into Wrangler's secret prompt. For Nginx, follow the private-origin steps before running these commands with the Nginx secret. The Worker returns an error until the secret is installed. [Worker secrets](https://developers.cloudflare.com/workers/configuration/secrets/).

```bash
npx wrangler deploy
npx wrangler secret put INTERNAL_SECRET
```

### Private origin on an existing Nginx host

Use this path when the VM already has a public HTTPS service. The Worker connects to the VM over Cloudflare Tunnel using a VPC Service. Nginx adds a separate loopback listener for the Worker and keeps the existing public listener.

1. Install [cloudflared](https://pkg.cloudflare.com/index.html) on the VM and allow outbound TCP 7844 to Cloudflare Tunnel. Run `npx wrangler tunnel create compile-metered-inference-private` in `worker/`. Copy the connector token privately from the Cloudflare dashboard. On the VM, use `sudo install -d -m 0700 /etc/compile-metered`, enter the token with `sudoedit /etc/compile-metered/cloudflared.token`, and set its mode with `sudo chmod 0400 /etc/compile-metered/cloudflared.token`.
2. On the VM, run the following from the repository root. If the Nginx secret file already exists, reuse its current value.

   ```bash
   sudo install -d -m 0750 /etc/nginx/compile-inference
   sudo sh -c 'set -e; umask 077
     file=/etc/nginx/compile-inference/metered-secret.conf
     if [ ! -e "$file" ]; then
       secret=$(openssl rand -hex 32)
       printf "if (\$http_x_internal_secret != \"%s\") { return 403; }\n" "$secret" > "$file"
     fi'
   sudo install -m 0644 vm/nginx-private-origin.conf /etc/nginx/conf.d/compile-metered-loopback.conf
   sudo nginx -t && sudo systemctl reload nginx
   sudo install -m 0644 vm/cloudflared-compile-metered.service /etc/systemd/system/cloudflared-compile-metered.service
   sudo systemctl daemon-reload
   sudo systemctl enable --now cloudflared-compile-metered
   ```

3. Create the VPC Service from `worker/`. Use the tunnel ID reported in step 1.

   ```bash
   tunnel_id=REPLACE_WITH_TUNNEL_ID
   npx wrangler vpc service create compile-metered-inference-origin \
     --type http --tunnel-id "$tunnel_id" --ipv4 127.0.0.1 --http-port 8083
   ```

4. In your deployment config, set `UPSTREAM_BASE_URL = "http://127.0.0.1:8083"` and add the binding below. The VPC Service binding routes HTTP over the encrypted tunnel. Set the Worker's `INTERNAL_SECRET` to the value in `metered-secret.conf` and deploy. Keep ports 8080 and 8083 closed to external traffic. [Cloudflare Tunnel with Workers VPC](https://developers.cloudflare.com/workers-vpc/configuration/tunnel/).

   ```toml
   [[vpc_services]]
   binding = "ORIGIN_SERVICE"
   service_id = "REPLACE_WITH_VPC_SERVICE_ID"
   ```

## 3. Issue a key and verify both response modes

Run from `worker/` in Bash. Use the Worker URL printed by Wrangler. Each account has a stable `userId` and one quota across all its keys. Give each user their raw key privately once and store only its hash in KV.

```bash
worker_url=https://compile-metered-inference.YOUR-SUBDOMAIN.workers.dev
api_key=$(node -e 'process.stdout.write("cmp_" + require("node:crypto").randomBytes(32).toString("base64url"))')
key_id=$(printf '%s' "$api_key" | sha256sum | cut -d' ' -f1)
npx wrangler kv key put "key:$key_id" \
  '{"userId":"team-01","enabled":true,"dailyTokenQuota":100000}' --binding USERS_KV --remote

for stream in false true; do
  curl --fail-with-body -sS -N "$worker_url/v1/chat/completions" \
    -H "Authorization: Bearer $api_key" -H 'Content-Type: application/json' \
    -d '{"model":"qwen2.5-coder:7b","messages":[{"role":"user","content":"Write a C++ add function."}],"max_tokens":64,"stream":'"$stream"'}'
  printf '\n'
done

npx wrangler kv key get "usage:team-01:$(date -u +%F)" --binding USERS_KV --remote --text
```

Expect `usage.total_tokens` in the JSON and in the final SSE usage chunk. Allow for KV propagation before checking the daily key. Run the two requests sequentially when testing a single key. Revoke a key with `npx wrangler kv key delete "key:$key_id" --binding USERS_KV --remote`. KV key changes can take time to propagate. [Wrangler KV commands](https://developers.cloudflare.com/kv/reference/kv-commands/).

## Limits and accounting

- The Worker reserves the tokenized chat prompt plus the requested output budget and a small margin before dispatch. It bills reported input and output tokens to the UTC day on which the request started. A stream interrupted before usage arrives, or another ambiguous upstream failure, can be billed up to the reservation. If a Worker invocation ends before settlement, the slot is released when its lease expires, up to 195 seconds after admission at the default timeout.
- A SQLite-backed Durable Object makes quota and slot decisions atomically. It mirrors daily totals to KV as `usage:<userId>:<YYYY-MM-DD>`. KV mirrors can lag and expire after eight days. A request that would exceed the remaining quota gets `429`. [KV consistency and write limits](https://developers.cloudflare.com/kv/concepts/how-kv-works/).
- When both slots are occupied, requests wait in arrival order. By default, the queue holds up to 64 waiting requests for up to 300 seconds. Each account can have one queued or running request. Full queues, expired waits and duplicate requests return `429` with `Retry-After`. Requests reserve tokens only after a slot opens. Clients must keep the original connection open and set a timeout that covers the queue wait plus inference.
- The API supports text conversations from OpenAI-compatible clients. Use the Worker URL with `/v1` as the SDK base URL. Tools, images and multiple outputs per request are outside this API's supported input.
- With two CPU slots, fifty signed-in accounts can share the endpoint, and only two requests run at a time. Load-test prompt processing, time to first token and sustained throughput on the actual VM before changing the timeout or advertising a concurrency target.

## Switch providers

For a hosted OpenAI-compatible provider, set `UPSTREAM_MODE = "bounded"`, `MODEL` to the provider's model ID, and `UPSTREAM_BASE_URL` to its API origin or prefix before `/v1/chat/completions`. Set `UPSTREAM_CONTEXT_TOKENS` to the provider's enforced upper bound for combined input and output, then install the credential with `npx wrangler secret put UPSTREAM_API_KEY` and redeploy. Confirm the provider reports usage for both JSON and SSE and honors `stream_options.include_usage`. This mode reserves the full configured bound per request and bills actual usage on completion because it has no provider tokenizer.
