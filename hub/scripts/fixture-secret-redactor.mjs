#!/usr/bin/env node
/**
 * Deterministic Secret-Token Redactor & CI Fixture Gate (`hub/scripts/fixture-secret-redactor.mjs`).
 *
 * Redacts secret-scanning token families with fixed, same-length placeholders when recording
 * live adapter fixtures (`npm run adapter:test <id> <url> --record`), and fails CI (`--check`)
 * if any unredacted secret pattern appears in recorded adapter/test fixtures:
 *   - Google API keys (`AIza...` -> `AIzaREDACTED0000...`), also base64-encoded (`QUl6Y...` -> `QUl6YVJFREFDVEVE...`)
 *   - API `sk-` keys (`sk-...` -> `sk-REDACTED-0000...`)
 *   - GitHub tokens (`ghp_...`, `gho_...`, `ghu_...`, `ghs_...`, `ghr_...`, `github_pat_...`)
 *   - AWS Access Key IDs (`AKIA...`, `ASIA...`)
 *   - Slack tokens (`xoxa-...`, `xoxb-...`, `xoxp-...`, `xoxr-...`, `xoxs-...`)
 *   - 3-part base64url JWTs (`eyJ...eyJ...sig` -> `eyJREDACTED0...eyJREDACTED0...REDACTED0...`)
 *   - `sk_live_` / `pk_test_` style keys and `pk.eyJ...` map tokens
 *   - values stored under a credential name, in any spelling of it: a quoted `apiKey`, `accessToken`, `searchKey`...
 *     value, or a `?key=` / `?api_key=` / `?access_token=` / `?x-algolia-api-key=` query value
 *
 * A token with a fixed prefix is matched wherever it stands. A token without one (a bare hex string) is matched by the
 * name it is stored under, so the name lists below are the place to add a new spelling.
 */

import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

function padToLength(prefix, targetLen) {
  if (prefix.length >= targetLen) return prefix.slice(0, targetLen);
  return prefix + '0'.repeat(targetLen - prefix.length);
}

// Names a page or an API gives to a credential, with the environment some configs append (`apiKeyProduction`). A
// quoted value or a query value stored under one of them is redacted when it looks generated: 16 to 128 token
// characters with at least one digit and one letter. The quotes may be escaped several times over, as in JSON kept
// inside a JSON string.
const CREDENTIAL_NAME =
  '(?:api[_-]?key|access[_-]?token|search[_-]?key|auth[_-]?token|client[_-]?secret|subscription[_-]?key|passkey)(?:[_-]?(?:production|prod|staging|stage|dev|test|live|public))?';
const QUOTE = '\\\\{0,7}["\']';
const GENERATED_VALUE = '(?![^"\'\\&\\s]*(?:REDACTED|YOUR_))(?=[0-9A-Za-z_.~+/=-]*[0-9])(?=[0-9A-Za-z_.~+/=-]*[A-Za-z])[0-9A-Za-z_.~+/=-]{16,128}';
const NAMED_CREDENTIAL_RE = new RegExp(
  `(${CREDENTIAL_NAME}(?:${QUOTE})?\\s{0,8}[:=]\\s{0,8}${QUOTE})${GENERATED_VALUE}(?=${QUOTE})`,
  'gi',
);
const CREDENTIAL_QUERY_RE = new RegExp(
  `([?&](?:amp;)?(?:x-algolia-api-key|[0-9A-Za-z_.-]{0,48}${CREDENTIAL_NAME})=)${GENERATED_VALUE.replace('{16,128}', '{16,128}(?![0-9A-Za-z_.~+/=-])')}`,
  'gi',
);

// Keeps the name part of a match (its first capture group) and replaces the value after it, at the same length.
function redactAfterName(match, name) {
  return `${name}${padToLength('REDACTED', match.length - name.length)}`;
}

