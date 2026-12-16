import test from 'node:test';
import assert from 'node:assert/strict';
import { createPayload } from './publish-evidence.mjs';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { execFile } from 'node:child_process';
const execute = promisify(execFile);

// All identities, digests and URLs here are explicit test fixtures.
const env = () => ({
  PUBLISHED_TAGS: 'ghcr.io/example/services:42\nghcr.io/example/services:latest\nghcr.io/example/services:sha-abcdef0',
  PUBLISHED_DIGEST: `sha256:${'a'.repeat(64)}`, APP_VERSION: '42',
  GITHUB_REPOSITORY: 'Example/services', GITHUB_SHA: 'abcdef01'.repeat(5),
  GITHUB_REF: 'refs/heads/main', GITHUB_RUN_ID: '12345', GITHUB_RUN_ATTEMPT: '1',
});
const publishedAt = '2026-11-09T18:00:00.000Z';
const payload = () => createPayload(env(), publishedAt);
test('rejects malformed source metadata without repairing it', () => {
  const invalid = {
    PUBLISHED_TAGS: ['', 'ghcr.io/example/services:latest\nghcr.io/other/services:42', 'ghcr.io/example/services:bad/tag', 'ghcr.io/example/services:latest\n', 'ghcr.io/example/services:latest\nghcr.io/example/services:latest', 'ghcr.io/Example/services:latest'],
    PUBLISHED_DIGEST: ['sha256:abc', `sha256:${'A'.repeat(64)}`, ' sha256:' + 'a'.repeat(64)],
    APP_VERSION: ['0', '1.2.3', ' 42', '01'], GITHUB_SHA: ['abc', 'A'.repeat(40)],
    GITHUB_REPOSITORY: ['example', 'owner/repo/extra', '../repo'],
    GITHUB_REF: ['', 'main', 'refs/heads/bad name', 'refs/heads/a..b', 'refs/heads/a@{b', 'refs/heads//main', 'refs/heads/main/', 'refs/heads/main.lock', 'refs/heads/.hidden'],
    GITHUB_RUN_ID: ['1x', '0', '01'], GITHUB_RUN_ATTEMPT: ['0', '1.5', '9007199254740992'],
  };
  for (const [key, values] of Object.entries(invalid)) {
    for (const value of [...values, undefined]) {
      assert.throws(() => createPayload({ ...env(), [key]: value }, publishedAt), undefined, key);
    }
  }
  for (const time of ['yesterday', '2026-02-30T00:00:00.000Z', '2026-11-09T18:00:00+00:00']) {
    assert.throws(() => createPayload(env(), time));
  }
});

test('supports an image name different from its GitHub source repository', () => {
  const custom = createPayload({ ...env(), GITHUB_REPOSITORY: 'Example/finance-typescript', PUBLISHED_TAGS: 'ghcr.io/example/finance:latest\nghcr.io/example/finance:42' }, publishedAt);
  assert.equal(custom.repository, 'ghcr.io/example/finance');
  assert.equal(custom.sourceRepository, 'Example/finance-typescript');
  assert.deepEqual(custom.tags, ['latest', '42']);
});

test('Tasks script-produced tags preserve latest omission on old publication reruns', () => {
  for (const tags of [['42', 'latest'], ['42']]) {
    const captured = createPayload({
      ...env(), GITHUB_REPOSITORY: 'everyonesoftware/tasks',
      PUBLISHED_TAGS: tags.map(tag => `ghcr.io/everyonesoftware/tasks:${tag}`).join('\n'),
    }, publishedAt);
    assert.equal(captured.repository, 'ghcr.io/everyonesoftware/tasks');
    assert.equal(captured.version, '42');
    assert.deepEqual(captured.tags, tags);
  }
  // Unknown shell output still fails closed at capture time, before writing evidence.
  for (const references of ['docker.io/everyonesoftware/tasks:42', 'ghcr.io/everyonesoftware/tasks:42\nghcr.io/other/image:latest']) {
    assert.throws(() => createPayload({ ...env(), PUBLISHED_TAGS: references }, publishedAt));
  }
});

test('publisher capture accepts the exact GHCR repositories supported by the evidence format', () => {
  for (const repository of ['ghcr.io/example/my__app', 'ghcr.io/example/my--app', 'ghcr.io/example/nested/app']) {
    assert.equal(createPayload({ ...env(), PUBLISHED_TAGS: `${repository}:latest` }, publishedAt).repository, repository);
  }
  for (const repository of ['ghcr.io/example/bad___app', 'ghcr.io/example/' + 'a'.repeat(256)]) {
    assert.throws(() => createPayload({ ...env(), PUBLISHED_TAGS: `${repository}:latest` }, publishedAt));
  }
  assert.throws(() => createPayload({ ...env(), PUBLISHED_TAGS: Array.from({ length: 65 }, (_, i) => `ghcr.io/example/app:tag-${i}`).join('\n') }, publishedAt));
});

test('CLI captures immutable publication evidence, refusing to overwrite', async t => {
  const directory = await mkdtemp(join(process.env.TMPDIR || process.cwd(), 'publish-evidence-test-'));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const path = join(directory, 'evidence', 'published.json');
  const output = join(directory, 'github-output');
  const captureEnv = { ...process.env, ...env(), PUBLICATION_EVIDENCE_PATH: path, GITHUB_OUTPUT: output };
  await execute(process.execPath, ['scripts/publish-evidence.mjs'], { env: captureEnv });
  const captured = await readFile(path, 'utf8');
  const record = JSON.parse(captured);
  assert.deepEqual({ ...record, publishedAt }, payload());
  assert.equal(new Date(record.publishedAt).toISOString(), record.publishedAt);
  const outputs = await readFile(output, 'utf8');
  assert.ok(outputs.includes(`published_at=${record.publishedAt}\n`));
  assert.ok(outputs.includes(`tags=${JSON.stringify(record.tags)}\n`));
  assert.ok(outputs.includes('artifact=services-publish-12345-1\n'));
  await assert.rejects(execute(process.execPath, ['scripts/publish-evidence.mjs'], { env: captureEnv }));
  assert.equal(await readFile(path, 'utf8'), captured);
  await assert.rejects(execute(process.execPath, ['scripts/publish-evidence.mjs', 'send'], { env: captureEnv }), /Invalid command/);
});

test('captures actual published bare tags and root digest in the contract', () => {
  assert.deepEqual(payload(), {
    schemaVersion: 1, repository: 'ghcr.io/example/services',
    tags: ['42', 'latest', 'sha-abcdef0'], digest: env().PUBLISHED_DIGEST,
    version: '42', sourceRepository: 'Example/services', commit: env().GITHUB_SHA,
    ref: 'refs/heads/main', runId: '12345', runAttempt: 1,
    runUrl: 'https://github.com/Example/services/actions/runs/12345', publishedAt,
  });
});
