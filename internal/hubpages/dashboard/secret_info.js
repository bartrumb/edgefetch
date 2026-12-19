function keyInfoHtml(s) {
  const i = s && s.info;
  if (!i) return '';
  const id = 'key-pop-' + String(s.name).replace(/[^A-Za-z0-9_]/g, '');
  const link = (typeof i.url === 'string' && i.url.indexOf('https://') === 0)
    ? ' <a href="' + esc(i.url) + '" target="_blank" rel="noopener noreferrer">' + esc(i.url.replace(/^https:[/][/]/, '')) + '</a>'
    : '';
  return '<span class="key-info"><button type="button" data-key-info aria-expanded="false" aria-controls="' + id + '" aria-label="About ' + esc(s.name) + '">i</button>' +
    '<span class="key-pop" id="' + id + '" role="tooltip"><dl>' +
    '<dt>What it does</dt><dd>' + esc(i.what) + '</dd>' +
    '<dt>Benefit</dt><dd>' + esc(i.benefit) + '</dd>' +
    '<dt>Where to get it</dt><dd>' + esc(i.obtain) + link + '</dd>' +
    '</dl></span></span>';
}

document.addEventListener('click', (ev) => {
  const btn = ev.target.closest ? ev.target.closest('[data-key-info]') : null;
  document.querySelectorAll('.key-info.open').forEach((n) => {
    if (!btn || n !== btn.parentElement) { n.classList.remove('open'); const b = n.querySelector('[data-key-info]'); if (b) b.setAttribute('aria-expanded', 'false'); }
  });
  if (btn) {
    const wrap = btn.parentElement;
    const open = wrap.classList.toggle('open');
    btn.setAttribute('aria-expanded', open ? 'true' : 'false');
  }
});
document.addEventListener('keydown', (ev) => {
  if (ev.key === 'Escape') document.querySelectorAll('.key-info.open').forEach((n) => n.classList.remove('open'));
});