export const SECRET_PATTERNS = [
  {
    name: 'google_api_key',
    // No word boundary in front: a key can follow an underscore (`key_AIza...`). A letter, digit, `+` or `/` in front
    // means the text is the inside of a longer encoded value.
    regex: /(?<![0-9A-Za-z+/])AIza(?!REDACTED)[0-9A-Za-z_-]{35}\b/g,
    redact: (m) => padToLength('AIzaREDACTED', m.length),
  },
  {
    // A Google API key stored base64-encoded (Squarespace pages carry one as `gmRenderKey`): base64 of "AIza" plus
    // 35 chars is 52 chars starting `QUl6Y`. It redacts to base64 of the plain placeholder (`QUl6YVJFREFDVEVE...`).
    name: 'google_api_key_base64',
    regex: /(?<![0-9A-Za-z+/_-])QUl6Y(?!VJFREFDVEVE)[0-9A-Za-z+/_-]{47}(?![0-9A-Za-z+/=_-])/g,
    redact: () => Buffer.from(padToLength('AIzaREDACTED', 39)).toString('base64'),
  },
  {
    name: 'sk_token',
    regex: /\bsk-(?!REDACTED)(?:proj-|live-|test-|ant-)?[0-9A-Za-z_-]{20,}\b/g,
    redact: (m) => padToLength('sk-REDACTED-', m.length),
  },
  {
    name: 'prefixed_live_or_test_key',
    regex: /(?<![0-9A-Za-z])[spr]k_(?:live|test)_(?!REDACTED)[0-9A-Za-z]{10,}/g,
    redact: (m) => padToLength(`${m.slice(0, m.indexOf('_', 3) + 1)}REDACTED`, m.length),
  },
  {
    name: 'map_access_token',
    regex: /(?<![0-9A-Za-z])[ps]k\.eyJ(?!REDACTED)[0-9A-Za-z_-]{20,}\.(?!REDACTED)[0-9A-Za-z_-]{10,}/g,
    redact: (m) => {
      const [kind, payload, sig] = m.split('.');
      return `${kind}.${padToLength('eyJREDACTED', payload.length)}.${padToLength('REDACTED', sig.length)}`;
    },
  },
  {
    name: 'github_token',
    regex: /\b(?:(?:ghp|gho|ghu|ghs|ghr)_(?!REDACTED)[0-9A-Za-z]{30,}|github_pat_(?!REDACTED)[0-9A-Za-z_]{40,})\b/g,
    redact: (m) => {
      const pfx = m.startsWith('github_pat_') ? 'github_pat_REDACTED_' : `${m.slice(0, 4)}REDACTED`;
      return padToLength(pfx, m.length);
    },
  },
  {
    name: 'aws_access_key',
    regex: /\b(?:AKIA|ASIA)(?!REDACTED)[0-9A-Z]{16}\b/g,
    redact: (m) => padToLength(`${m.slice(0, 4)}REDACTED`, m.length),
  },
  {
    name: 'slack_token',
    regex: /\bxox[abpors]-(?!REDACTED)[0-9A-Za-z-]{10,}\b/g,
    redact: (m) => padToLength(`${m.slice(0, 5)}REDACTED-`, m.length),
  },
  {
    name: 'jwt',
    regex: /\beyJ(?!REDACTED)[0-9A-Za-z_-]{7,}\.eyJ(?!REDACTED)[0-9A-Za-z_-]{7,}\.(?!REDACTED)[0-9A-Za-z_-]{10,}\b/g,
    redact: (m) => {
      const [h, p, s] = m.split('.');
      return `${padToLength('eyJREDACTED', h.length)}.${padToLength('eyJREDACTED', p.length)}.${padToLength('REDACTED', s.length)}`;
    },
  },
  {
    name: 'searchanise_api_key',
    regex: /(\bsearchserverapi\d*\.com\/[^\s"']*?[?&]apiKey=)(?!YOUR_API_KEY|REDACTED)[0-9A-Za-z]{8,16}\b/g,
    redact: (m) => m.replace(/([?&]apiKey=)[0-9A-Za-z]{8,16}$/, '$1YOUR_API_KEY'),
  },
  {
    name: 'honeybadger_api_key',
    regex: /\bhbp_(?!REDACTED)[0-9A-Za-z]{28,48}\b/g,
    redact: (m) => padToLength('hbp_REDACTED', m.length),
  },
  {
    name: 'newrelic_browser_license_key',
    regex: /(\\?"licenseKey\\?"\s*:\s*\\?")(?!REDACTED)[0-9A-Za-z_-]{8,32}(\\?")/g,
    redact: (m) =>
      m.replace(/(\\?"licenseKey\\?"\s*:\s*\\?")([^"\\]+)(\\?")/, (_, pre, key, post) => `${pre}${padToLength('REDACTED', key.length)}${post}`),
  },
  {
    name: 'sentry_public_dsn',
    regex: /(https?:\/\/)(?!REDACTED)[0-9a-fA-F]{16,64}(@(?:[a-z0-9-]+\.)*ingest(?:\.[a-z]{2})?\.sentry\.io\/\d+)/g,
    redact: (m) =>
      m.replace(/(https?:\/\/)([0-9a-fA-F]{16,64})(@)/, (_, pre, key, at) => `${pre}${padToLength('REDACTED', key.length)}${at}`),
  },
  {
    name: 'affirm_public_api_key',
    regex: /((?:\\?["'])?public_api_key(?:\\?["'])?\s*:\s*\\?["'])(?!REDACTED)[0-9A-Z]{16,24}(\\?["'])/g,
    redact: (m) =>
      m.replace(/((?:\\?["'])?public_api_key(?:\\?["'])?\s*:\s*\\?["'])([0-9A-Z]{16,24})(\\?["'])/, (_, pre, key, post) => `${pre}${padToLength('REDACTED', key.length)}${post}`),
  },
  {
    name: 'iubenda_api_key',
    regex: /(_iub\.cons\.init\(\{(?:\s|\\[ntr])*(?:\\?["'])?api_key(?:\\?["'])?\s*:\s*\\?["'])(?!REDACTED)[0-9A-Za-z]{20,48}(\\?["'])/g,
    redact: (m) =>
      m.replace(/(_iub\.cons\.init\(\{(?:\s|\\[ntr])*(?:\\?["'])?api_key(?:\\?["'])?\s*:\s*\\?["'])([0-9A-Za-z]{20,48})(\\?["'])/, (_, pre, key, post) => `${pre}${padToLength('REDACTED', key.length)}${post}`),
  },
  {
    name: 'datadog_rum_client_token',
    regex: /\bpub(?!REDACTED)[0-9a-f]{32}\b/g,
    redact: (m) => padToLength('pubREDACTED', m.length),
  },
  {
    name: 'shopify_storefront_token',
    regex: /((?:\\?["'])?(?:X-Shopify-Storefront-Access-Token|storefrontAccessToken)(?:\\?["'])?\s*[:=]\s*\\?["'])(?!REDACTED)[0-9a-f]{32}(\\?["'])/gi,
    redact: (m) =>
      m.replace(/((?:\\?["'])?(?:X-Shopify-Storefront-Access-Token|storefrontAccessToken)(?:\\?["'])?\s*[:=]\s*\\?["'])([0-9a-f]{32})(\\?["'])/i, (_, pre, key, post) => `${pre}${padToLength('REDACTED', key.length)}${post}`),
  },
  {
    name: 'constructor_io_key',
    regex: /\bkey_(?!REDACTED)[0-9A-Za-z]{16}\b/g,
    redact: (m) => padToLength('key_REDACTED', m.length),
  },
  {
    name: 'powerreviews_api_key',
    regex: /((?:\\?["'])?pr_api_key(?:\\?["'])?\s*[:=]\s*\\?["'])(?!REDACTED)[0-9a-f-]{32,36}(\\?["'])/gi,
    redact: (m) =>
      m.replace(/((?:\\?["'])?pr_api_key(?:\\?["'])?\s*[:=]\s*\\?["'])([0-9a-f-]{32,36})(\\?["'])/i, (_, pre, key, post) => `${pre}${padToLength('REDACTED', key.length)}${post}`),
  },
  {
    name: 'builder_io_api_key',
    regex: /((?:[?&]|\\?["'])apiKey(?:\\?["'])?\s*[:=]\s*(?:\\?["'])?)(?!REDACTED|YOUR_API_KEY)(?=[0-9a-f]{32}\b)[0-9a-f]{32}/gi,
    redact: (m) =>
      m.replace(/([0-9a-f]{32})$/i, (key) => padToLength('REDACTED', key.length)),
  },
  {
    name: 'bazaarvoice_passkey',
    regex: /([?&]passkey=)(?!REDACTED|YOUR_API_KEY)[0-9A-Za-z]{20,40}\b/gi,
    redact: (m) =>
      m.replace(/([?&]passkey=)([0-9A-Za-z]{20,40})$/i, (_, pre, key) => `${pre}${padToLength('REDACTED', key.length)}`),
  },
  {
    name: 'algolia_api_key_header',
    regex: /((?:\\?["'])?X-Algolia-API-Key(?:\\?["'])?\s*[:=]\s*\\?["'])(?!REDACTED)[0-9a-f]{32}(\\?["'])/gi,
    redact: (m) =>
      m.replace(/((?:\\?["'])?X-Algolia-API-Key(?:\\?["'])?\s*[:=]\s*\\?["'])([0-9a-f]{32})(\\?["'])/i, (_, pre, key, post) => `${pre}${padToLength('REDACTED', key.length)}${post}`),
  },
  // The three patterns below go by the name a value is stored under. They come last, so a value one of the families
  // above already replaced keeps that family's placeholder.
  {
    name: 'named_credential_value',
    regex: NAMED_CREDENTIAL_RE,
    redact: redactAfterName,
  },
  {
    name: 'credential_query_value',
    regex: CREDENTIAL_QUERY_RE,
    redact: redactAfterName,
  },
  {
    // `key` and `token` alone name many harmless things, so only a long hex value counts under them.
    name: 'hex_key_query_value',
    regex: /([?&](?:amp;)?(?:key|token)=)(?!REDACTED)[0-9a-f]{32,64}(?![0-9A-Za-z_-])/gi,
    redact: redactAfterName,
  },
];

export function redactFixtureSecrets(inputText) {
  let text = String(inputText ?? '');
  const counts = Object.fromEntries(SECRET_PATTERNS.map((p) => [p.name, 0]));
  let totalRedacted = 0;
  for (const pat of SECRET_PATTERNS) {
    pat.regex.lastIndex = 0;
    text = text.replace(pat.regex, (match, ...groups) => {
      counts[pat.name]++;
      totalRedacted++;
      return pat.redact(match, ...groups);
    });
  }
  return { redacted: text, counts, totalRedacted };
}

// Reports each value redactFixtureSecrets would replace, once: a later pattern sees the text as the earlier ones
// leave it, so a value two patterns describe is counted for the first.
export function scanTextForSecrets(inputText) {
  let text = String(inputText ?? '');
  const findings = [];
  for (const pat of SECRET_PATTERNS) {
    pat.regex.lastIndex = 0;
    text = text.replace(pat.regex, (match, ...groups) => {
      findings.push({
        kind: pat.name,
        length: match.length,
        preview: `${match.slice(0, 5)}...REDACTED`,
      });
      return pat.redact(match, ...groups);
    });
  }
  return findings;
}

export function collectRepoFixtureFiles(repoRoot) {
  const files = [];
  const walk = (dir, requireFixtureSubdir) => {
    if (!existsSync(dir)) return;
    for (const ent of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, ent.name);
      if (ent.isDirectory()) {
        walk(full, requireFixtureSubdir);
      } else if (!requireFixtureSubdir || /[\\/](?:fixtures|testdata)[\\/]/i.test(full)) {
        if (/\.(json|html|xml|txt|md)$/i.test(ent.name)) {
          files.push({
            fullPath: full,
            relPath: relative(repoRoot, full).replace(/\\/g, '/'),
          });
        }
      }
    }
  };
  walk(join(repoRoot, 'internal'), true);
  walk(join(repoRoot, 'hub', 'test', 'fixtures'), false);
  walk(join(repoRoot, 'test'), true);
  return files.sort((a, b) => a.relPath.localeCompare(b.relPath));
}

const isMain =
  Boolean(process.argv[1]) &&
  resolve(process.argv[1]).replace(/\\/g, '/').endsWith('/fixture-secret-redactor.mjs');

if (isMain) {
  const args = process.argv.slice(2);
  const scriptsDir = dirname(fileURLToPath(import.meta.url));
  const defaultRepoRoot = resolve(scriptsDir, '..', '..');
  const rootArg = args.find((a) => a.startsWith('--root='));
  const targetRoot = rootArg ? resolve(rootArg.slice('--root='.length)) : defaultRepoRoot;

  const files = collectRepoFixtureFiles(targetRoot);
  const violations = [];
  for (const f of files) {
    const raw = readFileSync(f.fullPath, 'utf8');
    const hits = scanTextForSecrets(raw);
    for (const hit of hits) {
      violations.push({ ...hit, relPath: f.relPath });
    }
  }

  if (violations.length > 0) {
    for (const v of violations) {
      console.error(
        `::error file=${v.relPath},title=Unredacted Secret Pattern in Fixture::Detected ${v.kind} (len=${v.length}, ${v.preview}) in ${v.relPath}. Replace with a deterministic REDACTED placeholder.`,
      );
    }
    process.exit(1);
  }

  console.log(`✔ Verified 0 unredacted secret patterns across ${files.length} fixture/testdata files.`);
}
