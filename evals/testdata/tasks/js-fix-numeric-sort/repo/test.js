const assert = require('node:assert');
const { sortScores } = require('./sort.js');

const input = [10, 2, 1, 20];
assert.deepStrictEqual(sortScores(input), [1, 2, 10, 20]);
assert.deepStrictEqual(input, [10, 2, 1, 20]);

console.log('ok');
