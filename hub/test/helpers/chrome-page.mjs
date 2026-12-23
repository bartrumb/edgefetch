/**
 * A page of a test hub in a real Chrome. Chrome never reaches the network: every request for the hub's origin is answered
 * by `answer`, and any other request fails.
 */
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

export const CHROME = process.env.EDGEFETCH_CHROME_BIN;

/** Opens `url`. `answer(url, init)` resolves to a Response. Close the page when done. */
export async function openPage(url, answer, { width = 1280, height = 800 } = {}) {
  const profile = mkdtempSync(join(tmpdir(), 'edgefetch-chrome-'));
  const args = ['--headless=new', '--no-sandbox', '--no-first-run', '--disable-gpu', '--disable-dev-shm-usage'];
  const chrome = spawn(CHROME, [...args, '--remote-debugging-pipe', `--user-data-dir=${profile}`, 'about:blank'], {
    stdio: ['ignore', 'ignore', 'ignore', 'pipe', 'pipe'],
  });
  const waiting = new Map();
  const listeners = [];
  let seq = 0;
  let unread = '';
  const gone = (err) => {
    for (const { reject } of waiting.values()) reject(err);
    waiting.clear();
  };
  chrome.once('error', gone);
  chrome.once('exit', (code) => gone(new Error(`Chrome stopped with code ${code}`)));
  chrome.stdio[3].on('error', gone);
  chrome.stdio[4].setEncoding('utf8').on('data', (chunk) => {
    const messages = (unread + chunk).split('\0');
    unread = messages.pop();
    for (const text of messages) {
      const message = JSON.parse(text);
      if (message.id === undefined) for (const listen of listeners) listen(message);
      const call = waiting.get(message.id);
      waiting.delete(message.id);
      if (message.error) call?.reject(new Error(message.error.message));
      else call?.resolve(message.result);
    }
  });
  const send = (method, params = {}, sessionId = undefined) =>
    new Promise((resolve, reject) => {
      waiting.set(++seq, { resolve, reject });
      chrome.stdio[3].write(`${JSON.stringify({ id: seq, method, params, sessionId })}\0`);
    });
  const close = async () => {
    const stopped = chrome.exitCode === null ? new Promise((done) => chrome.once('exit', done)) : null;
    chrome.kill();
    await stopped;
    rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
  };

  try {
    const { targetInfos } = await send('Target.getTargets');
    const { targetId } = targetInfos.find((t) => t.type === 'page');
    const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
    const tell = (method, params) => send(method, params, sessionId);
    const { origin } = new URL(url);
    listeners.push(({ method, params }) => {
      if (method === 'Page.javascriptDialogOpening') tell('Page.handleJavaScriptDialog', { accept: true }).catch(() => {});
      if (method !== 'Fetch.requestPaused') return;
      const { requestId, request } = params;
      const reply = async () => {
        const asked = new URL(request.url);
        if (asked.origin !== origin) return tell('Fetch.failRequest', { requestId, errorReason: 'AddressUnreachable' });
        const res = await answer(`${asked.pathname}${asked.search}`, {
          method: request.method,
          headers: request.headers,
          ...(request.postData === undefined ? {} : { body: request.postData }),
        });
        return tell('Fetch.fulfillRequest', {
          requestId,
          responseCode: res.status,
          responseHeaders: [...res.headers].map(([name, value]) => ({ name, value })),
          body: Buffer.from(await res.arrayBuffer()).toString('base64'),
        });
      };
      reply().catch(() => tell('Fetch.failRequest', { requestId, errorReason: 'Failed' }).catch(() => {}));
    });
    await tell('Page.enable');
    await tell('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: false });
    await tell('Fetch.enable', { patterns: [{ urlPattern: '*' }] });

    /** The value of an expression in the page. */
    const evaluate = async (expression) => {
      const { result, exceptionDetails } = await tell('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
      return result.value;
    };
    /** Waits until an expression in the page is true. */
    const until = async (expression, timeoutMs = 20_000) => {
      const end = Date.now() + timeoutMs;
      while (!(await evaluate(expression).catch(() => false))) {
        if (Date.now() > end) throw new Error(`the page never reached: ${expression}`);
        await new Promise((r) => setTimeout(r, 50));
      }
    };
    await tell('Page.navigate', { url });
    return { evaluate, until, close };
  } catch (err) {
    await close();
    throw err;
  }
}
