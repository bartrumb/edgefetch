el('mcp-oauth-start-btn').addEventListener('click', async () => {
  el('mc-status').textContent = 'Starting OAuth 2.1 PKCE...';
  const { status, out } = await adminApi('POST', '/admin/mcp/oauth/start', {
    remoteUrl: el('mc-url').value.trim(),
    slug: el('mc-slug').value.trim(),
    name: el('mc-name').value.trim(),
    transport: el('mc-transport').value,
    domains: el('mc-domains').value.split(',').map((s) => s.trim()).filter(Boolean),
  });
  if (status === 401) { location.reload(); return; }
  if (status >= 200 && status < 400 && out && out.ok && typeof out.authorizationUrl === 'string' && out.authorizationUrl.indexOf('https://') === 0) {
    location.href = out.authorizationUrl;
  } else if (status >= 200 && status < 400 && out && out.ok) {
    el('mc-status').textContent = 'Error: invalid OAuth authorization URL (must use https://)';
  } else {
    el('mc-status').textContent = 'Error: ' + apiErr(status, out);
  }
});
