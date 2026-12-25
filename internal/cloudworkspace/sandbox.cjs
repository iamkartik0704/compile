const http = require('node:http')
const fs = require('node:fs/promises')
const { Writable } = require('node:stream')
const { pipeline } = require('node:stream/promises')
const { spawn, execFileSync } = require('node:child_process')
const path = require('node:path')

const isolationSource = process.argv[1]
const adapter = process.argv[2]
const testDir = process.argv[3]
const runnerEnv = { PATH: '/usr/local/bin:/usr/bin:/bin', LANG: 'C.UTF-8', HOME: '/tmp' }
let started = false
let supervisorDir
let isolatedRunner

function run(command, args, cwd, input, maxBytes) {
  return new Promise((resolve, reject) => {
    const child = spawn(isolatedRunner, [command, ...args], {
      cwd, env: runnerEnv, detached: true, stdio: [input ? 'pipe' : 'ignore', 'pipe', 'ignore'],
    })
    const kill = () => {
      try { process.kill(-child.pid, 'SIGKILL') } catch {}
    }
    const timeout = setTimeout(kill, 125_000)
    let size = 0
    const chunks = []
    child.stdout.on('data', (data) => {
      size += data.length
      if (size > maxBytes) kill()
      else chunks.push(data)
    })
    child.once('error', (error) => {
      clearTimeout(timeout)
      reject(error)
    })
    child.once('close', (code) => {
      clearTimeout(timeout)
      if (code === null || size > maxBytes) reject(new Error('The test process exceeded its limits.'))
      else resolve({ exitCode: code, output: Buffer.concat(chunks).toString('utf8') })
    })
    if (input) {
      input.once('aborted', kill)
      void pipeline(input, new Writable({
        write(chunk, _, callback) {
          // The coordinator reconstructs this tar from validated regular files.
          this.bytes = (this.bytes || 0) + chunk.length
          if (this.bytes > 12 * 1024 * 1024) return callback(new Error('Test snapshot is too large.'))
          child.stdin.write(chunk, callback)
        },
        final(callback) { child.stdin.end(callback) },
      })).catch(kill)
      child.stdin.on('error', kill)
    }
  })
}

const server = http.createServer({ requestTimeout: 30_000 }, async (req, res) => {
  if (req.method === 'GET' && req.url === '/health') {
    res.writeHead(200, { 'X-Compile-Isolation': 'compile-seccomp-amd64-v1' }).end()
    return
  }
  if (req.method !== 'POST' || !['/test', '/test/'].includes(req.url) || started) {
    res.writeHead(404).end()
    return
  }
  started = true
  try {
    const source = path.join(supervisorDir, 'source')
    const extract = await run('/bin/tar', ['--no-same-owner', '--no-same-permissions', '-xf', '-', '-C', source], source, req, 0)
    if (extract.exitCode !== 0) throw new Error('Could not read the test snapshot.')
    const result = await run(process.execPath, [path.join(supervisorDir, 'adapter.cjs')], path.join(source, testDir), null, 8 * 1024 * 1024)
    res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(result))
  } catch {
    res.writeHead(422).end()
  } finally {
    // The coordinator deletes this one-use sandbox. Leave cleanup to its runtime
    // so a test writing many files cannot prolong this request.
    server.close()
  }
})

async function start() {
  if (process.getuid() !== 0) throw new Error('Expected the trusted bridge to start as root.')
  supervisorDir = await fs.mkdtemp('/tmp/compile-workspace-')
  const source = path.join(supervisorDir, 'source')
  const helperSource = path.join(supervisorDir, 'isolated-runner.c')
  isolatedRunner = path.join(supervisorDir, 'isolated-runner')
  await fs.writeFile(helperSource, isolationSource, { mode: 0o600 })
  execFileSync('/usr/bin/cc', ['-std=c17', '-O2', '-Wall', '-Wextra', '-Werror', '-o', isolatedRunner, helperSource],
    { env: runnerEnv, timeout: 15_000, stdio: 'ignore' })
  await fs.chmod(supervisorDir, 0o711)
  await fs.mkdir(source, { mode: 0o700 })
  await fs.chown(source, 65532, 65532)
  await fs.writeFile(path.join(supervisorDir, 'adapter.cjs'), adapter, { mode: 0o444 })
  await run('--probe', [], source, null, 0).then(({ exitCode }) => {
    if (exitCode !== 0) throw new Error('The isolation probe failed.')
  })
  server.listen(8080, '0.0.0.0')
}

start().catch(() => {
  console.error('The sandbox could not enforce the offline test policy.')
  process.exitCode = 125
})
