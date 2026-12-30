/** The pages that tell a site who this crawler is, with the key directory checked by another implementation of Ed25519. */
import assert from 'node:assert/strict';
import { createHash, createPublicKey, generateKeyPairSync, verify } from 'node:crypto';
import test from 'node:test';
import {
  type BotAuthEnv,
  buildNodeBotAuthClearFrame,
  buildNodeBotAuthFrame,
  handleBotTransparencyRoutes,
  isSecureOrLoopbackOrigin,
} from '../src/bot-auth.ts';

const DIRECTORY = 'https://hub.example.com/.well-known/http-message-signatures-directory';
const DOCUMENT = 'https://hub.example.com/.well-known/edgefetch-bot.json';
const BOT_PAGE = 'https://hub.example.com/bot';

function newKey() {
  const { d, x } = generateKeyPairSync('ed25519').privateKey.export({ format: 'jwk' }) as { d: string; x: string };
  return { seed: d, publicKey: x, kid: createHash('sha256').update(`{"crv":"Ed25519","kty":"OKP","x":"${x}"}`).digest('base64url') };
}

async function ask(url: string, env: BotAuthEnv, init?: RequestInit, exempted: string[] = []) {
  const res = await handleBotTransparencyRoutes(new Request(url, init), new URL(url), env, '2.4.0', async () => exempted);
  assert.ok(res);
  return res;
}

interface Key {
  kid: string;
  x: string;
  nbf: number;
  exp?: number;
}
const publishedKeys = async (env: BotAuthEnv) => ((await (await ask(DIRECTORY, env)).json()) as { keys: Key[] }).keys;

test('the key directory is signed with the key it publishes', async () => {
  const key = newKey();
  const both = Buffer.concat([Buffer.from(key.seed, 'base64url'), Buffer.from(key.publicKey, 'base64url')]).toString('base64url');
  for (const secret of [key.seed, both]) {
    const res = await ask(DIRECTORY, { BOT_SIGNING_PRIVATE_KEY: secret });
    assert.match(res.headers.get('content-type') ?? '', /^application\/http-message-signatures-directory\+json/);
    assert.equal(res.headers.get('cache-control'), 'public, max-age=240');
    const body = await res.text();
    const { keys } = JSON.parse(body) as { keys: Key[] };
    assert.deepEqual(keys.map((k) => [k.kid, k.x]), [[key.kid, key.publicKey]]);
    assert.equal(res.headers.get('content-digest'), `sha-256=:${createHash('sha256').update(body).digest('base64')}:`);

    const params = (res.headers.get('signature-input') ?? '').replace(/^sig1=/, '');
    assert.match(
      params,
      new RegExp(`^\\("@authority";req\\);created=\\d+;expires=\\d+;keyid="${key.kid}";alg="ed25519";nonce="[A-Za-z0-9+/=]{44}";tag="http-message-signatures-directory"$`),
    );
    const signature = Buffer.from(/^sig1=:(.+):$/.exec(res.headers.get('signature') ?? '')?.[1] ?? '', 'base64');
    const signedFor = (host: string) =>
      verify(
        null,
        Buffer.from(`"@authority";req: ${host}\n"@signature-params": ${params}`),
        createPublicKey({ key: { kty: 'OKP', crv: 'Ed25519', x: key.publicKey }, format: 'jwk' }),
        signature,
      );
    assert.equal(signedFor('hub.example.com'), true);
    assert.equal(signedFor('other.example.com'), false);
  }
});

test('the key directory lists every usable key once, with its dates', async () => {
  const [own, other] = [newKey(), newKey()];
  const keys = await publishedKeys({
    BOT_SIGNING_PRIVATE_KEY: own.seed,
    BOT_SIGNING_PUBLIC_KEY: `${own.publicKey}, ,AA==,${other.publicKey},!!!`,
    BOT_KEY_NBF: '1767225700',
    BOT_KEY_EXP: '1767229000',
  });
  assert.deepEqual(keys.map((k) => [k.kid, k.nbf, k.exp]), [[own.kid, 1767225700, 1767229000], [other.kid, 1767225700, 1767229000]]);
  for (const bounds of [{}, { BOT_KEY_NBF: ' ', BOT_KEY_EXP: 'bad' }, { BOT_KEY_EXP: '1600000000' }]) {
    const [key] = await publishedKeys({ BOT_SIGNING_PUBLIC_KEY: own.publicKey, ...bounds });
    assert.deepEqual([key?.nbf, key?.exp], [1767225600, undefined]);
  }
});

