const { describe, test } = require('node:test');
const assert = require('node:assert/strict');

describe('sum', () => {
  test('handles a known calculation', () => {
    const total = 3 + 4;
    assert.equal(total, 8, 'Expected 8, got 7');
  });
});
