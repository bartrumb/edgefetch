let policyCardsLoaded = false;
async function adminApi(method, path, body) {
  const init = { method, headers: { 'accept': 'application/json' } };
  if (method !== 'GET') {
    init.headers['content-type'] = 'application/json';
    init.headers['x-csrf-token'] = CSRF;
    init.body = JSON.stringify(body || {});
  }
  const res = await fetch(path, init);
  let out = {};
  try { out = await res.json(); } catch {}
  return { status: res.status, out };
}
