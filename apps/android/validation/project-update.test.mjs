import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const source = name => readFileSync(new URL(`../app/src/main/java/com/everyonesoftware/services/${name}.kt`, import.meta.url), 'utf8');
test('native review requires a fresh review request before the only project-update submission', () => {
 assert.match(source('AppModel'), /client\.reviewProjectUpdate\(/);
 assert.match(source('ServerApi'), /"update-review"/);
 assert.doesNotMatch(source('ServerApi'), /fun update\(project: String\)/);
});
