/** Lifetimes, quotas and rate limits of the OAuth server and the admin session. */
export const MAX_OAUTH_GRANTS_PER_USER = 64;
export const MAX_OAUTH_TOKENS_PER_USER = MAX_OAUTH_GRANTS_PER_USER * 3;
export const MAX_OAUTH_GRANTS_PER_OPEN_USER = 4;
export const MAX_OAUTH_TOKENS_PER_OPEN_USER = MAX_OAUTH_GRANTS_PER_OPEN_USER * 3;
export const MAX_OAUTH_TOKENS_GLOBAL = 65_536;
export const MAX_OAUTH_TOKENS_NON_OWNER_GLOBAL = MAX_OAUTH_TOKENS_GLOBAL - MAX_OAUTH_TOKENS_PER_USER * 4;
export const RESERVED_VETTED_OAUTH_TOKEN_POOL = Math.max(128 * 3, Math.floor(MAX_OAUTH_TOKENS_GLOBAL * 0.2));
export const MAX_OAUTH_TOKENS_OPEN_GLOBAL = MAX_OAUTH_TOKENS_GLOBAL - RESERVED_VETTED_OAUTH_TOKEN_POOL;
export const MAX_OAUTH_CODES_PER_USER = 32;
export const MAX_OAUTH_CODES_PER_OPEN_USER = 4;
export const MAX_OAUTH_CODES_GLOBAL = 16_384;
export const MAX_OAUTH_CODES_OPEN_GLOBAL = Math.floor(MAX_OAUTH_CODES_GLOBAL * 0.8);
export const MAX_REFRESH_ROTATIONS_PER_GRANT_WINDOW = 6;
export const REFRESH_RATE_LIMIT_WINDOW_MS = 60_000;

export const AUTH_CODE_TTL_MS = 90_000; // 90s single-use authorization code
export const ACCESS_TOKEN_TTL_MS = 60 * 60 * 1_000; // 1h access token (with 90d rotating refresh token)
export const REFRESH_TOKEN_TTL_MS = 90 * 24 * 60 * 60 * 1_000; // 90d rotating refresh token
export const ADMIN_SESSION_TTL_MS = 8 * 60 * 60_000; // 8h admin browser session
export const RATE_LIMIT_WINDOW_MS = 5 * 60_000; // 5m brute-force window
export const RATE_LIMIT_MAX_FAILURES = 5;
export const REGISTER_RATE_LIMIT_MAX = 20; // Max 20 anonymous client registrations per 5m per IP
export const MAX_AUTH_FAILURE_BUCKETS = 100; // Bounds SQLite auth_failures against spoofed IPv6 sprays
