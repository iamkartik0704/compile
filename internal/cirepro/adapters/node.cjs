const { resolve, relative } = require('node:path');
const { run } = require('node:test');

async function main() {
  const selection = process.argv[2];
  const cwd = process.cwd();
  const details = new Map();
  const tests = [];
  let completed = false;
  let success = false;
  const options = { cwd, concurrency: false, isolation: 'process' };
  if (selection) options.files = [resolve(cwd, selection)];

  for await (const { type, data } of run(options)) {
    if (type === 'test:fail' && data.entryFile && !data.todo &&
        data.details?.error?.failureType !== 'subtestsFailed' && !details.has(data.entryFile)) {
      const error = data.details?.error;
      details.set(data.entryFile, String(error?.cause?.message || error?.message || data.name).slice(0, 4000));
    }
    if (type !== 'test:summary') continue;
    if (!data.file) {
      completed = true;
      success = data.success;
      continue;
    }

    const name = relative(cwd, data.file);
    const status = data.success ? (data.counts.passed > 0 ? 'passed' : 'skipped') : 'failed';
    tests.push({ name, status, detail: details.get(data.file) || '' });
  }
  if (!completed) throw new Error('Node did not emit a final test summary.');
  process.stdout.write(JSON.stringify({ tests }));
  process.exitCode = success ? 0 : 1;
}

main().catch((error) => {
  process.stderr.write(String(error) + '\n');
  process.exitCode = 24;
});
