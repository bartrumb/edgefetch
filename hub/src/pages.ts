/** The pages that the hub shows in a browser. Go writes them (internal/hubpages). */
import { callCoreWasm } from './wasm-bridge';

const render = (op: string, params: object): string => callCoreWasm<{ html: string }>(op, params).html;

// The same values give the same page, so a reload of the sign-in page or the dashboard does not need the engine.
const MAX_KEPT = 8;
const kept = new Map<string, string>();

function renderOnce(op: string, params: object): string {
  const key = op + JSON.stringify(params);
  let html = kept.get(key);
  if (html === undefined) {
    html = render(op, params);
    if (kept.size >= MAX_KEPT) kept.clear();
    kept.set(key, html);
  }
  return html;
}

export interface DashboardPage {
  serviceName: string;
  mcpSlug: string;
  sampleUrl: string;
  origin: string;
  csrf: string;
  userId: string;
  githubLogin?: string;
  role: string;
  targets: string[];
  defaultTarget: string;
}

export interface LoginPage {
  serviceName: string;
  error?: string;
  github: boolean;
  ownerToken: boolean;
}

export interface ConsentPage {
  serviceName: string;
  clientName: string;
  redirectUri: string;
  scopes: string[];
  sealed: string;
  csrf: string;
  signedIn: boolean;
  signedInLabel?: string;
  githubLoginUrl?: string;
  ownerToken: boolean;
  error?: string;
}

export const dashboardPage = (params: DashboardPage): string => renderOnce('page_dashboard', params);
export const loginPage = (params: LoginPage): string => renderOnce('page_login', params);
export const consentPage = (params: ConsentPage): string => render('page_consent', params);
export const signInErrorPage = (params: { serviceName: string; title: string; message: string }): string =>
  render('page_sign_in_error', params);
