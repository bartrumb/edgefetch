/**
 * Shared `api.data.gov` & Official API Key Resolution + Encrypted Per-User Vault Helper (`hub/src/api-keys.ts`).
 *
 * Precedence:
 *   1. Per-user encrypted Vault key (`user_api_keys` table sealed with `VAULT_MASTER_KEY` + HKDF-SHA256 + AES-256-GCM + `userId`+`provider` AAD)
 *   2. Explicit caller config (`payload.apiKeys` or caller config header `X-EdgeFetch-Api-Keys` / `X-Data-Gov-Api-Key`)
 *   3. Worker environment secrets (`DATA_GOV_API_KEY` for `api-data-gov` adapters, or provider-specific env secret)
 *
 * Security & Zero-Leak Invariants:
 *   - Strict per-`userId` SQLite/in-memory isolation + AES-GCM AAD binding; fails closed on mismatch or missing `VAULT_MASTER_KEY`.
 *   - Origin-pinned `fetchWithOfficialApiKey`: `isSafePublicHttpsUrl` + `fetchOverflowRobots` + `redirect: 'manual'`
 *     blocking 3xx / cross-origin redirects so API keys never leak across redirects, spans, logs, errors, D1, R2, or `alternateMarkdownUrl`.
 *   - Whenever a `'vault'` or `'caller'` key is used, callers MUST force `visibility: 'private'` and isolate cache via non-secret `keyScope`.
 */

import {
  DEFAULT_EDGEFETCH_UA,
  isValidUserAgentHeaderValue,
  resolveAdapterPolicyForUrl,
  resolveUserAgentProfile,
} from './adapter-policy';
import { isSafePublicHttpsUrl } from './mcp-registry';
import { validateVaultMasterKey, unsealVaultCredentials, type McpVaultStore, type SqlStorageLike } from './mcp-vault';
import { sanitizeErrorMessageForSpan, sanitizeUrlForSpan } from './otel';
import {
  acquireOverflowHostLock,
  DNS_NOT_FOUND_MESSAGE,
  fetchOverflowRobots,
  getProcessHostLastFetchAt,
  isRobotsAllowed,
  recordProcessHostFetch,
} from './overflow';

export const API_KEYS_VAULT_SQLITE_SCHEMA = `
  CREATE TABLE IF NOT EXISTS user_api_keys (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL DEFAULT 'owner',
    provider TEXT NOT NULL,
    encrypted_key TEXT NOT NULL,
    key_hint TEXT NOT NULL DEFAULT '',
    secret_version INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (user_id, provider)
  );
  CREATE INDEX IF NOT EXISTS idx_user_api_keys_user ON user_api_keys(user_id);
`;

export const DATA_GOV_ADAPTER_IDS = new Set([
  'congress-gov',
  'regulations-gov',
  'fec',
  'college-scorecard',
  'nps',
  'smithsonian-open-access',
]);

export interface OfficialApiKeyProviderSpec {
  provider: string;
  envKeyName: string;
  vaultProvider: string;
  aliases?: readonly string[];
  fallbackDemoKey?: string;
  defaultInjection?: {
    kind: 'header' | 'query';
    name: string;
    prefix?: string;
  };
}

