import test from 'node:test';
import assert from 'node:assert/strict';
import { access, readFile } from 'node:fs/promises';
const workflow = (await readFile(new URL('../.github/workflows/verify-and-publish.yml', import.meta.url), 'utf8')).replaceAll('\r\n', '\n');
const job = name => workflow.match(new RegExp(`^  ${name}:\\n[\\s\\S]*?(?=^  [a-z][\\w-]*:|$(?![\\s\\S]))`, 'm'))?.[0] ?? '';

test('serializes GHCR publications and native release writes without blocking unrelated PRs', () => {
  const concurrency = workflow.slice(workflow.indexOf('\nconcurrency:'), workflow.indexOf('\njobs:'));
  assert.match(concurrency, /github\.event_name == 'pull_request'/);
  assert.match(concurrency, /github\.event\.pull_request\.number/);
  assert.match(concurrency, /services-publish-/);
  assert.match(concurrency, /cancel-in-progress: false/);
  assert.match(concurrency, /queue: max/);
});

test('preserves build gates and captures root action digest immediately after successful push', () => {
  assert.match(job('verify'), /go test \.\/\.\.\./);
  assert.match(job('verify'), /npm test/);
  assert.match(job('verify'), /npm run build/);
  assert.match(job('verify'), /node --test scripts\/\*\.test\.mjs/);
  const publish = job('publish');
  assert.match(publish, /if: github\.event_name != 'pull_request'/);
  assert.match(publish, /id: push\n\s+uses: docker\/build-push-action@v7/);
  assert.match(publish, /labels: \$\{\{ steps\.meta\.outputs\.labels \}\}\n\n      - name: Capture/);
  assert.match(publish, /PUBLISHED_DIGEST: \$\{\{ steps\.push\.outputs\.digest \}\}/);
  assert.match(publish, /PUBLISHED_TAGS: \$\{\{ steps\.meta\.outputs\.tags \}\}/);
  assert.match(publish, /APP_VERSION: \$\{\{ needs\.verify\.outputs\.version \}\}/);
  assert.match(publish, /uses: actions\/upload-artifact@/);
  assert.match(publish, /publication_artifact: \$\{\{ steps\.capture\.outputs\.artifact \}\}/);
  assert.match(publish, /continue-on-error: true/g);
  assert.doesNotMatch(publish, /imagetools|manifest inspect|curl/);
});

test('workflow no longer grants notification permissions or joins a private network', async () => {
  assert.doesNotMatch(workflow, /id-token:|tailscale\/github-action|TAILSCALE_|SERVICES_PUBLISH_|notification-failure|^  notify:/im);
  await assert.rejects(access(new URL('../.github/workflows/services-connection-test.yml', import.meta.url)), { code: 'ENOENT' });
});
