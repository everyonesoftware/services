import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync, mkdirSync, mkdtempSync, copyFileSync, rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {inflateSync} from 'node:zlib';
import {execFileSync} from 'node:child_process';

const windows = new URL('../', import.meta.url);
const sizes = [16, 24, 32, 48, 64, 128, 256];
const asset = name => readFileSync(new URL(`Services.App/Assets/${name}`, windows));
const signature = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);

function crc32(bytes) {
  let crc = 0xffffffff;
  for (const byte of bytes) {
    crc ^= byte;
    for (let bit = 0; bit < 8; bit++) crc = (crc >>> 1) ^ ((crc & 1) ? 0xedb88320 : 0);
  }
  return (crc ^ 0xffffffff) >>> 0;
}

// Decode the generator's non-interlaced, unfiltered RGBA PNG format; do not
// mistake a valid PNG signature or ICO directory for decodable image data.
function decodePng(bytes, size) {
  assert.deepEqual(bytes.subarray(0, 8), signature);
  let offset = 8, header = false, ended = false;
  const compressed = [];
  while (offset < bytes.length) {
    assert.ok(offset + 12 <= bytes.length, 'truncated chunk');
    const length = bytes.readUInt32BE(offset);
    const end = offset + 12 + length;
    assert.ok(end <= bytes.length, 'truncated chunk data');
    const kind = bytes.toString('ascii', offset + 4, offset + 8);
    const data = bytes.subarray(offset + 8, end - 4);
    assert.equal(bytes.readUInt32BE(end - 4), crc32(bytes.subarray(offset + 4, end - 4)), 'PNG chunk CRC');
    if (!header) assert.equal(kind, 'IHDR');
    if (kind === 'IHDR') {
      assert.equal(header, false);
      assert.equal(length, 13);
      assert.equal(data.readUInt32BE(0), size);
      assert.equal(data.readUInt32BE(4), size);
      assert.deepEqual([...data.subarray(8)], [8, 6, 0, 0, 0], '8-bit non-interlaced RGBA');
      header = true;
    } else if (kind === 'IDAT') compressed.push(data);
    else if (kind === 'IEND') {
      assert.equal(length, 0);
      assert.equal(end, bytes.length, 'no trailing PNG bytes');
      ended = true;
    } else assert.fail(`unexpected chunk ${kind}`);
    offset = end;
  }
  assert.ok(header && ended && compressed.length > 0);
  const stride = size * 4;
  const raw = inflateSync(Buffer.concat(compressed), {maxOutputLength: size * (stride + 1)});
  assert.equal(raw.length, size * (stride + 1));
  const rgba = Buffer.alloc(size * stride);
  for (let y = 0; y < size; y++) {
    assert.equal(raw[y * (stride + 1)], 0, 'generator uses unfiltered rows');
    raw.copy(rgba, y * stride, y * (stride + 1) + 1, (y + 1) * (stride + 1));
  }
  return {rgba, pixel: (x, y) => [...rgba.subarray((y * size + x) * 4, (y * size + x) * 4 + 4)]};
}

function icoImages(bytes) {
  assert.equal(bytes.readUInt16LE(0), 0);
  assert.equal(bytes.readUInt16LE(2), 1);
  assert.equal(bytes.readUInt16LE(4), sizes.length);
  let expectedOffset = 6 + sizes.length * 16;
  return sizes.map((size, i) => {
    const entry = 6 + i * 16;
    assert.equal(bytes[entry] || 256, size);
    assert.equal(bytes[entry + 1] || 256, size);
    assert.equal(bytes.readUInt16LE(entry + 2), 0, 'no palette/reserved flags');
    assert.equal(bytes.readUInt16LE(entry + 4), 1);
    assert.equal(bytes.readUInt16LE(entry + 6), 32);
    const length = bytes.readUInt32LE(entry + 8);
    assert.equal(bytes.readUInt32LE(entry + 12), expectedOffset, 'contiguous non-overlapping images');
    assert.ok(length > 0 && expectedOffset + length <= bytes.length);
    const png = bytes.subarray(expectedOffset, expectedOffset + length);
    expectedOffset += length;
    if (i === sizes.length - 1) assert.equal(expectedOffset, bytes.length, 'no trailing ICO bytes');
    return {size, png};
  });
}

test('Services ICO decodes every PNG size with green background, transparent corners and pulse ink', () => {
  const images = icoImages(asset('Services.ico'));
  for (const {size, png} of images) {
    const {rgba, pixel} = decodePng(png, size);
    assert.equal(pixel(0, 0)[3], 0, `${size}: transparent corner`);
    assert.deepEqual(pixel(Math.floor(size / 2), Math.floor(size / 8)), [35, 105, 91, 255], `${size}: Services green`);
    let ink = 0;
    for (let at = 0; at < rgba.length; at += 4) {
      if (rgba[at] === 255 && rgba[at + 1] === 254 && rgba[at + 2] === 250 && rgba[at + 3] === 255) ink++;
    }
    assert.ok(ink > 0, `${size}: opaque cream pulse pixels`);
    // Representative endpoints, peak and trough of the original 32px pulse.
    for (const [x, y] of [[7, 16], [14, 8], [19, 24], [25, 16]]) {
      // At 16px a horizontal stroke covers half a pixel (red channel 145).
      assert.ok(pixel(Math.floor(x * size / 32), Math.floor(y * size / 32))[0] >= 145, `${size}: pulse near ${x},${y}`);
    }
  }
  assert.deepEqual(images.at(-1).png, asset('Services.png'));
});

test('PNG decoder rejects corrupt chunk bytes and truncated image streams', () => {
  const png = icoImages(asset('Services.ico'))[0].png;
  const corrupt = Buffer.from(png);
  corrupt[40] ^= 1;
  assert.throws(() => decodePng(corrupt, 16), /PNG chunk CRC/);
  assert.throws(() => decodePng(png.subarray(0, -1), 16), /truncated chunk/);
});

test('icon generator regenerates exact committed bytes twice without modifying checkout assets', () => {
  const scratch = mkdtempSync(join(process.env.TMPDIR || tmpdir(), 'services-branding-'));
  try {
    const scripts = join(scratch, 'apps/windows/scripts');
    const publicDir = join(scratch, 'web/public');
    mkdirSync(scripts, {recursive: true});
    mkdirSync(publicDir, {recursive: true});
    copyFileSync(new URL('scripts/generate-icons.mjs', windows), join(scripts, 'generate-icons.mjs'));
    copyFileSync(new URL('../../web/public/monitor.svg', windows), join(publicDir, 'monitor.svg'));
    for (let run = 0; run < 2; run++) {
      execFileSync(process.execPath, [join(scripts, 'generate-icons.mjs')], {cwd: scratch, stdio: 'pipe'});
      for (const name of ['Services.ico', 'Services.png']) {
        assert.deepEqual(readFileSync(join(scratch, 'apps/windows/Services.App/Assets', name)), asset(name), `${name}: deterministic run ${run + 1}`);
      }
    }
  } finally { rmSync(scratch, {recursive: true, force: true}); }
});
