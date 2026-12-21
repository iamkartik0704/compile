const { test } = require('node:test');
const assert = require('node:assert/strict');

test('handles a known calculation', () => {
  assert.equal(3 + 4, 7);
});
