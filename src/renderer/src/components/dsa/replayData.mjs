export const MAX_REPLAY_BYTES = 2 * 1024 * 1024
const MAX_SOURCE_LINES = 4000

function isRecord(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

export function captureCppReplay({ source, args, inferredInput, frames, result, truncated }) {
  const lineCount = source.split('\n').length

  return {
    format: 'compile-replay',
    version: 1,
    language: 'cpp',
    source,
    input: { args, inferred: inferredInput },
    output: {
      actual: result.stdout || '',
      diagnostics: result.stderr || '',
      exitCode: truncated ? null : (result.exitCode ?? 0)
    },
    truncated,
    frames: frames.map((frame) => {
      const line = frame?.line
      return {
        line: Number.isInteger(line) && line >= 1 && line <= lineCount ? line : null,
        event: typeof frame?.event === 'string' ? frame.event : '',
        variables: isRecord(frame?.variables) ? frame.variables : {},
        state: frame?.dataStructureState ?? null,
        callStack: Array.isArray(frame?.callStack) ? frame.callStack : []
      }
    })
  }
}

export function serializeReplay(replay, expectedOutput) {
  if (replay.source.split('\n').length > MAX_SOURCE_LINES) {
    throw new Error('Replays support up to 4,000 source lines. Capture a shorter example and try again.')
  }
  const output = { ...replay.output, expected: expectedOutput || null }
  const json = JSON.stringify({ ...replay, output }, null, 2) + '\n'
  if (new TextEncoder().encode(json).length > MAX_REPLAY_BYTES) {
    throw new Error('This replay exceeds 2 MiB. Use a smaller input or capture a shorter run.')
  }
  return json
}

export function embedReplay(viewerTemplate, json) {
  const marker = '<script type="application/json" id="replay-data">null</script>'
  if (!viewerTemplate.includes(marker)) throw new Error('The replay viewer is missing its data block.')
  // Escaping "<" protects the HTML script boundary, including source comments and stdout.
  return viewerTemplate.replace(marker, () =>
    '<script type="application/json" id="replay-data">' +
    json.replaceAll('<', '\\u003c') + '</script>'
  )
}
