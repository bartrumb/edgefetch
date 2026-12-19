/** Asks GitHub for the newest release. Go decides what that means for the hub and its nodes (internal/release). */
import hubPkg from '../package.json';
import { readTextCapped } from './bytes';
import { callCoreWasm } from './wasm-bridge';

export const HUB_VERSION: string = hubPkg.version;

export interface UpdateCheckEnv {
  EDGEFETCH_DISABLE_UPDATE_CHECK?: string;
  DO_NOT_TRACK?: string;
  SAFE_PUBLIC_FETCH?: typeof fetch;
  SAFE_FETCH?: typeof fetch;
}

export interface UpdateCheckStatus {
  enabled: boolean;
  pillStatus: 'up_to_date' | 'update_available' | 'disabled' | 'unknown';
  pillLabel: string;
  currentVersion: string;
  latestVersion?: string;
  latestTag?: string;
  releaseUrl?: string;
  hubUpdateAvailable: boolean;
  outdatedAgents: Array<{ siteId: string; version: string }>;
  checkedAt?: number;
  signingKeySpkiB64: string;
}

interface ReleaseCheck {
  /** Set when GitHub must be asked first. */
  fetchUrl?: string;
  userAgent?: string;
  status: UpdateCheckStatus;
  latest?: object;
  validUntil: number;
}

// The newest release as Go left it, and the last answer. The dashboard asks every 15 seconds.
let latest: object | undefined;
let answered: { question: string; check: ReleaseCheck } | undefined;

export function resetUpdateCheckCacheForTests(): void {
  latest = undefined;
  answered = undefined;
}

export async function checkHubUpdateStatus(params: {
  agents?: Array<{ siteId: string; version?: string }>;
  env: UpdateCheckEnv;
  currentVersion?: string;
  nowMs?: number;
}): Promise<UpdateCheckStatus> {
  const { env } = params;
  const now = params.nowMs ?? Date.now();
  const question = {
    currentVersion: params.currentVersion ?? HUB_VERSION,
    agents: (params.agents ?? []).map(({ siteId, version }) => ({ siteId, version })),
    disable: env.EDGEFETCH_DISABLE_UPDATE_CHECK ?? '',
    doNotTrack: env.DO_NOT_TRACK ?? '',
  };
  const key = JSON.stringify(question);
  if (answered?.question === key && now < answered.check.validUntil) return answered.check.status;

  let check = callCoreWasm<ReleaseCheck>('release_check', { ...question, latest, now });
  if (check.fetchUrl) {
    const reply = await fetchLatestRelease(check.fetchUrl, check.userAgent ?? '', env);
    check = callCoreWasm<ReleaseCheck>('release_check', { ...question, reply, now });
  }
  latest = check.latest ?? latest;
  answered = { question: key, check };
  return check.status;
}

/** GitHub's reply, or '' when there is none. */
async function fetchLatestRelease(url: string, userAgent: string, env: UpdateCheckEnv): Promise<string> {
  const doFetch = env.SAFE_PUBLIC_FETCH ?? env.SAFE_FETCH ?? fetch;
  try {
    const res = await doFetch(url, {
      redirect: 'manual',
      headers: { accept: 'application/vnd.github+json', 'user-agent': userAgent },
      signal: AbortSignal.timeout(2_500),
    });
    if (!res.ok) {
      await res.body?.cancel().catch(() => undefined);
      return '';
    }
    return await readTextCapped(res, 65_536);
  } catch {
    return '';
  }
}

const atLeast = new Map<string, boolean>();

/** Whether a node's version is readable and not older than `minimum`. Asked for each relay, so the answers are kept. */
export function versionAtLeast(version: string | undefined, minimum: string): boolean {
  if (!version) return false;
  const key = `${version} ${minimum}`;
  let ok = atLeast.get(key);
  if (ok === undefined) {
    ok = callCoreWasm<{ ok: boolean }>('version_at_least', { version, minimum }).ok;
    if (atLeast.size >= 64) atLeast.clear();
    atLeast.set(key, ok);
  }
  return ok;
}
