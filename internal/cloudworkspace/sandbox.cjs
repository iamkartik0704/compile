const http = require('node:http')
const fs = require('node:fs/promises')
const { Writable } = require('node:stream')
const { pipeline } = require('node:stream/promises')
const { spawn } = require('node:child_process')
const path = require('node:path')

if (process.getuid() === 0) {
  process.setgroups([])
  process.setgid(1000)
  process.setuid(1000)
}

const adapter = process.argv[1]
const testDir = process.argv[2]
const runnerEnv = { PATH: process.env.PATH, LANG: 'C.UTF-8', HOME: '/tmp' }
let started = false

function run(command, args, cwd, input, maxBytes) {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, {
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
    res.writeHead(200).end()
    return
  }
  if (req.method !== 'POST' || !['/test', '/test/'].includes(req.url) || started) {
    res.writeHead(404).end()
    return
  }
  started = true
  let dir
  try {
    dir = await fs.mkdtemp('/tmp/compile-workspace-')
    const source = path.join(dir, 'source')
    await fs.mkdir(source)
    await fs.writeFile(path.join(dir, 'adapter.cjs'), adapter, { mode: 0o400 })
    const extract = await run('tar', ['--no-same-owner', '--no-same-permissions', '-xf', '-', '-C', source], dir, req, 0)
    if (extract.exitCode !== 0) throw new Error('Could not read the test snapshot.')
    const result = await run(process.execPath, [path.join(dir, 'adapter.cjs')], path.join(source, testDir), null, 8 * 1024 * 1024)
    res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(result))
  } catch {
    res.writeHead(422).end()
  } finally {
    // The coordinator deletes this one-use sandbox. Leave cleanup to its runtime
    // so a test writing many files cannot prolong this request.
    server.close()
  }
})

server.listen(8080, '0.0.0.0')
