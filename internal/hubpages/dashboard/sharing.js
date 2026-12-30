async function loadSharingCard() {
  const { status, out } = await adminApi('GET', '/admin/api/mcp/shares');
  if (status === 401) { location.reload(); return; }
  const tbody = el('sharing-tbody');
  if (status !== 200 || !out.ok) {
    tbody.innerHTML = '<tr><td colspan="3" class="muted">' + esc(apiErr(status, out)) + '</td></tr>';
    return;
  }
  const servers = Array.isArray(out.servers) ? out.servers : [];
  const shares = Array.isArray(out.shares) ? out.shares : [];
  tbody.innerHTML = servers.length ? servers.map((srv) => {
    const mine = shares.filter((sh) => sh.slug === srv.slug);
    const chips = mine.length ? mine.map((sh) =>
      '<span class="chip"><code>' + esc(sh.subject === '*' ? 'everyone' : sh.subject) + '</code> ' +
      '<button type="button" class="danger" data-share-del-slug="' + esc(srv.slug) + '" data-share-del-subject="' + esc(sh.subject) + '" style="padding:1px 6px;font-size:0.7rem">Unshare</button></span>').join(' ') : '<span class="muted">not shared</span>';
    return '<tr>' +
      '<td><strong>' + esc(srv.name) + '</strong> <span class="muted"><code>' + esc(srv.slug) + '</code></span></td>' +
      '<td>' + chips + '</td>' +
      '<td style="display:flex;gap:6px;flex-wrap:wrap;align-items:center">' +
        '<button type="button" data-share-everyone="' + esc(srv.slug) + '" style="padding:4px 8px;font-size:0.75rem">Share with everyone</button>' +
        '<input type="text" data-share-user-input="' + esc(srv.slug) + '" placeholder="user id (e.g. gh_123)" style="min-width:140px">' +
        '<button type="button" class="primary" data-share-user="' + esc(srv.slug) + '" style="padding:4px 8px;font-size:0.75rem">Share</button>' +
      '</td>' +
    '</tr>';
  }).join('') : '<tr><td colspan="3" class="muted">No connected servers to share.</td></tr>';
  const allWrap = el('sharing-all-wrap');
  if (Array.isArray(out.allShares)) {
    allWrap.style.display = 'block';
    el('sharing-all-tbody').innerHTML = out.allShares.length ? out.allShares.map((sh) =>
      '<tr><td><code>' + esc(sh.ownerUserId) + '</code></td><td><code>' + esc(sh.slug) + '</code></td><td><code>' + esc(sh.subject) + '</code></td>' +
      '<td><button type="button" class="danger" data-share-del-owner="' + esc(sh.ownerUserId) + '" data-share-del-slug="' + esc(sh.slug) + '" data-share-del-subject="' + esc(sh.subject) + '">Remove</button></td></tr>').join('')
      : '<tr><td colspan="4" class="muted">No shares yet.</td></tr>';
  } else {
    allWrap.style.display = 'none';
  }
}

async function onSharingClick(ev) {
  const everyone = ev.target.closest('[data-share-everyone]');
  const userBtn = ev.target.closest('[data-share-user]');
  const delBtn = ev.target.closest('[data-share-del-slug]');
  let res = null;
  if (everyone) {
    res = await adminApi('POST', '/admin/api/mcp/shares', { slug: everyone.getAttribute('data-share-everyone'), subject: '*' });
  } else if (userBtn) {
    const slug = userBtn.getAttribute('data-share-user');
    const inp = document.querySelector('[data-share-user-input="' + CSS.escape(slug) + '"]');
    const subject = inp ? inp.value.trim() : '';
    if (!subject) { el('sharing-status').textContent = 'Enter a user id to share with.'; return; }
    res = await adminApi('POST', '/admin/api/mcp/shares', { slug, subject });
  } else if (delBtn) {
    const body = { slug: delBtn.getAttribute('data-share-del-slug'), subject: delBtn.getAttribute('data-share-del-subject') };
    const owner = delBtn.getAttribute('data-share-del-owner');
    if (owner) body.ownerUserId = owner;
    res = await adminApi('DELETE', '/admin/api/mcp/shares', body);
  }
  if (!res) return;
  if (res.status === 401) { location.reload(); return; }
  el('sharing-status').textContent = (res.status >= 200 && res.status < 400 && res.out.ok) ? 'Sharing updated.' : ('Error: ' + apiErr(res.status, res.out));
  loadSharingCard();
}
el('sharing-tbody').addEventListener('click', onSharingClick);
el('sharing-all-tbody').addEventListener('click', onSharingClick);
