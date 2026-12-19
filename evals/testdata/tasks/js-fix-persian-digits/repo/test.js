const assert = require('node:assert');
const { toPersianDigits } = require('./digits.js');

assert.strictEqual(toPersianDigits('1404'), '۱۴۰۴');
assert.strictEqual(toPersianDigits(42), '۴۲');
assert.strictEqual(toPersianDigits('no digits'), 'no digits');

console.log('ok');