test('a hub without a usable private key does not claim to sign', async () => {
  for (const secret of [undefined, ' ', '!!!', 'AA==']) {
    const env = { BOT_SIGNING_PRIVATE_KEY: secret };
    const directory = await ask(DIRECTORY, env);
    assert.equal(directory.status, 200);
    assert.equal(directory.headers.get('cache-control'), 'public, max-age=3600');
    assert.equal(directory.headers.get('signature'), null);
    assert.deepEqual(await directory.json(), { keys: [] });
    const botRes = await ask(DOCUMENT, env);
    assert.equal(botRes.headers.get('cache-control'), 'public, max-age=3600');
    const { webBotAuth } = (await botRes.json()) as { webBotAuth: { directorySelfSigned: boolean } };
    assert.equal(webBotAuth.directorySelfSigned, false);
  }
});

test('the bot document names the crawler, its contact and its rules', async () => {
  const key = newKey();
  const doc = (await (
    await ask(DOCUMENT, { BOT_SIGNING_PRIVATE_KEY: key.seed, USER_AGENT: 'CustomUA/1.0', BOT_CONTACT_URL: 'https://contact.example.com' })
  ).json()) as object;
  assert.deepEqual(doc, {
    bot: 'EdgeFetch',
    version: '2.4.0',
    category: 'user-triggered-agent-retrieval',
    userAgent: 'CustomUA/1.0',
    robotsToken: 'CustomUA',
    operatorContact: 'https://contact.example.com',
    documentation: 'https://edgefetch.dev/site-owners/',
    sourceRepository: 'https://github.com/bartrumb/edgefetch',
    policies: {
      robotsTxt: 'enforced',
      robotsTxtUnreachable: 'proceed-when-no-rules-returned',
      contentSignals: 'honored (ai-input)',
      crawlDelay: 'honored',
      retryAfter: 'honored',
      http402: 'reported-never-auto-paid',
      antiBotChallenges: 'halt-immediately-never-bypass',
      aiModelTraining: false,
    },
    webBotAuth: { rfc9421Supported: true, keyScope: 'per-hub-deployment', directorySelfSigned: true, directoryUrl: DIRECTORY, activeKeyIds: [key.kid] },
  });
  const exempting = (await (await ask(DOCUMENT, {}, undefined, ['docs.example.com'])).json()) as { policies: { robotsTxt: string } };
  assert.equal(exempting.policies.robotsTxt, 'enforced-except-hosts-exempted-by-operator');
});

test('only GET and HEAD are answered', async () => {
  for (const url of [DIRECTORY, DOCUMENT, BOT_PAGE]) {
    const res = await ask(url, {}, { method: 'HEAD' });
    assert.equal(res.status, 200);
    assert.equal(await res.text(), '');
  }
  for (const [url, method] of [[DOCUMENT, 'POST'], [BOT_PAGE, 'POST'], ['https://hub.example.com/other', 'GET']] as const) {
    assert.equal(await handleBotTransparencyRoutes(new Request(url, { method }), new URL(url), {}, '2.4.0'), null);
  }
});

test('/bot renders public HTML documentation with key IDs and escaping', async () => {
  const key = newKey();
  const res = await ask(BOT_PAGE, {
    BOT_SIGNING_PRIVATE_KEY: key.seed,
    USER_AGENT: 'Bot <tag>',
    BOT_CONTACT_URL: 'mailto:ops@example.com',
  });
  assert.equal(res.status, 200);
  assert.match(res.headers.get('content-type') ?? '', /^text\/html/);
  assert.equal(res.headers.get('x-content-type-options'), 'nosniff');
  const html = await res.text();
  assert.match(html, /EdgeFetch Bot Documentation/);
  assert.match(html, /Bot &lt;tag&gt;/);
  assert.match(html, new RegExp(key.kid));
  assert.match(html, /mailto:ops@example\.com/);
});

test('buildNodeBotAuthFrame enforces secure or loopback origins and valid seeds', () => {
  const key = newKey();
  assert.equal(isSecureOrLoopbackOrigin('https://hub.example.com'), true);
  assert.equal(isSecureOrLoopbackOrigin('http://127.0.0.1:8787'), true);
  assert.equal(isSecureOrLoopbackOrigin('http://localhost:8787'), true);
  assert.equal(isSecureOrLoopbackOrigin('http://[::1]:8787'), true);
  assert.equal(isSecureOrLoopbackOrigin('http://hub.example.com'), false);

  assert.equal(buildNodeBotAuthFrame(key.seed, 'http://hub.example.com'), null);
  assert.equal(buildNodeBotAuthFrame('invalid!!!', 'https://hub.example.com'), null);

  const frame = buildNodeBotAuthFrame(key.seed, 'https://hub.example.com');
  assert.ok(frame);
  assert.deepEqual(JSON.parse(frame), {
    type: 'bot_auth',
    signingKey: key.seed,
    directoryUrl: DIRECTORY,
  });
  assert.deepEqual(JSON.parse(buildNodeBotAuthClearFrame()), {
    type: 'bot_auth',
    signingKey: '',
    directoryUrl: '',
  });
});
