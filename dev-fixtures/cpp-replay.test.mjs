import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { captureCppReplay, embedReplay, serializeReplay } from '../src/renderer/src/components/dsa/replayData.mjs'

const template = readFileSync(new URL('../src/renderer/replay.html', import.meta.url), 'utf8')
const source = 'int answer = 4;\n// Literal text </script> and $&'

function capture(overrides = {}) {
  return captureCppReplay({
    source,
    args: [[2, 4], 3],
    inferredInput: false,
    frames: [
      { line: 1, event: 'assign', variables: { answer: 4 } },
      { line: -1, event: 'return', dataStructureState: [4], callStack: [{ fn: 'sum', args: [[4]] }] }
    ],
    result: { stdout: '4', stderr: '', exitCode: 1 },
    truncated: false,
    ...overrides
  })
}

test('exports the original C++ run and normalizes unknown source lines', () => {
  const replay = JSON.parse(serializeReplay(capture(), '3'))
  assert.equal(replay.source, source)
  assert.deepEqual(replay.input, { args: [[2, 4], 3], inferred: false })
  assert.deepEqual(replay.output, { actual: '4', diagnostics: '', exitCode: 1, expected: '3' })
  assert.deepEqual(replay.frames, [
    { line: 1, event: 'assign', variables: { answer: 4 }, state: null, callStack: [] },
    { line: null, event: 'return', variables: {}, state: [4], callStack: [{ fn: 'sum', args: [[4]] }] }
  ])
})

test('embeds source text without closing the viewer data block', () => {
  const json = serializeReplay(capture({ truncated: true }), '')
  const html = embedReplay(template, json)
  const embedded = html.match(/id="replay-data">([\s\S]*?)<\/script>/)?.[1]
  assert.ok(embedded)
  assert.equal(embedded.includes('<'), false)
  assert.deepEqual(JSON.parse(embedded), JSON.parse(json))
  assert.equal(JSON.parse(embedded).output.exitCode, null)
})

test('rejects a replay beyond the JSON viewer size limit', () => {
  const replay = capture({ result: { stdout: 'ä'.repeat(1024 * 1024) } })
  assert.throws(() => serializeReplay(replay, ''), /exceeds 2 MiB/)
})
