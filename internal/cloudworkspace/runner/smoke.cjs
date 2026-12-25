const assert = require('node:assert/strict')
const fs = require('node:fs/promises')
const { spawn, execFileSync } = require('node:child_process')
const { once } = require('node:events')
const path = require('node:path')

const root = path.resolve(__dirname, '..')
const delay = ms => new Promise(resolve => setTimeout(resolve, ms))
const offlineTest = `
const test = require('node:test')
const assert = require('node:assert/strict')
const net = require('node:net')
const dgram = require('node:dgram')
const { spawnSync } = require('node:child_process')

test('workspace code is unprivileged and cannot open network connections', async () => {
  assert.equal(process.getuid(), 65532)
  for (const host of ['127.0.0.1', '1.1.1.1']) {
    await assert.rejects(new Promise((resolve, reject) => {
      const socket = net.connect(8080, host)
      socket.once('connect', () => { socket.destroy(); resolve() })
      socket.once('error', reject)
    }), { code: 'EPERM' })
  }
  const socket = dgram.createSocket('udp4')
  try {
    await assert.rejects(new Promise((resolve, reject) => {
      socket.once('error', reject)
      socket.send('compile sandbox probe', 53, '127.0.0.1', err => err ? reject(err) : resolve())
    }), { code: 'EPERM' })
  } finally { socket.close() }
  const subprocess = spawnSync(process.execPath, ['-e', 'require("node:net").connect(8080,"127.0.0.1").on("error",e=>process.exit(e.code==="EPERM"?42:1))'])
  assert.equal(subprocess.status, 42)
})
`

async function main() {
  const bridge = await fs.readFile(path.join(root, 'sandbox.cjs'), 'utf8')
  const helper = await fs.readFile(path.join(__dirname, 'isolated-runner.c'), 'utf8')
  const adapter = await fs.readFile(path.join(root, '../cirepro/adapters/node.cjs'), 'utf8')
  const dir = await fs.mkdtemp('/tmp/compile-isolation-smoke-')
  await fs.writeFile(path.join(dir, 'isolation.test.cjs'), offlineTest)
  const archive = execFileSync('tar', ['-cf', '-', '-C', dir, 'isolation.test.cjs'])
  const child = spawn(process.execPath, ['-e', bridge, helper, adapter, '.'], { stdio: 'inherit' })
  const closed = once(child, 'close')
  try {
    let health
    for (let attempt = 0; attempt < 40 && child.exitCode === null; attempt++) {
      try { health = await fetch('http://127.0.0.1:8080/health') } catch {}
      if (health?.ok) break
      await delay(100)
    }
    assert.equal(health?.headers.get('X-Compile-Isolation'), 'compile-seccomp-amd64-v1')
    const response = await fetch('http://127.0.0.1:8080/test', { method: 'POST', body: archive })
    assert.equal(response.status, 200)
    const outcome = await response.json()
    assert.equal(outcome.exitCode, 0, outcome.output)
    assert.deepEqual(JSON.parse(outcome.output).tests.map(test => test.status), ['passed'])
  } finally {
    child.kill()
    await closed
  }
}

main().catch(error => {
  console.error(error)
  process.exitCode = 1
})
