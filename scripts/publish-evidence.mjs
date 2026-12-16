import { appendFile, mkdir, writeFile } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';
import { pathToFileURL } from 'node:url';

export function createPayload(env, publishedAt = new Date().toISOString()) {
  check(typeof env.PUBLISHED_TAGS === 'string' && env.PUBLISHED_TAGS.length > 0, 'PUBLISHED_TAGS');
  const references = env.PUBLISHED_TAGS.split('\n');
  const repository = references[0].slice(0, references[0].lastIndexOf(':'));
  check(references.every(reference => reference.startsWith(`${repository}:`) && reference.split(':').length === 2), 'PUBLISHED_TAGS');
  check(/^[1-9]\d*$/.test(env.GITHUB_RUN_ATTEMPT ?? '') && Number.isSafeInteger(Number(env.GITHUB_RUN_ATTEMPT)), 'GITHUB_RUN_ATTEMPT');
  const payload = {
    schemaVersion: 1, repository,
    tags: references.map(reference => reference.slice(reference.lastIndexOf(':') + 1)),
    digest: env.PUBLISHED_DIGEST, version: env.APP_VERSION,
    sourceRepository: env.GITHUB_REPOSITORY, commit: env.GITHUB_SHA,
    ref: env.GITHUB_REF, runId: env.GITHUB_RUN_ID, runAttempt: Number(env.GITHUB_RUN_ATTEMPT),
    runUrl: `https://github.com/${env.GITHUB_REPOSITORY}/actions/runs/${env.GITHUB_RUN_ID}`,
    publishedAt,
  };
  validatePayload(payload);
  return payload;
}

function check(condition, field) {
  if (!condition) throw new Error(`Invalid ${field}`);
}

export function validatePayload(payload) {
  check(payload && typeof payload === 'object' && !Array.isArray(payload), 'payload');
  const fields = ['schemaVersion', 'repository', 'tags', 'digest', 'version', 'sourceRepository', 'commit', 'ref', 'runId', 'runAttempt', 'runUrl', 'publishedAt'];
  check(Object.keys(payload).length === fields.length && fields.every(key => Object.hasOwn(payload, key)), 'payload fields');
  const matches = (field, pattern) => check(typeof payload[field] === 'string' && pattern.test(payload[field]), field);
  check(payload.schemaVersion === 1, 'schemaVersion');
  matches('repository', /^ghcr\.io\/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:\/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)+$/);
  check(payload.repository.length <= 255, 'repository');
  check(Array.isArray(payload.tags) && payload.tags.length > 0 && payload.tags.length <= 64 && payload.tags.every(tag => typeof tag === 'string' && /^[\w][\w.-]{0,127}$/.test(tag)) && new Set(payload.tags).size === payload.tags.length, 'tags');
  matches('digest', /^sha256:[a-f0-9]{64}$/);
  matches('version', /^[1-9]\d*$/);
  matches('sourceRepository', /^[A-Za-z0-9][A-Za-z0-9-]*\/[A-Za-z0-9_][A-Za-z0-9_.-]*$/);
  // Image names need not match the source repo (e.g. finance vs finance-typescript).
  matches('commit', /^[a-f0-9]{40}$/);
  matches('ref', /^refs\/(heads|tags)\/[^\s\x00-\x1f\x7f~^:?*\[\\]+$/);
  check(!payload.ref.includes('..') && !payload.ref.includes('@{') && payload.ref.split('/').every(part => part && !part.startsWith('.') && !part.endsWith('.lock')) && !payload.ref.endsWith('.'), 'ref');
  matches('runId', /^[1-9]\d*$/);
  check(Number.isSafeInteger(payload.runAttempt) && payload.runAttempt > 0, 'runAttempt');
  check(payload.runUrl === `https://github.com/${payload.sourceRepository}/actions/runs/${payload.runId}`, 'runUrl');
  matches('publishedAt', /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$/);
  const timestamp = new Date(payload.publishedAt);
  check(Number.isFinite(timestamp.getTime()) && timestamp.toISOString() === payload.publishedAt, 'publishedAt');
}

export async function captureEvidence(env) {
  const path = env.PUBLICATION_EVIDENCE_PATH;
  check(typeof path === 'string' && path.length > 0 && path === path.trim() && !path.includes('\0'), 'payload path');
  const payload = createPayload(env);
  try {
    await mkdir(dirname(path), { recursive: true });
    await writeFile(path, JSON.stringify(payload) + '\n', { flag: 'wx', mode: 0o600 });
    if (env.GITHUB_OUTPUT) {
      const outputs = {
        repository: payload.repository, digest: payload.digest, tags: JSON.stringify(payload.tags),
        version: payload.version, published_at: payload.publishedAt,
        artifact: `services-publish-${payload.runId}-${payload.runAttempt}`,
      };
      await appendFile(env.GITHUB_OUTPUT, Object.entries(outputs).map(([key, value]) => `${key}=${value}\n`).join(''));
    }
  } catch { throw new Error('Invalid payload or output file'); }
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  try {
    check(process.argv.length === 2, 'command');
    await captureEvidence(process.env);
    console.log('Publication evidence captured');
  } catch (error) {
    const safe = /^Invalid [A-Za-z_ ]+$/.test(error.message) ? error.message : 'operation failed';
    console.error(`Publication evidence failed: ${safe}`);
    process.exitCode = 1;
  }
}
