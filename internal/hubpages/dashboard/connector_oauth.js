el('mcp-oauth-start-btn').addEventListener('click', async () => {
  el('mc-status').textContent = 'Starting OAuth 2.1 PKCE...';
  const res = await fetch('/admin/mcp/oauth/start', {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'x-csrf-token': CSRF },
    body: JSON.stringify({
      remoteUrl: el('mc-url').value.trim(),
      slug: el('mc-slug').value.trim(),
      name: el('mc-name').value.trim(),
      transport: el('mc-transport').value,
      domains: el('mc-domains').value.split(',').map((s) => s.trim()).filter(Boolean),
    }),
  });
  const out = await res.json();
  if (out.ok && out.authorizationUrl) {
    location.href = out.authorizationUrl;
  } else {
    el('mc-status').textContent = out.message || out.error || 'OAuth start failed';
  }
});
