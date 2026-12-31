#!/usr/bin/env node
/**
 * Reproducible Mozilla NSS Fallback Root CA Bundle Updater (`scripts/update-fallback-roots.mjs`).
 *
 * Fetches Mozilla's canonical `certdata.txt` from mozilla-release (or reads `--input <path>`),
 * keeps only unexpired X.509 certificates whose trust record has
 * `CKA_TRUST_SERVER_AUTH = CKT_NSS_TRUSTED_DELEGATOR`, preserves any
 * `CKA_NSS_SERVER_DISTRUST_AFTER` constraint as a `# Distrust-After: <RFC3339>` comment above
 * the certificate block, and writes `internal/fallbackroots/roots.pem`.
 *
 * Zero external npm dependencies (Node stdlib only).
 *
 * Usage:
 *   node scripts/update-fallback-roots.mjs               # refresh roots.pem from Mozilla
 *   node scripts/update-fallback-roots.mjs --check       # offline integrity check (used in release preflight)
 *   node scripts/update-fallback-roots.mjs --check --online  # compare roots.pem against live Mozilla certdata.txt
 *   node scripts/update-fallback-roots.mjs --input certdata.txt
 */

import { createHash, X509Certificate } from 'node:crypto';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

export const CERTDATA_SOURCE_URL =
  'https://hg-edge.mozilla.org/releases/mozilla-release/raw-file/default/security/nss/lib/ckfw/builtins/certdata.txt';

const scriptDir = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(scriptDir, '..');
const rootsOutPath = join(repoRoot, 'internal', 'fallbackroots', 'roots.pem');
const rootsShaPath = join(repoRoot, 'internal', 'fallbackroots', 'roots.sha256');
const licensePath = join(repoRoot, 'internal', 'fallbackroots', 'LICENSE.MPL-2.0');

function sha256Hex(text) {
  return createHash('sha256').update(text, 'utf8').digest('hex');
}

function decodeOctalLines(lines) {
  const bytes = [];
  for (const line of lines) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    for (let i = 0; i < trimmed.length; ) {
      if (trimmed[i] === '\\' && i + 3 < trimmed.length) {
        const oct = trimmed.slice(i + 1, i + 4);
        if (/^[0-7]{3}$/.test(oct)) {
          bytes.push(parseInt(oct, 8));
          i += 4;
          continue;
        }
      }
      throw new Error(`Unexpected token in MULTILINE_OCTAL at: ${trimmed.slice(i, i + 16)}`);
    }
  }
  return Buffer.from(bytes);
}

function unquoteUTF8(raw) {
  const trimmed = raw.trim();
  if (!trimmed.startsWith('"') || !trimmed.endsWith('"')) {
    return trimmed;
  }
  const inner = trimmed.slice(1, -1);
  // NSS escapes non-ASCII bytes in UTF8 strings as \xNN or \NNN octal sequences.
  const bytes = [];
  for (let i = 0; i < inner.length; ) {
    if (inner[i] === '\\' && i + 3 < inner.length && inner[i + 1] === 'x' && /^[0-9a-fA-F]{2}$/.test(inner.slice(i + 2, i + 4))) {
      bytes.push(parseInt(inner.slice(i + 2, i + 4), 16));
      i += 4;
      continue;
    }
    if (inner[i] === '\\' && i + 3 < inner.length && /^[0-7]{3}$/.test(inner.slice(i + 1, i + 4))) {
      bytes.push(parseInt(inner.slice(i + 1, i + 4), 8));
      i += 4;
      continue;
    }
    if (inner[i] === '\\' && i + 1 < inner.length) {
      bytes.push(inner.charCodeAt(i + 1));
      i += 2;
      continue;
    }
    const chBuf = Buffer.from(inner[i], 'utf8');
    for (const b of chBuf) bytes.push(b);
    i += 1;
  }
  return Buffer.from(bytes).toString('utf8').replace(/[\r\n]+/g, ' ').trim();
}

function parseNssUTCTime(buf) {
  const text = buf.toString('ascii').trim();
  // NSS CKA_NSS_SERVER_DISTRUST_AFTER stores UTCTime "YYMMDDHHMMSSZ" (or GeneralizedTime "YYYYMMDDHHMMSSZ").
  let m = /^(\d{2})(\d{2})(\d{2})(\d{2})(\d{2})(\d{2})Z$/.exec(text);
  let year;
  let rest;
  if (m) {
    const yy = parseInt(m[1], 10);
    year = yy >= 50 ? 1900 + yy : 2000 + yy;
    rest = m.slice(2);
  } else {
    m = /^(\d{4})(\d{2})(\d{2})(\d{2})(\d{2})(\d{2})Z$/.exec(text);
    if (!m) {
      throw new Error(`Unsupported CKA_NSS_SERVER_DISTRUST_AFTER timestamp: ${JSON.stringify(text)}`);
    }
    year = parseInt(m[1], 10);
    rest = m.slice(2);
  }
  const [mm, dd, hh, mi, ss] = rest;
  const iso = `${String(year).padStart(4, '0')}-${mm}-${dd}T${hh}:${mi}:${ss}Z`;
  if (Number.isNaN(Date.parse(iso))) {
    throw new Error(`Invalid parsed Distrust-After date: ${iso}`);
  }
  return iso;
}

