const assert = require('node:assert');
const { slugify } = require('./slug.js');

assert.strictEqual(slugify('  Hello World  '), 'hello-world');
assert.strictEqual(slugify('Yarkar Agent'), 'yarkar-agent');

console.log('ok');