const OFFICIAL_PROVIDER_SPECS: Readonly<Record<string, OfficialApiKeyProviderSpec>> = {
  'api-data-gov': {
    provider: 'api-data-gov',
    envKeyName: 'DATA_GOV_API_KEY',
    vaultProvider: 'api-data-gov',
    aliases: ['data-gov', 'data.gov', 'api.data.gov', 'DATA_GOV_API_KEY'],
    defaultInjection: { kind: 'header', name: 'X-Api-Key' },
  },
  courtlistener: {
    provider: 'courtlistener',
    envKeyName: 'COURTLISTENER_API_KEY',
    vaultProvider: 'courtlistener',
    aliases: ['COURTLISTENER_API_KEY'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Token ' },
  },
  'sam-gov': {
    provider: 'sam-gov',
    envKeyName: 'SAM_GOV_API_KEY',
    vaultProvider: 'sam-gov',
    aliases: ['SAM_GOV_API_KEY'],
    defaultInjection: { kind: 'query', name: 'api_key' },
  },
  'fpds-sam-contract-awards': {
    provider: 'sam-gov',
    envKeyName: 'SAM_GOV_API_KEY',
    vaultProvider: 'sam-gov',
    aliases: ['SAM_GOV_API_KEY'],
    defaultInjection: { kind: 'query', name: 'api_key' },
  },
  'senate-lda': {
    provider: 'senate-lda',
    envKeyName: 'SENATE_LDA_API_KEY',
    vaultProvider: 'senate-lda',
    aliases: ['SENATE_LDA_API_KEY'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Token ' },
  },
  'state-legislatures': {
    provider: 'state-legislatures',
    envKeyName: 'OPENSTATES_API_KEY',
    vaultProvider: 'state-legislatures',
    aliases: ['openstates', 'legiscan', 'OPENSTATES_API_KEY', 'LEGISCAN_API_KEY'],
    defaultInjection: { kind: 'header', name: 'X-API-KEY' },
  },
  legiscan: {
    provider: 'legiscan',
    envKeyName: 'LEGISCAN_API_KEY',
    vaultProvider: 'legiscan',
    aliases: ['LEGISCAN_API_KEY', 'state-legislatures'],
    defaultInjection: { kind: 'query', name: 'key' },
  },
  opencorporates: {
    provider: 'opencorporates',
    envKeyName: 'OPENCORPORATES_API_KEY',
    vaultProvider: 'opencorporates',
    aliases: ['OPENCORPORATES_API_KEY'],
    defaultInjection: { kind: 'query', name: 'api_token' },
  },
  fred: {
    provider: 'fred',
    envKeyName: 'FRED_API_KEY',
    vaultProvider: 'fred',
    aliases: ['FRED_API_KEY'],
    defaultInjection: { kind: 'query', name: 'api_key' },
  },
  bls: {
    provider: 'bls',
    envKeyName: 'BLS_API_KEY',
    vaultProvider: 'bls',
    aliases: ['BLS_API_KEY'],
    defaultInjection: { kind: 'query', name: 'registrationkey' },
  },
  bea: {
    provider: 'bea',
    envKeyName: 'BEA_API_KEY',
    vaultProvider: 'bea',
    aliases: ['BEA_API_KEY'],
    defaultInjection: { kind: 'query', name: 'UserID' },
  },
  census: {
    provider: 'census',
    envKeyName: 'CENSUS_API_KEY',
    vaultProvider: 'census',
    aliases: ['CENSUS_API_KEY'],
    defaultInjection: { kind: 'query', name: 'key' },
  },
  eia: {
    provider: 'eia',
    envKeyName: 'EIA_API_KEY',
    vaultProvider: 'eia',
    aliases: ['EIA_API_KEY'],
    defaultInjection: { kind: 'query', name: 'api_key' },
  },
  'usda-nass-fdc': {
    provider: 'usda-nass-fdc',
    envKeyName: 'USDA_NASS_API_KEY',
    vaultProvider: 'usda-nass-fdc',
    aliases: ['USDA_NASS_API_KEY', 'USDA_FDC_API_KEY'],
    defaultInjection: { kind: 'query', name: 'api_key' },
  },
  'noaa-ncei-cdo': {
    provider: 'noaa-ncei-cdo',
    envKeyName: 'NOAA_NCEI_TOKEN',
    vaultProvider: 'noaa-ncei-cdo',
    aliases: ['ncei', 'ncei-cdo', 'noaa-cdo', 'NOAA_NCEI_TOKEN'],
    defaultInjection: { kind: 'header', name: 'token' },
  },
  'nasa-apis': {
    provider: 'nasa-apis',
    envKeyName: 'NASA_API_KEY',
    vaultProvider: 'nasa-apis',
    aliases: ['nasa', 'api.nasa.gov', 'NASA_API_KEY'],
    fallbackDemoKey: 'DEMO_KEY',
    defaultInjection: { kind: 'query', name: 'api_key' },
  },
  airnow: {
    provider: 'airnow',
    envKeyName: 'AIRNOW_API_KEY',
    vaultProvider: 'airnow',
    aliases: ['airnowapi', 'airnow.gov', 'airnowapi.org', 'AIRNOW_API_KEY'],
    defaultInjection: { kind: 'query', name: 'API_KEY' },
  },
  'recreation-gov-ridb': {
    provider: 'recreation-gov-ridb',
    envKeyName: 'RECREATION_GOV_API_KEY',
    vaultProvider: 'recreation-gov-ridb',
    aliases: ['ridb', 'recreation-gov', 'ridb.recreation.gov', 'RECREATION_GOV_API_KEY'],
    defaultInjection: { kind: 'header', name: 'apikey' },
  },
  'fmcsa-safer': {
    provider: 'fmcsa-safer',
    envKeyName: 'FMCSA_WEB_KEY',
    vaultProvider: 'fmcsa-safer',
    aliases: ['fmcsa', 'qcmobile', 'safer', 'FMCSA_WEB_KEY'],
    defaultInjection: { kind: 'query', name: 'webKey' },
  },
  'transitland-gtfs': {
    provider: 'transitland-gtfs',
    envKeyName: 'TRANSITLAND_API_KEY',
    vaultProvider: 'transitland-gtfs',
    aliases: ['transitland', 'TRANSITLAND_API_KEY'],
    defaultInjection: { kind: 'header', name: 'apikey' },
  },
  'uspto-patentsview': {
    provider: 'uspto-patentsview',
    envKeyName: 'USPTO_API_KEY',
    vaultProvider: 'uspto-patentsview',
    aliases: ['patentsview', 'PATENTSVIEW_API_KEY', 'uspto-odp', 'USPTO_ODP_API_KEY', 'USPTO_API_KEY'],
    defaultInjection: { kind: 'header', name: 'X-Api-Key' },
  },
  'uspto-tsdr': {
    provider: 'uspto-tsdr',
    envKeyName: 'USPTO_API_KEY',
    vaultProvider: 'uspto-tsdr',
    aliases: ['tsdr', 'USPTO_TSDR_API_KEY', 'USPTO_API_KEY'],
    defaultInjection: { kind: 'header', name: 'USPTO-API-KEY' },
  },
  'national-archives': {
    provider: 'national-archives',
    envKeyName: 'NARA_API_KEY',
    vaultProvider: 'national-archives',
    aliases: ['nara', 'NARA_CATALOG_API_KEY', 'NARA_API_KEY'],
    defaultInjection: { kind: 'header', name: 'X-Api-Key' },
  },
  dpla: {
    provider: 'dpla',
    envKeyName: 'DPLA_API_KEY',
    vaultProvider: 'dpla',
    aliases: ['DPLA_API_KEY'],
    defaultInjection: { kind: 'query', name: 'api_key' },
  },
  bestbuy: {
    provider: 'bestbuy',
    envKeyName: 'BESTBUY_API_KEY',
    vaultProvider: 'bestbuy',
    aliases: ['BESTBUY_API_KEY', 'api.bestbuy.com'],
    defaultInjection: { kind: 'query', name: 'apiKey' },
  },
  walmart: {
    provider: 'walmart',
    envKeyName: 'WALMART_API_KEY',
    vaultProvider: 'walmart',
    aliases: ['WALMART_API_KEY', 'walmart-io', 'developer.api.walmart.com'],
    defaultInjection: { kind: 'header', name: 'WM_SEC.KEY_VERSION' },
  },
  ebay: {
    provider: 'ebay',
    envKeyName: 'EBAY_API_KEY',
    vaultProvider: 'ebay',
    aliases: ['EBAY_API_KEY', 'api.ebay.com'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
  },
  etsy: {
    provider: 'etsy',
    envKeyName: 'ETSY_API_KEY',
    vaultProvider: 'etsy',
    aliases: ['ETSY_API_KEY', 'openapi.etsy.com'],
    defaultInjection: { kind: 'header', name: 'x-api-key' },
  },
  kroger: {
    provider: 'kroger',
    envKeyName: 'KROGER_API_KEY',
    vaultProvider: 'kroger',
    aliases: ['KROGER_API_KEY', 'api.kroger.com'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
  },
  'nyt-api': {
    provider: 'nyt-api',
    envKeyName: 'NYT_API_KEY',
    vaultProvider: 'nyt-api',
    aliases: ['NYT_API_KEY'],
    defaultInjection: { kind: 'query', name: 'api-key' },
  },
  'twitch-kick': {
    provider: 'twitch-kick',
    envKeyName: 'TWITCH_API_TOKEN',
    vaultProvider: 'twitch-kick',
    aliases: ['TWITCH_API_TOKEN'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
  },
  usajobs: {
    provider: 'usajobs',
    envKeyName: 'USAJOBS_API_KEY',
    vaultProvider: 'usajobs',
    aliases: ['USAJOBS_API_KEY'],
    defaultInjection: { kind: 'header', name: 'Authorization-Key' },
  },
  'libraries-io': {
    provider: 'libraries-io',
    envKeyName: 'LIBRARIES_IO_API_KEY',
    vaultProvider: 'libraries-io',
    aliases: ['LIBRARIES_IO_API_KEY'],
    defaultInjection: { kind: 'query', name: 'api_key' },
  },
  kaggle: {
    provider: 'kaggle',
    envKeyName: 'KAGGLE_API_KEY',
    vaultProvider: 'kaggle',
    aliases: ['KAGGLE_API_KEY'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
  },
  'yelp-fusion': {
    provider: 'yelp-fusion',
    envKeyName: 'YELP_API_KEY',
    vaultProvider: 'yelp-fusion',
    aliases: ['yelp', 'YELP_API_KEY'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
  },
  'google-places': {
    provider: 'google-places',
    envKeyName: 'GOOGLE_PLACES_API_KEY',
    vaultProvider: 'google-places',
    aliases: ['GOOGLE_PLACES_API_KEY'],
    defaultInjection: { kind: 'header', name: 'X-Goog-Api-Key' },
  },
  'foursquare-places': {
    provider: 'foursquare-places',
    envKeyName: 'FOURSQUARE_API_KEY',
    vaultProvider: 'foursquare-places',
    aliases: ['FOURSQUARE_API_KEY'],
    defaultInjection: { kind: 'header', name: 'Authorization' },
  },
  eventbrite: {
    provider: 'eventbrite',
    envKeyName: 'EVENTBRITE_API_KEY',
    vaultProvider: 'eventbrite',
    aliases: ['EVENTBRITE_API_KEY'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
  },
  'ticketmaster-discovery': {
    provider: 'ticketmaster-discovery',
    envKeyName: 'TICKETMASTER_API_KEY',
    vaultProvider: 'ticketmaster-discovery',
    aliases: ['TICKETMASTER_API_KEY'],
    defaultInjection: { kind: 'query', name: 'apikey' },
  },
  'hud-fhfa': {
    provider: 'hud-fhfa',
    envKeyName: 'HUD_API_KEY',
    vaultProvider: 'hud-fhfa',
    aliases: ['HUD_API_KEY'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
  },
  'trailforks-mtb-project': {
    provider: 'trailforks-mtb-project',
    envKeyName: 'TRAILFORKS_API_KEY',
    vaultProvider: 'trailforks-mtb-project',
    aliases: ['trailforks', 'TRAILFORKS_API_KEY', 'mtbproject', 'mtb-project', 'MTBPROJECT_API_KEY'],
    defaultInjection: { kind: 'query', name: 'key' },
  },
  'strava-segments': {
    provider: 'strava-segments',
    envKeyName: 'STRAVA_ACCESS_TOKEN',
    vaultProvider: 'strava',
    aliases: ['strava', 'STRAVA_ACCESS_TOKEN', 'STRAVA_API_KEY'],
    defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
  },
};

export function resolveOfficialApiProviderSpec(providerOrAdapter: string): OfficialApiKeyProviderSpec {
  const norm = normalizeProviderId(providerOrAdapter);
  if (DATA_GOV_ADAPTER_IDS.has(norm) || norm === 'api-data-gov' || norm === 'data-gov' || norm === 'api_data_gov') {
    return OFFICIAL_PROVIDER_SPECS['api-data-gov']!;
  }
  const direct = OFFICIAL_PROVIDER_SPECS[norm];
  if (direct) return direct;
  const envKeyName = `${norm.toUpperCase().replace(/[^A-Z0-9]+/g, '_')}_API_KEY`;
  return {
    provider: norm,
    envKeyName,
    vaultProvider: norm,
    aliases: [envKeyName],
  };
}

export function resolveOfficialApiProviderSpecForUrl(
  providerOrAdapter: string,
  targetUrl?: string,
): OfficialApiKeyProviderSpec {
  const base = resolveOfficialApiProviderSpec(providerOrAdapter);
  if (!targetUrl) return base;
  let host = '';
  try {
    host = new URL(targetUrl).hostname.toLowerCase().replace(/\.+$/, '');
  } catch {
    return base;
  }
  if (base.provider === 'state-legislatures' && (host === 'api.legiscan.com' || host.endsWith('.legiscan.com'))) {
    return OFFICIAL_PROVIDER_SPECS.legiscan!;
  }
  if (base.provider === 'usda-nass-fdc') {
    if (host === 'quickstats.nass.usda.gov') {
      return {
        ...base,
        envKeyName: 'USDA_NASS_API_KEY',
        aliases: ['usda-nass', 'USDA_NASS_API_KEY', 'USDA_FDC_API_KEY'],
        defaultInjection: { kind: 'query', name: 'key' },
      };
    }
    if (host === 'api.nal.usda.gov') {
      return {
        ...base,
        envKeyName: 'USDA_FDC_API_KEY',
        aliases: ['usda-fdc', 'USDA_FDC_API_KEY', 'USDA_NASS_API_KEY'],
        defaultInjection: { kind: 'query', name: 'api_key' },
      };
    }
  }
  if (base.provider === 'twitch-kick' && (host === 'api.kick.com' || host.endsWith('.kick.com'))) {
    return {
      ...base,
      envKeyName: 'KICK_API_TOKEN',
      aliases: ['kick', 'KICK_API_TOKEN', 'TWITCH_API_TOKEN'],
      defaultInjection: { kind: 'header', name: 'Authorization', prefix: 'Bearer ' },
    };
  }
  return base;
}

export function resolveOfficialApiExtraHeaders(params: {
  provider: string;
  targetUrl?: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
  baseHeaders?: Record<string, string>;
}): Record<string, string> | undefined {
  const out: Record<string, string> = params.baseHeaders ? { ...params.baseHeaders } : {};
  let host = '';
  if (params.targetUrl) {
    try {
      host = new URL(params.targetUrl).hostname.toLowerCase().replace(/\.+$/, '');
    } catch {
      host = '';
    }
  }
  const normProvider = normalizeProviderId(params.provider);
  if ((normProvider === 'twitch-kick' || normProvider === 'twitch') && host === 'api.twitch.tv') {
    const callerMap = extractCallerApiKeysMap(params.callerApiKeys, params.callerHeaders);
    const rawEnvClientId =
      typeof params.env?.TWITCH_CLIENT_ID === 'string' ? sanitizeApiKeySecretValue(params.env.TWITCH_CLIENT_ID) : null;
    const clientId = callerMap['twitch-client-id'] ?? callerMap['TWITCH_CLIENT_ID'] ?? rawEnvClientId ?? undefined;
    if (clientId) {
      out['Client-Id'] = clientId;
    }
  }
  if (normProvider === 'google-places' && host === 'places.googleapis.com' && params.callerHeaders && typeof params.callerHeaders === 'object' && !Array.isArray(params.callerHeaders)) {
    for (const [hk, hv] of Object.entries(params.callerHeaders as Record<string, unknown>)) {
      if (hk.trim().toLowerCase() === 'x-goog-fieldmask' && typeof hv === 'string') {
        const cleanMask = hv.trim();
        if (cleanMask && cleanMask.length <= 512 && /^[A-Za-z0-9_.,*]+$/.test(cleanMask)) {
          out['X-Goog-FieldMask'] = cleanMask;
        }
        break;
      }
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

export function normalizeApiKeyUserId(rawUserId?: string): string {
  const trimmed = typeof rawUserId === 'string' ? rawUserId.trim() : '';
  if (!trimmed) return 'owner';
  const cleaned = trimmed.replace(/[^A-Za-z0-9_-]/g, '_').slice(0, 64);
  return cleaned || 'owner';
}

export function normalizeProviderId(rawProvider: string): string {
  const trimmed = typeof rawProvider === 'string' ? rawProvider.trim().toLowerCase() : '';
  const cleaned = trimmed.replace(/[^a-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 64);
  return cleaned || 'unknown';
}

const apiKeyEncoder = new TextEncoder();
const apiKeyDecoder = new TextDecoder();

function bytesToB64Url(bytes: Uint8Array): string {
  let bin = '';
  for (let i = 0; i < bytes.byteLength; i++) {
    bin += String.fromCharCode(bytes[i]!);
  }
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function b64UrlToBytes(raw: string): Uint8Array {
  const b64 = raw.replace(/-/g, '+').replace(/_/g, '/');
  const padded = b64 + '='.repeat((4 - (b64.length % 4)) % 4);
  const bin = atob(padded);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

async function sha256Hex(input: string): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', apiKeyEncoder.encode(input));
  const view = new Uint8Array(digest);
  let hex = '';
  for (let i = 0; i < view.length; i++) {
    hex += view[i]!.toString(16).padStart(2, '0');
  }
  return hex;
}

async function deriveApiKeyVaultAesKey(cleanMasterKey: string, salt: Uint8Array): Promise<CryptoKey> {
  const baseKey = await crypto.subtle.importKey(
    'raw',
    apiKeyEncoder.encode(cleanMasterKey),
    { name: 'HKDF' },
    false,
    ['deriveKey'],
  );
  return crypto.subtle.deriveKey(
    {
      name: 'HKDF',
      hash: 'SHA-256',
      salt: salt as BufferSource,
      info: apiKeyEncoder.encode('edgefetch-user-api-keys-v1'),
    },
    baseKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt'],
  );
}

function buildApiKeyVaultAad(userId: string, provider: string, secretVersion = 1): Uint8Array {
  return apiKeyEncoder.encode(
    JSON.stringify({
      v: 1,
      purpose: 'user_api_keys',
      userId,
      provider,
      secretVersion,
    }),
  );
}

function sanitizeApiKeySecretValue(rawKey: string): string | null {
  if (typeof rawKey !== 'string') return null;
  const trimmed = rawKey.trim();
  if (!trimmed || trimmed.length > 2048 || /[\r\n\0]/.test(trimmed)) {
    return null;
  }
  return trimmed;
}

function makeKeyHint(apiKey: string): string {
  // Short keys would be mostly revealed by a 4-char tail; only hint keys long enough that the tail is not a secret.
  if (apiKey.length < 16) return '****';
  return `...${apiKey.slice(-4)}`;
}

export interface StoredUserApiKeyRow {
  id: string;
  userId: string;
  provider: string;
  encryptedKey: string;
  keyHint: string;
  secretVersion: number;
  createdAt: number;
  updatedAt: number;
}

export interface PublicUserApiKeySummary {
  provider: string;
  keyHint: string;
  secretVersion: number;
  createdAt: number;
  updatedAt: number;
}

export async function sealUserApiKey(params: {
  vaultMasterKey: string | undefined;
  userId: string;
  provider: string;
  apiKey: string;
}): Promise<{ ok: true; encryptedKey: string; keyHint: string } | { ok: false; status: 400 | 503; error: string; message: string }> {
  const mk = validateVaultMasterKey(params.vaultMasterKey);
  if (!mk.ok) return mk;
  const cleanKey = sanitizeApiKeySecretValue(params.apiKey);
  if (!cleanKey) {
    return { ok: false, status: 400, error: 'invalid_api_key', message: 'API key must be a non-empty single-line string.' };
  }
  const safeUser = normalizeApiKeyUserId(params.userId);
  const safeProvider = normalizeProviderId(params.provider);
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const aesKey = await deriveApiKeyVaultAesKey(mk.key, salt);
  const aad = buildApiKeyVaultAad(safeUser, safeProvider, 1);
  const plaintext = apiKeyEncoder.encode(
    JSON.stringify({
      v: 1,
      userId: safeUser,
      provider: safeProvider,
      apiKey: cleanKey,
    }),
  );
  const ct = await crypto.subtle.encrypt(
    { name: 'AES-GCM', iv: iv as BufferSource, additionalData: aad as BufferSource },
    aesKey,
    plaintext,
  );
  const envelope = JSON.stringify({
    v: 1,
    alg: 'HKDF-SHA256-AES-256-GCM',
    salt: bytesToB64Url(salt),
    iv: bytesToB64Url(iv),
    ct: bytesToB64Url(new Uint8Array(ct)),
  });
  return {
    ok: true,
    encryptedKey: envelope,
    keyHint: makeKeyHint(cleanKey),
  };
}

export async function unsealUserApiKey(params: {
  vaultMasterKey: string | undefined;
  userId: string;
  provider: string;
  encryptedKey: string;
  secretVersion?: number;
}): Promise<{ ok: true; apiKey: string } | { ok: false; status: 403 | 500 | 503; error: string; message: string }> {
  const mk = validateVaultMasterKey(params.vaultMasterKey);
  if (!mk.ok) return mk;
  const safeUser = normalizeApiKeyUserId(params.userId);
  const safeProvider = normalizeProviderId(params.provider);

  let envObj: { v?: number; salt?: string; iv?: string; ct?: string };
  try {
    envObj = JSON.parse(params.encryptedKey) as { v?: number; salt?: string; iv?: string; ct?: string };
  } catch {
    return { ok: false, status: 500, error: 'vault_corrupt_ciphertext', message: 'Encrypted API key envelope is invalid.' };
  }
  if (!envObj || envObj.v !== 1 || typeof envObj.salt !== 'string' || typeof envObj.iv !== 'string' || typeof envObj.ct !== 'string') {
    return { ok: false, status: 500, error: 'vault_corrupt_ciphertext', message: 'Encrypted API key envelope has invalid format.' };
  }
  try {
    const salt = b64UrlToBytes(envObj.salt);
    const iv = b64UrlToBytes(envObj.iv);
    const ct = b64UrlToBytes(envObj.ct);
    const aesKey = await deriveApiKeyVaultAesKey(mk.key, salt);
    const aad = buildApiKeyVaultAad(safeUser, safeProvider, params.secretVersion ?? 1);
    const pt = await crypto.subtle.decrypt(
      { name: 'AES-GCM', iv: iv as BufferSource, additionalData: aad as BufferSource },
      aesKey,
      ct as BufferSource,
    );
    const parsed = JSON.parse(apiKeyDecoder.decode(pt)) as { userId?: string; provider?: string; apiKey?: string };
    if (parsed.userId !== safeUser || parsed.provider !== safeProvider || typeof parsed.apiKey !== 'string' || !parsed.apiKey) {
      return { ok: false, status: 403, error: 'vault_user_mismatch', message: 'API key vault identity mismatch.' };
    }
    return { ok: true, apiKey: parsed.apiKey };
  } catch {
    return { ok: false, status: 403, error: 'vault_unseal_failed', message: 'Unable to unseal API key for this user and provider.' };
  }
}

export interface ApiKeyVaultStore {
  getEncryptedRow(userId: string, provider: string): Promise<StoredUserApiKeyRow | null> | StoredUserApiKeyRow | null;
  putEncryptedRow(row: StoredUserApiKeyRow): Promise<void> | void;
  listUserKeys(userId: string): Promise<PublicUserApiKeySummary[]> | PublicUserApiKeySummary[];
  deleteUserKey(userId: string, provider: string): Promise<boolean> | boolean;
  setApiKey(params: {
    userId: string;
    provider: string;
    apiKey: string;
    vaultMasterKey: string | undefined;
    now?: number;
  }): Promise<{ ok: true; summary: PublicUserApiKeySummary } | { ok: false; status: 400 | 503; error: string; message: string }>;
  getApiKey(params: {
    userId: string;
    provider: string;
    vaultMasterKey: string | undefined;
  }): Promise<{ ok: true; apiKey: string } | { ok: false; status: 403 | 404 | 500 | 503; error: string; message: string }>;
}

function attachApiKeyHelpers(base: {
  getEncryptedRow(userId: string, provider: string): Promise<StoredUserApiKeyRow | null> | StoredUserApiKeyRow | null;
  putEncryptedRow(row: StoredUserApiKeyRow): Promise<void> | void;
  listUserKeys(userId: string): Promise<PublicUserApiKeySummary[]> | PublicUserApiKeySummary[];
  deleteUserKey(userId: string, provider: string): Promise<boolean> | boolean;
}): ApiKeyVaultStore {
  return {
    ...base,
    async setApiKey({ userId, provider, apiKey, vaultMasterKey, now = Date.now() }) {
      const safeUser = normalizeApiKeyUserId(userId);
      const safeProvider = normalizeProviderId(provider);
      const sealed = await sealUserApiKey({
        vaultMasterKey,
        userId: safeUser,
        provider: safeProvider,
        apiKey,
      });
      if (!sealed.ok) return sealed;
      const existing = await base.getEncryptedRow(safeUser, safeProvider);
      const row: StoredUserApiKeyRow = {
        id: existing?.id ?? `${safeUser}:${safeProvider}`,
        userId: safeUser,
        provider: safeProvider,
        encryptedKey: sealed.encryptedKey,
        keyHint: sealed.keyHint,
        secretVersion: 1,
        createdAt: existing?.createdAt ?? now,
        updatedAt: now,
      };
      await base.putEncryptedRow(row);
      return {
        ok: true,
        summary: {
          provider: row.provider,
          keyHint: row.keyHint,
          secretVersion: row.secretVersion,
          createdAt: row.createdAt,
          updatedAt: row.updatedAt,
        },
      };
    },
    async getApiKey({ userId, provider, vaultMasterKey }) {
      const safeUser = normalizeApiKeyUserId(userId);
      const safeProvider = normalizeProviderId(provider);
      const row = await base.getEncryptedRow(safeUser, safeProvider);
      if (!row) {
        return { ok: false, status: 404, error: 'not_found', message: 'No stored API key for this user and provider.' };
      }
      if (row.userId !== safeUser || row.provider !== safeProvider) {
        return { ok: false, status: 403, error: 'vault_user_mismatch', message: 'API key vault row identity mismatch.' };
      }
      return unsealUserApiKey({
        vaultMasterKey,
        userId: safeUser,
        provider: safeProvider,
        encryptedKey: row.encryptedKey,
        secretVersion: row.secretVersion,
      });
    },
  };
}

export function createApiKeyVaultStore(base: {
  getEncryptedRow(userId: string, provider: string): Promise<StoredUserApiKeyRow | null> | StoredUserApiKeyRow | null;
  putEncryptedRow(row: StoredUserApiKeyRow): Promise<void> | void;
  listUserKeys(userId: string): Promise<PublicUserApiKeySummary[]> | PublicUserApiKeySummary[];
  deleteUserKey(userId: string, provider: string): Promise<boolean> | boolean;
}): ApiKeyVaultStore {
  return attachApiKeyHelpers(base);
}

export function createSqliteApiKeyVaultStore(sql: SqlStorageLike): ApiKeyVaultStore {
  let initialized = false;
  const ensureTable = () => {
    if (initialized) return;
    sql.exec(
      `CREATE TABLE IF NOT EXISTS user_api_keys (
        id TEXT PRIMARY KEY,
        user_id TEXT NOT NULL DEFAULT 'owner',
        provider TEXT NOT NULL,
        encrypted_key TEXT NOT NULL,
        key_hint TEXT NOT NULL DEFAULT '',
        secret_version INTEGER NOT NULL DEFAULT 1,
        created_at INTEGER NOT NULL,
        updated_at INTEGER NOT NULL,
        UNIQUE (user_id, provider)
      )`,
    );
    sql.exec('CREATE INDEX IF NOT EXISTS idx_user_api_keys_user ON user_api_keys(user_id)');
    initialized = true;
  };
  return attachApiKeyHelpers({
    getEncryptedRow(userId, provider) {
      ensureTable();
      const safeUser = normalizeApiKeyUserId(userId);
      const safeProvider = normalizeProviderId(provider);
      const row = sql
        .exec<{
          id: string;
          user_id: string;
          provider: string;
          encrypted_key: string;
          key_hint: string;
          secret_version: number;
          created_at: number;
          updated_at: number;
        }>(
          'SELECT id, user_id, provider, encrypted_key, key_hint, secret_version, created_at, updated_at FROM user_api_keys WHERE user_id = ? AND provider = ?',
          safeUser,
          safeProvider,
        )
        .toArray()[0];
      if (!row) return null;
      return {
        id: row.id,
        userId: row.user_id,
        provider: row.provider,
        encryptedKey: row.encrypted_key,
        keyHint: row.key_hint,
        secretVersion: row.secret_version,
        createdAt: row.created_at,
        updatedAt: row.updated_at,
      };
    },
    putEncryptedRow(row) {
      ensureTable();
      sql.exec(
        `INSERT INTO user_api_keys (id, user_id, provider, encrypted_key, key_hint, secret_version, created_at, updated_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?)
         ON CONFLICT(user_id, provider) DO UPDATE SET
           encrypted_key = excluded.encrypted_key,
           key_hint = excluded.key_hint,
           secret_version = excluded.secret_version,
           updated_at = excluded.updated_at`,
        row.id,
        row.userId,
        row.provider,
        row.encryptedKey,
        row.keyHint,
        row.secretVersion,
        row.createdAt,
        row.updatedAt,
      );
    },
    listUserKeys(userId) {
      ensureTable();
      const safeUser = normalizeApiKeyUserId(userId);
      return sql
        .exec<{
          provider: string;
          key_hint: string;
          secret_version: number;
          created_at: number;
          updated_at: number;
        }>(
          'SELECT provider, key_hint, secret_version, created_at, updated_at FROM user_api_keys WHERE user_id = ? ORDER BY provider ASC',
          safeUser,
        )
        .toArray()
        .map((r) => ({
          provider: r.provider,
          keyHint: r.key_hint,
          secretVersion: r.secret_version,
          createdAt: r.created_at,
          updatedAt: r.updated_at,
        }));
    },
    deleteUserKey(userId, provider) {
      ensureTable();
      const safeUser = normalizeApiKeyUserId(userId);
      const safeProvider = normalizeProviderId(provider);
      const existing = sql
        .exec<{ id: string }>('SELECT id FROM user_api_keys WHERE user_id = ? AND provider = ?', safeUser, safeProvider)
        .toArray()[0];
      if (!existing) return false;
      sql.exec('DELETE FROM user_api_keys WHERE user_id = ? AND provider = ?', safeUser, safeProvider);
      return true;
    },
  });
}

export function createInMemoryApiKeyVaultStore(): ApiKeyVaultStore {
  const rows = new Map<string, StoredUserApiKeyRow>();
  const keyFor = (userId: string, provider: string) => `${normalizeApiKeyUserId(userId)}\u0000${normalizeProviderId(provider)}`;
  return attachApiKeyHelpers({
    getEncryptedRow(userId, provider) {
      const row = rows.get(keyFor(userId, provider));
      return row ? { ...row } : null;
    },
    putEncryptedRow(row) {
      rows.set(keyFor(row.userId, row.provider), { ...row });
    },
    listUserKeys(userId) {
      const safeUser = normalizeApiKeyUserId(userId);
      const out: PublicUserApiKeySummary[] = [];
      for (const row of rows.values()) {
        if (row.userId === safeUser) {
          out.push({
            provider: row.provider,
            keyHint: row.keyHint,
            secretVersion: row.secretVersion,
            createdAt: row.createdAt,
            updatedAt: row.updatedAt,
          });
        }
      }
      out.sort((a, b) => a.provider.localeCompare(b.provider));
      return out;
    },
    deleteUserKey(userId, provider) {
      return rows.delete(keyFor(userId, provider));
    },
  });
}

export type OfficialApiKeySource = 'vault' | 'caller' | 'env' | 'demo';

export type ResolveOfficialApiKeyResult =
  | {
      ok: true;
      apiKey: string;
      source: OfficialApiKeySource;
      provider: string;
      envKeyName: string;
      vaultProvider: string;
      requiresPrivateVisibility: boolean;
      keyScope: string;
    }
  | {
      ok: false;
      outcome: 'key_required' | 'vault_error';
      status: 422 | 403 | 500 | 503;
      error: string;
      adapter: string;
      provider: string;
      envKeyName: string;
      vaultProvider: string;
      message: string;
    };

function extractCallerApiKeysMap(callerApiKeys: unknown, callerHeaders?: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  const assignEntry = (k: unknown, v: unknown) => {
    if (typeof k !== 'string' || typeof v !== 'string') return;
    const cleanKey = sanitizeApiKeySecretValue(v);
    if (!cleanKey) return;
    const rawName = k.trim();
    if (!rawName) return;
    out[rawName] = cleanKey;
    out[normalizeProviderId(rawName)] = cleanKey;
  };

  if (callerApiKeys && typeof callerApiKeys === 'object' && !Array.isArray(callerApiKeys)) {
    for (const [k, v] of Object.entries(callerApiKeys as Record<string, unknown>)) {
      assignEntry(k, v);
    }
  }
  if (callerHeaders && typeof callerHeaders === 'object' && !Array.isArray(callerHeaders)) {
    for (const [hk, hv] of Object.entries(callerHeaders as Record<string, unknown>)) {
      if (typeof hv !== 'string') continue;
      const lower = hk.trim().toLowerCase();
      if (lower === 'x-edgefetch-api-keys') {
        try {
          const parsed = JSON.parse(hv) as Record<string, unknown>;
          if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
            for (const [pk, pv] of Object.entries(parsed)) assignEntry(pk, pv);
          }
        } catch {
          // ignore malformed caller key header
        }
      } else if (lower === 'x-data-gov-api-key') {
        assignEntry('api-data-gov', hv);
      }
    }
  }
  return out;
}

export function hasExplicitCallerApiKeys(payload: unknown, headers?: unknown): boolean {
  const obj = payload && typeof payload === 'object' && !Array.isArray(payload) ? (payload as Record<string, unknown>) : {};
  const map = extractCallerApiKeysMap(obj.apiKeys, headers ?? obj.headers);
  return Object.keys(map).length > 0;
}

export async function computeCallerApiKeysScopeHash(payload: unknown, headers?: unknown): Promise<string | undefined> {
  const obj = payload && typeof payload === 'object' && !Array.isArray(payload) ? (payload as Record<string, unknown>) : {};
  const map = extractCallerApiKeysMap(obj.apiKeys, headers ?? obj.headers);
  const entries = Object.entries(map).sort((a, b) => a[0].localeCompare(b[0]));
  if (entries.length === 0) return undefined;
  const digest = await sha256Hex(`edgefetch-caller-apikeys:${JSON.stringify(entries)}`);
  return `caller:${digest.slice(0, 16)}`;
}

export async function computeNonSecretKeyScope(params: {
  source: OfficialApiKeySource;
  userId: string;
  provider: string;
  apiKey: string;
}): Promise<string> {
  const safeUser = normalizeApiKeyUserId(params.userId);
  const safeProvider = normalizeProviderId(params.provider);
  const digest = await sha256Hex(`edgefetch-key-scope:${params.source}:${safeUser}:${safeProvider}:${params.apiKey}`);
  return `${params.source}:${digest.slice(0, 16)}`;
}

export async function resolveOfficialApiKey(params: {
  provider: string;
  adapterId?: string;
  targetUrl?: string;
  userId?: string;
  vaultStore?: ApiKeyVaultStore;
  mcpVaultStore?: McpVaultStore;
  vaultMasterKey?: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
}): Promise<ResolveOfficialApiKeyResult> {
  const adapterId = typeof params.adapterId === 'string' && params.adapterId.trim() ? params.adapterId.trim().toLowerCase() : params.provider;
  const spec = params.targetUrl
    ? resolveOfficialApiProviderSpecForUrl(params.provider || adapterId, params.targetUrl)
    : resolveOfficialApiProviderSpec(params.provider || adapterId);
  const safeUser = normalizeApiKeyUserId(params.userId);
  const candidateNames = [
    spec.vaultProvider,
    spec.provider,
    normalizeProviderId(adapterId),
    spec.envKeyName,
    ...(spec.aliases ?? []),
  ].filter((v, idx, arr) => Boolean(v) && arr.indexOf(v) === idx);

  // (1) Per-user Vault key (strictly isolated per userId; fails closed on unseal/userId mismatch!)
  if (params.vaultStore) {
    for (const cand of candidateNames) {
      const vaultName = normalizeProviderId(cand);
      const row = await params.vaultStore.getEncryptedRow(safeUser, vaultName);
      if (!row) continue;
      const unsealed = await params.vaultStore.getApiKey({
        userId: safeUser,
        provider: vaultName,
        vaultMasterKey: params.vaultMasterKey ?? (params.env?.VAULT_MASTER_KEY as string | undefined),
      });
      if (!unsealed.ok) {
        return {
          ok: false,
          outcome: 'vault_error',
          status: unsealed.status === 404 ? 500 : unsealed.status,
          error: unsealed.error,
          adapter: adapterId,
          provider: spec.provider,
          envKeyName: spec.envKeyName,
          vaultProvider: spec.vaultProvider,
          message: unsealed.message,
        };
      }
      const keyScope = await computeNonSecretKeyScope({
        source: 'vault',
        userId: safeUser,
        provider: spec.provider,
        apiKey: unsealed.apiKey,
      });
      return {
        ok: true,
        apiKey: unsealed.apiKey,
        source: 'vault',
        provider: spec.provider,
        envKeyName: spec.envKeyName,
        vaultProvider: spec.vaultProvider,
        requiresPrivateVisibility: true,
        keyScope,
      };
    }
  }

  // (1b) Fallback to per-user mcpVault credentials (e.g. `POST /admin/api/mcp/connect` with `slug === provider` or `'api-data-gov'`)
  if (params.mcpVaultStore) {
    const mcpCandidateSlugs = [
      spec.vaultProvider,
      spec.provider,
      normalizeProviderId(adapterId),
      ...(spec.vaultProvider === 'api-data-gov' || spec.provider === 'api-data-gov' || DATA_GOV_ADAPTER_IDS.has(adapterId)
        ? ['api-data-gov']
        : []),
    ]
      .map((s) => normalizeProviderId(s))
      .filter((v, idx, arr) => Boolean(v) && arr.indexOf(v) === idx);

    const masterKey = params.vaultMasterKey ?? (params.env?.VAULT_MASTER_KEY as string | undefined);
    for (const slug of mcpCandidateSlugs) {
      const mcpRow = await params.mcpVaultStore.getServer(safeUser, slug);
      if (!mcpRow || !mcpRow.enabled || !mcpRow.encryptedCredentials) continue;
      if (normalizeApiKeyUserId(mcpRow.userId) !== safeUser) continue;
      const unsealed = await unsealVaultCredentials({
        vaultMasterKey: masterKey,
        userId: safeUser,
        remoteOrigin: mcpRow.remoteOrigin,
        remoteUrl: mcpRow.remoteUrl,
        id: mcpRow.id,
        serverId: mcpRow.id,
        slug: mcpRow.slug,
        authType: mcpRow.authType,
        secretVersion: mcpRow.secretVersion,
        ciphertext: mcpRow.encryptedCredentials,
      });
      if (!unsealed.ok) {
        return {
          ok: false,
          outcome: 'vault_error',
          status: unsealed.error === 'vault_master_key_unconfigured' ? 503 : 500,
          error: unsealed.error,
          adapter: adapterId,
          provider: spec.provider,
          envKeyName: spec.envKeyName,
          vaultProvider: spec.vaultProvider,
          message: unsealed.message,
        };
      }
      let extractedRaw = '';
      if (unsealed.payload.kind === 'oauth2' && typeof unsealed.payload.oauth?.accessToken === 'string') {
        extractedRaw = unsealed.payload.oauth.accessToken;
      } else if (unsealed.payload.kind === 'headers' && unsealed.payload.headers) {
        const hdrEntries = Object.entries(unsealed.payload.headers).map(([k, v]) => [k.toLowerCase(), v] as const);
        const preferredOrder = [
          'x-api-key',
          'x-data-gov-api-key',
          'apikey',
          'api-key',
          'api_key',
          'authorization-key',
          'uspto-api-key',
          'x-goog-api-key',
          'webkey',
          'authorization',
        ];
        for (const pName of preferredOrder) {
          const hit = hdrEntries.find(([k, v]) => k === pName && typeof v === 'string' && v.trim().length > 0);
          if (hit) {
            extractedRaw = hit[1];
            if (pName === 'authorization' && spec.defaultInjection?.prefix === 'Bearer ') {
              extractedRaw = extractedRaw.replace(/^Bearer\s+/i, '');
            }
            break;
          }
        }
        if (!extractedRaw && hdrEntries.length === 1) {
          extractedRaw = hdrEntries[0]![1];
        }
      }
      const cleanMcpKey = sanitizeApiKeySecretValue(extractedRaw);
      if (!cleanMcpKey) continue;
      const keyScope = await computeNonSecretKeyScope({
        source: 'vault',
        userId: safeUser,
        provider: spec.provider,
        apiKey: cleanMcpKey,
      });
      return {
        ok: true,
        apiKey: cleanMcpKey,
        source: 'vault',
        provider: spec.provider,
        envKeyName: spec.envKeyName,
        vaultProvider: spec.vaultProvider,
        requiresPrivateVisibility: true,
        keyScope,
      };
    }
  }

  // (2) Explicit caller config (`payload.apiKeys` / caller config header)
  const callerMap = extractCallerApiKeysMap(params.callerApiKeys, params.callerHeaders);
  for (const cand of candidateNames) {
    const found = callerMap[cand] ?? callerMap[normalizeProviderId(cand)];
    if (found) {
      const keyScope = await computeNonSecretKeyScope({
        source: 'caller',
        userId: safeUser,
        provider: spec.provider,
        apiKey: found,
      });
      return {
        ok: true,
        apiKey: found,
        source: 'caller',
        provider: spec.provider,
        envKeyName: spec.envKeyName,
        vaultProvider: spec.vaultProvider,
        requiresPrivateVisibility: true,
        keyScope,
      };
    }
  }

  // (3) Worker env secrets (`DATA_GOV_API_KEY` or provider-specific env secret, including uppercase alias env vars)
  const envObj = params.env ?? {};
  const envCandidates = [spec.envKeyName];
  for (const alias of spec.aliases ?? []) {
    if (/^[A-Z][A-Z0-9_]{2,}$/.test(alias) && !envCandidates.includes(alias)) {
      envCandidates.push(alias);
    }
  }
  for (const envName of envCandidates) {
    const envRaw = envObj[envName];
    if (typeof envRaw !== 'string') continue;
    const cleanEnvKey = sanitizeApiKeySecretValue(envRaw);
    if (!cleanEnvKey) continue;
    const keyScope = await computeNonSecretKeyScope({
      source: 'env',
      userId: 'owner',
      provider: spec.provider,
      apiKey: cleanEnvKey,
    });
    return {
      ok: true,
      apiKey: cleanEnvKey,
      source: 'env',
      provider: spec.provider,
      envKeyName: envName,
      vaultProvider: spec.vaultProvider,
      requiresPrivateVisibility: false,
      keyScope,
    };
  }

  // (3b) Official demo fallback key (e.g. NASA DEMO_KEY) — never requires private visibility
  if (typeof spec.fallbackDemoKey === 'string' && spec.fallbackDemoKey.trim().length > 0) {
    const demoKey = spec.fallbackDemoKey.trim();
    return {
      ok: true,
      apiKey: demoKey,
      source: 'demo',
      provider: spec.provider,
      envKeyName: spec.envKeyName,
      vaultProvider: spec.vaultProvider,
      requiresPrivateVisibility: false,
      keyScope: `demo:${spec.provider}`,
    };
  }

  // (4) Unconfigured
  return {
    ok: false,
    outcome: 'key_required',
    status: 422,
    error: 'key_required',
    adapter: adapterId,
    provider: spec.provider,
    envKeyName: spec.envKeyName,
    vaultProvider: spec.vaultProvider,
    message: `Official API key required for ${adapterId} (${spec.provider}): configure per-user Vault key "${spec.vaultProvider}", pass payload.apiKeys["${spec.provider}"], or set Worker secret ${spec.envKeyName}.`,
  };
}

export function buildKeyRequiredResponse(params: {
  adapter: string;
  provider: string;
  envKeyName: string;
  vaultProvider: string;
  message?: string;
  isPrivate?: boolean;
}): { status: 422; via: 'hub'; body: Record<string, unknown> } {
  return {
    status: 422,
    via: 'hub',
    body: {
      ok: false,
      success: false,
      outcome: 'key_required',
      error: 'key_required',
      adapter: params.adapter,
      provider: params.provider,
      envKeyName: params.envKeyName,
      vaultProvider: params.vaultProvider,
      message:
        params.message ??
        `Official API key required for ${params.adapter}: configure Vault key "${params.vaultProvider}", caller apiKeys, or env ${params.envKeyName}.`,
      ...(params.isPrivate ? { visibility: 'private' as const } : {}),
    },
  };
}

export async function resolveOfficialApiOrFallback<T>(params: {
  provider: string;
  adapterId?: string;
  userId?: string;
  vaultStore?: ApiKeyVaultStore;
  mcpVaultStore?: McpVaultStore;
  vaultMasterKey?: string;
  callerApiKeys?: unknown;
  callerHeaders?: unknown;
  env?: Record<string, unknown>;
  isPrivate?: boolean;
  htmlFallback?: () => Promise<T | null> | T | null;
}): Promise<
  | { kind: 'keyed'; key: Extract<ResolveOfficialApiKeyResult, { ok: true }> }
  | { kind: 'fallback'; data: T; guidanceWarning: string }
  | { kind: 'error'; response: { status: number; via: 'hub'; body: Record<string, unknown> } }
> {
  const keyRes = await resolveOfficialApiKey(params);
  if (keyRes.ok) {
    return { kind: 'keyed', key: keyRes };
  }
  if (keyRes.outcome === 'vault_error') {
    return {
      kind: 'error',
      response: {
        status: keyRes.status,
        via: 'hub',
        body: {
          ok: false,
          success: false,
          error: keyRes.error,
          adapter: keyRes.adapter,
          provider: keyRes.provider,
          message: keyRes.message,
          ...(params.isPrivate ? { visibility: 'private' as const } : {}),
        },
      },
    };
  }
  if (params.htmlFallback) {
    const fb = await params.htmlFallback();
    if (fb !== null && fb !== undefined) {
      return {
        kind: 'fallback',
        data: fb,
        guidanceWarning: keyRes.message,
      };
    }
  }
  return {
    kind: 'error',
    response: buildKeyRequiredResponse({
      adapter: keyRes.adapter,
      provider: keyRes.provider,
      envKeyName: keyRes.envKeyName,
      vaultProvider: keyRes.vaultProvider,
      message: keyRes.message,
      isPrivate: params.isPrivate,
    }),
  };
}

/**
 * Replaces every injected secret in an upstream response body with `[redacted]`, in raw, URL-encoded and
 * form-encoded (`+` for spaces) form. Unlike `scrubSecretFromText` this never truncates or rewrites the rest of the
 * body: it is applied to whole API payloads, which some upstreams echo the key into (e.g. `next` page URLs).
 */
export function redactSecretsInBody(body: string, secrets: readonly string[]): string {
  let out = body;
  for (const s of secrets) {
    if (!s || s.length < 4) continue;
    const forms = new Set([s, encodeURIComponent(s), encodeURIComponent(s).replace(/%20/g, '+')]);
    for (const f of forms) {
      if (out.includes(f)) out = out.split(f).join('[redacted]');
    }
  }
  return out;
}

export function scrubSecretFromText(rawText: string, secrets: readonly string[]): string {
  let out = sanitizeErrorMessageForSpan(rawText);
  for (const s of secrets) {
    if (s && s.length >= 4 && out.includes(s)) {
      out = out.split(s).join('[redacted]');
    }
  }
  return out;
}

function normalizeApiPathnameForComparison(pathname: string): string {
  try {
    return decodeURIComponent(pathname);
  } catch {
    return pathname;
  }
}

/**
 * Returns true when `fetchUrl` and `normalizedUrl` refer to the same origin and pathname
 * (ignoring query parameter additions/reordering from `setQueryParams` / `defaultQueryParams`
 * and percent-encoding differences such as `|` vs `%7C`).
 */
export function isSameApiEndpointOriginAndPath(fetchUrl: string, normalizedUrl: string): boolean {
  if (fetchUrl === normalizedUrl) return true;
  try {
    const fetchParsed = new URL(fetchUrl);
    const normParsed = new URL(normalizedUrl);
    return (
      fetchParsed.origin === normParsed.origin &&
      normalizeApiPathnameForComparison(fetchParsed.pathname) === normalizeApiPathnameForComparison(normParsed.pathname)
    );
  } catch {
    return fetchUrl === normalizedUrl;
  }
}

export interface OfficialApiKeyInjection {
  kind: 'header' | 'query';
  name: string;
  prefix?: string;
}

export interface OfficialApiFetchResult {
  ok: true;
  status: number;
  contentType: string;
  body: string;
  /** Scrubbed URL without query-param secrets (safe for metadata / logs). */
  finalUrl: string;
  truncated: boolean;
}

export interface OfficialApiFetchError {
  ok: false;
  status: number;
  error: string;
  message: string;
}

async function readLimitedText(
  body: ReadableStream<Uint8Array> | null,
  maxBytes: number,
  signal: AbortSignal,
): Promise<{ text: string; truncated: boolean }> {
  if (!body) return { text: '', truncated: false };
  const reader = body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  let truncated = false;
  try {
    while (true) {
      if (signal.aborted) break;
      const { value, done } = await reader.read();
      if (done) break;
      if (!value || value.byteLength === 0) continue;
      if (total + value.byteLength > maxBytes) {
        const take = Math.max(0, maxBytes - total);
        if (take > 0) chunks.push(value.subarray(0, take));
        total = maxBytes;
        truncated = true;
        await reader.cancel().catch(() => undefined);
        break;
      }
      chunks.push(value);
      total += value.byteLength;
    }
  } finally {
    reader.releaseLock();
  }
  const merged = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    merged.set(c, off);
    off += c.byteLength;
  }
  return { text: apiKeyDecoder.decode(merged), truncated };
}

/**
 * Origin-pinned authenticated official API fetch:
 *  - Validates public HTTPS URL (`isSafePublicHttpsUrl`).
 *  - Enforces RFC 9309 `robots.txt` via `fetchOverflowRobots` + `isRobotsAllowed` using host UA profile.
 *  - Injects API key ONLY on the pinned origin request (`redirect: 'manual'`), blocking 3xx / cross-origin redirects.
 *  - Scrubs secret keys from any error message and never exposes secret query parameters in `finalUrl`.
 */
export async function fetchWithOfficialApiKey(params: {
  url: string;
  apiKey: string;
  injection: OfficialApiKeyInjection;
  method?: 'GET' | 'POST' | 'PUT';
  body?: string;
  contentType?: string;
  accept?: string;
  extraHeaders?: Record<string, string>;
  fetchFn?: typeof fetch;
  sleepFn?: (ms: number) => Promise<void>;
  selfHost?: string;
  userAgent?: string;
  maxBytes?: number;
  timeoutMs?: number;
  respectRobots?: boolean;
}): Promise<OfficialApiFetchResult | OfficialApiFetchError> {
  const fetchFn = params.fetchFn ?? fetch;
  const sleepFn = params.sleepFn ?? ((ms: number) => new Promise<void>((r) => setTimeout(r, ms)));
  const maxBytes = Math.min(8 * 1024 * 1024, Math.max(1024, Math.floor(params.maxBytes ?? 2 * 1024 * 1024)));
  const timeoutMs = Math.min(30_000, Math.max(500, Math.floor(params.timeoutMs ?? 15_000)));
  const secretsToScrub: string[] = [params.apiKey];
  if (params.extraHeaders) {
    for (const [k, v] of Object.entries(params.extraHeaders)) {
      const lower = k.trim().toLowerCase();
      if (lower === 'client-id' || lower === 'authorization' || lower === 'x-api-key' || lower === 'apikey') {
        if (v && v.trim()) secretsToScrub.push(v.trim());
      }
    }
  }
  const safePublic = isSafePublicHttpsUrl(params.url, params.selfHost);
  if (!safePublic.ok) {
    return {
      ok: false,
      status: 400,
      error: 'invalid_url',
      message: scrubSecretFromText(safePublic.reason, secretsToScrub),
    };
  }

  const parsedUrl = safePublic.url;
  const pinnedOrigin = parsedUrl.origin.toLowerCase();
  const scrubbedUrl = sanitizeUrlForSpan(parsedUrl.toString());

  const host = parsedUrl.hostname.toLowerCase().replace(/\.+$/, '');
  const hostPolicy = resolveAdapterPolicyForUrl(parsedUrl.toString());
  const explicitUsajobsUa =
    (hostPolicy.adapterId === 'usajobs' || hostPolicy.userAgentProfile === 'usajobs') &&
    typeof params.userAgent === 'string' &&
    isValidUserAgentHeaderValue(params.userAgent)
      ? params.userAgent.trim()
      : undefined;
  const effectiveUa =
    explicitUsajobsUa ?? resolveUserAgentProfile(hostPolicy.userAgentProfile, params.userAgent ?? DEFAULT_EDGEFETCH_UA);
  const policyMinIntervalMs = Math.max(0, hostPolicy.minIntervalMs ?? 0);
  const serializeHost = hostPolicy.maxConcurrent === 1 || policyMinIntervalMs > 0;

  let releaseHostLock: (() => void) | undefined;
  try {
    if (serializeHost) {
      releaseHostLock = await acquireOverflowHostLock(host);
    }

    if (params.respectRobots !== false || hostPolicy.strictRobots === true) {
      const robots = await fetchOverflowRobots(
        parsedUrl.origin,
        effectiveUa,
        fetchFn,
        Date.now() + Math.min(timeoutMs, 10_000),
        params.selfHost ?? '',
      );
      if (robots.dnsNotFound) {
        return { ok: false, status: 502, error: 'dns_not_found', message: DNS_NOT_FOUND_MESSAGE };
      }
      const pathAndQuery = `${parsedUrl.pathname || '/'}${parsedUrl.search || ''}`;
      if (!isRobotsAllowed(robots, pathAndQuery)) {
        return {
          ok: false,
          status: 422,
          error: 'robots_disallowed',
          message: scrubSecretFromText(robots.reason ?? `robots.txt disallowed ${parsedUrl.pathname || '/'}`, secretsToScrub),
        };
      }
    }

    if (policyMinIntervalMs > 0) {
      const prevDone = getProcessHostLastFetchAt(host);
      if (prevDone !== undefined) {
        const wait = prevDone + policyMinIntervalMs - Date.now();
        if (wait > 0) {
          await sleepFn(wait);
        }
      }
    }

    const outboundUrl = new URL(parsedUrl.toString());
    const headers = new Headers({
      'user-agent': effectiveUa,
      accept: params.accept ?? 'application/json',
    });
    if (params.extraHeaders) {
      for (const [k, v] of Object.entries(params.extraHeaders)) {
        const lower = k.trim().toLowerCase();
        if (!lower || lower === 'cookie' || lower === 'cookie2' || lower === 'set-cookie' || /[\r\n\0]/.test(v)) continue;
        headers.set(k.trim(), v.trim());
      }
    }
    if (params.injection.kind === 'query') {
      outboundUrl.searchParams.set(params.injection.name, params.apiKey);
    } else {
      headers.set(params.injection.name, `${params.injection.prefix ?? ''}${params.apiKey}`);
    }
    if (params.method === 'POST' || params.method === 'PUT') {
      headers.set('content-type', params.contentType ?? 'application/json');
    }

    // Re-verify origin pinning right before dispatch
    if (outboundUrl.origin.toLowerCase() !== pinnedOrigin) {
      return { ok: false, status: 403, error: 'origin_pin_mismatch', message: 'API key fetch origin mismatch' };
    }

    const signal = AbortSignal.timeout(timeoutMs);
    let resp: Response;
    try {
      resp = await fetchFn(outboundUrl.toString(), {
        method: params.method ?? 'GET',
        headers,
        ...((params.method === 'POST' || params.method === 'PUT') && params.body !== undefined ? { body: params.body } : {}),
        redirect: 'manual',
        signal,
      });
    } catch (e) {
      if (policyMinIntervalMs > 0) recordProcessHostFetch(host, Date.now());
      return {
        ok: false,
        status: 502,
        error: 'upstream_fetch_failed',
        message: scrubSecretFromText(e instanceof Error ? e.message : String(e), secretsToScrub),
      };
    }
    if (policyMinIntervalMs > 0) recordProcessHostFetch(host, Date.now());

    // Strictly block 3xx redirects so API keys (in headers or query params) can NEVER be forwarded to redirect targets.
    if (resp.status >= 300 && resp.status < 400) {
      await resp.body?.cancel().catch(() => undefined);
      const loc = resp.headers.get('location')?.trim() ?? '';
      let crossOrigin = false;
      if (loc) {
        try {
          const nextUrl = new URL(loc, parsedUrl);
          crossOrigin = nextUrl.origin.toLowerCase() !== pinnedOrigin;
        } catch {
          crossOrigin = true;
        }
      }
      return {
        ok: false,
        status: 403,
        error: crossOrigin ? 'cross_origin_redirect_blocked' : 'redirect_blocked',
        message: crossOrigin
          ? 'Blocked cross-origin 3xx redirect on authenticated official API request.'
          : 'Blocked 3xx redirect on authenticated official API request (origin-pinned).',
      };
    }

    const { text, truncated } = await readLimitedText(resp.body, maxBytes, signal);
    const contentType = resp.headers.get('content-type') ?? 'application/json';
    if (!resp.ok) {
      return {
        ok: false,
        status: resp.status,
        error: `upstream_http_${resp.status}`,
        message: scrubSecretFromText(`Official API returned HTTP ${resp.status} for ${scrubbedUrl}`, secretsToScrub),
      };
    }

    return {
      ok: true,
      status: resp.status,
      contentType,
      // Never hand the key back: some APIs echo it into the payload (pagination URLs, debug fields).
      body: redactSecretsInBody(text, secretsToScrub),
      finalUrl: scrubbedUrl,
      truncated,
    };
  } finally {
    releaseHostLock?.();
  }
}