function derToPem(der) {
  const b64 = der.toString('base64');
  const lines = ['-----BEGIN CERTIFICATE-----'];
  for (let i = 0; i < b64.length; i += 64) {
    lines.push(b64.slice(i, i + 64));
  }
  lines.push('-----END CERTIFICATE-----');
  return lines.join('\n');
}

export function compileRootsPem(rawText, nowMs = Date.now()) {
  const lines = String(rawText ?? '').split(/\r?\n/);
  const objects = [];
  let inData = false;
  let current = null;

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!inData) {
      if (line === 'BEGINDATA') inData = true;
      continue;
    }
    if (!line || line.startsWith('#')) continue;

    if (line.startsWith('CKA_CLASS ')) {
      if (current) objects.push(current);
      current = {};
    }
    if (!current) continue;

    const parts = line.split(/\s+/);
    const attr = parts[0];
    const type = parts[1];
    if (type === 'MULTILINE_OCTAL') {
      const octLines = [];
      for (i = i + 1; i < lines.length; i++) {
        if (lines[i].trim() === 'END') break;
        octLines.push(lines[i]);
      }
      current[attr] = decodeOctalLines(octLines);
    } else if (type === 'UTF8') {
      const rest = line.slice(line.indexOf('UTF8') + 4).trim();
      current[attr] = unquoteUTF8(rest);
    } else {
      current[attr] = parts.slice(2).join(' ');
    }
  }
  if (current) objects.push(current);

  const trustByKey = new Map();
  for (const obj of objects) {
    if (obj.CKA_CLASS !== 'CKO_NSS_TRUST') continue;
    if (!Buffer.isBuffer(obj.CKA_ISSUER) || !Buffer.isBuffer(obj.CKA_SERIAL_NUMBER)) continue;
    const key = `${obj.CKA_ISSUER.toString('hex')}:${obj.CKA_SERIAL_NUMBER.toString('hex')}`;
    trustByKey.set(key, obj);
  }

  const entries = [];
  const seenKeys = new Set();
  for (const obj of objects) {
    if (obj.CKA_CLASS !== 'CKO_CERTIFICATE') continue;
    if (obj.CKA_CERTIFICATE_TYPE !== 'CKC_X_509') continue;
    if (!Buffer.isBuffer(obj.CKA_ISSUER) || !Buffer.isBuffer(obj.CKA_SERIAL_NUMBER) || !Buffer.isBuffer(obj.CKA_VALUE)) {
      continue;
    }
    const key = `${obj.CKA_ISSUER.toString('hex')}:${obj.CKA_SERIAL_NUMBER.toString('hex')}`;
    if (seenKeys.has(key)) continue;
    const trust = trustByKey.get(key);
    if (!trust || trust.CKA_TRUST_SERVER_AUTH !== 'CKT_NSS_TRUSTED_DELEGATOR') continue;

    const cert = new X509Certificate(obj.CKA_VALUE);
    const notAfterMs = Date.parse(cert.validTo);
    if (!Number.isFinite(notAfterMs) || notAfterMs <= nowMs) {
      continue;
    }

    let distrustAfter = null;
    if (Buffer.isBuffer(obj.CKA_NSS_SERVER_DISTRUST_AFTER)) {
      distrustAfter = parseNssUTCTime(obj.CKA_NSS_SERVER_DISTRUST_AFTER);
    }

    seenKeys.add(key);
    entries.push({
      label: obj.CKA_LABEL || cert.subject.replace(/[\r\n]+/g, ', '),
      fingerprint256: cert.fingerprint256,
      distrustAfter,
      pem: derToPem(obj.CKA_VALUE),
    });
  }

  if (entries.length < 100) {
    throw new Error(`Refusing to write truncated fallback root bundle (count=${entries.length})`);
  }

  entries.sort((a, b) => a.fingerprint256.localeCompare(b.fingerprint256));

  const out = [
    '# Mozilla NSS Root CA Certificates (MPL-2.0)',
    `# Source: ${CERTDATA_SOURCE_URL}`,
    '# Generated by: node scripts/update-fallback-roots.mjs',
    `# Server-auth roots: ${entries.length}`,
    '',
  ];
  for (const entry of entries) {
    out.push(`# Label: ${entry.label}`);
    if (entry.distrustAfter) {
      out.push(`# Distrust-After: ${entry.distrustAfter}`);
    }
    out.push(entry.pem);
    out.push('');
  }
  return { pemText: out.join('\n'), count: entries.length };
}

