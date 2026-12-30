let policyCardsLoaded = false;
function apiErr(status, out) {
  return (out && (out.message || out.error)) || (status ? 'HTTP ' + status : 'Network error');
}
async function adminApi(method, path, body) {
  const init = { method, headers: { 'accept': 'application/json' } };
  if (method !== 'GET') {
    init.headers['content-type'] = 'application/json';
    init.headers['x-csrf-token'] = CSRF;
    init.body = JSON.stringify(body || {});
  }
  let res;
  try {
    res = await fetch(path, init);
  } catch (err) {
    return { status: 0, out: { error: 'network_error', message: (err && err.message) ? err.message : 'Network error' } };
  }
  let out = {};
  try { out = await res.json(); } catch {}
  return { status: res.status, out };
}