export function validateRootsPem(pemText, nowMs = Date.now()) {
  const lines = String(pemText ?? '').replace(/\r\n/g, '\n').split('\n');
  let count = 0;
  let distrustCount = 0;
  let pendingDistrust = null;
  let inCert = false;
  let certLines = [];

  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!inCert) {
      if (line.startsWith('# Distrust-After:')) {
        const val = line.slice('# Distrust-After:'.length).trim();
        if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/.test(val) || Number.isNaN(Date.parse(val))) {
          throw new Error(`Invalid # Distrust-After comment: ${line}`);
        }
        pendingDistrust = val;
        continue;
      }
      if (line === '-----BEGIN CERTIFICATE-----') {
        inCert = true;
        certLines = [line];
      }
      continue;
    }

    certLines.push(line);
    if (line === '-----END CERTIFICATE-----') {
      const cert = new X509Certificate(certLines.join('\n'));
      const notAfterMs = Date.parse(cert.validTo);
      if (!Number.isFinite(notAfterMs) || notAfterMs <= nowMs) {
        throw new Error(`Embedded root certificate is expired: ${cert.subject} (validTo=${cert.validTo})`);
      }
      count += 1;
      if (pendingDistrust) distrustCount += 1;
      pendingDistrust = null;
      inCert = false;
      certLines = [];
    }
  }
  if (inCert) {
    throw new Error('Truncated PEM certificate block in roots.pem');
  }
  if (count < 100) {
    throw new Error(`Expected at least 100 server-auth roots in roots.pem, got ${count}`);
  }
  return { count, distrustCount };
}

const isMainModule =
  Boolean(process.argv[1]) &&
  resolve(process.argv[1]).replace(/\\/g, '/').endsWith('/update-fallback-roots.mjs') &&
  import.meta.url === pathToFileURL(resolve(process.argv[1])).href;

if (isMainModule) {
  const args = process.argv.slice(2);
  const checkOnly = args.includes('--check');
  const onlineCheck = args.includes('--online');
  const inputIdx = args.indexOf('--input');
  const inputPath = inputIdx >= 0 ? args[inputIdx + 1] : null;

  if (!existsSync(licensePath)) {
    console.error(`Missing MPL-2.0 license notice at ${licensePath}`);
    process.exit(1);
  }

  if (checkOnly && !onlineCheck && !inputPath) {
    if (!existsSync(rootsOutPath)) {
      console.error(`Missing ${rootsOutPath}. Run: node scripts/update-fallback-roots.mjs`);
      process.exit(1);
    }
    const curPem = readFileSync(rootsOutPath, 'utf8');
    const { count, distrustCount } = validateRootsPem(curPem);
    if (!existsSync(rootsShaPath)) {
      console.error(`Missing ${rootsShaPath}. Run: node scripts/update-fallback-roots.mjs`);
      process.exit(1);
    }
    const wantSha = readFileSync(rootsShaPath, 'utf8').trim().split(/\s+/)[0].toLowerCase();
    const gotSha = sha256Hex(curPem);
    if (wantSha !== gotSha) {
      console.error(`Fallback root bundle SHA-256 mismatch: pinned ${wantSha}, got ${gotSha}`);
      process.exit(1);
    }
    console.log(`Fallback root bundle OK (${count} roots, ${distrustCount} with Distrust-After constraints, sha256=${gotSha.slice(0, 12)}...).`);
    process.exit(0);
  }

  const rawSource = inputPath
    ? readFileSync(resolve(inputPath), 'utf8')
    : await (async () => {
        const resp = await fetch(CERTDATA_SOURCE_URL, { signal: AbortSignal.timeout(30_000) });
        if (!resp.ok) {
          await resp.body?.cancel();
          throw new Error(`Failed to fetch ${CERTDATA_SOURCE_URL}: HTTP ${resp.status}`);
        }
        return await resp.text();
      })();

  const { pemText, count } = compileRootsPem(rawSource);
  validateRootsPem(pemText);

  if (checkOnly) {
    const curPem = existsSync(rootsOutPath) ? readFileSync(rootsOutPath, 'utf8').replace(/\r\n/g, '\n') : '';
    if (curPem !== pemText) {
      console.error('Vendored fallback root bundle is out of sync with Mozilla NSS. Run: node scripts/update-fallback-roots.mjs');
      process.exit(1);
    }
    console.log(`Fallback root bundle matches upstream Mozilla NSS (${count} roots).`);
    process.exit(0);
  }

  writeFileSync(rootsOutPath, pemText, 'utf8');
  writeFileSync(rootsShaPath, `${sha256Hex(pemText)}  roots.pem\n`, 'utf8');
  console.log(`Wrote ${rootsOutPath} (${count} roots, ${Buffer.byteLength(pemText, 'utf8')} bytes).`);
}
