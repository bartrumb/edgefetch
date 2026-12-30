const els = {
  hubUrl: document.getElementById('hubUrl'),
  callerToken: document.getElementById('callerToken'),
  collectionId: document.getElementById('collectionId'),
  clipBtn: document.getElementById('clipBtn'),
  saveBtn: document.getElementById('saveBtn'),
  statusBox: document.getElementById('statusBox'),
};

function showStatus(msg) {
  els.statusBox.hidden = false;
  els.statusBox.textContent = msg;
}

function validateHubUrl(raw) {
  const trimmed = raw.trim().replace(/\/+$/, '');
  if (!trimmed) {
    throw new Error('Hub URL is required.');
  }
  let parsed;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error('Hub URL is not a valid URL.');
  }
  if (parsed.username || parsed.password) {
    throw new Error('Hub URL must not include embedded credentials.');
  }
  if (parsed.search || parsed.hash || trimmed.includes('?') || trimmed.includes('#')) {
    throw new Error('Hub URL must not include a query string or fragment.');
  }
  const proto = parsed.protocol.toLowerCase();
  const host = parsed.hostname.toLowerCase();
  const isLoopback = host === '127.0.0.1' || host === 'localhost' || host === '[::1]' || host === '::1';
  if (proto === 'https:' || (proto === 'http:' && isLoopback)) {
    return `${parsed.origin}${parsed.pathname.replace(/\/+$/, '')}`;
  }
  throw new Error('Hub URL must use https://, or http:// on loopback (127.0.0.1, localhost, or [::1]).');
}

async function loadSettings() {
  const cfg = await chrome.storage.local.get([
    'hubUrl',
    'callerToken',
    'collectionId',
  ]);
  els.hubUrl.value = cfg.hubUrl || 'http://127.0.0.1:8787';
  els.callerToken.value = cfg.callerToken || '';
  els.collectionId.value = cfg.collectionId || 'browser-clips';
}

async function ensureHubHostPermission(hubUrl) {
  const parsed = new URL(hubUrl);
  const host = parsed.hostname.toLowerCase();
  const isLoopback = host === '127.0.0.1' || host === 'localhost' || host === '[::1]' || host === '::1';
  if (parsed.protocol.toLowerCase() === 'http:' && isLoopback) {
    return;
  }
  if (!chrome?.permissions?.request) {
    return;
  }
  const bareHost = host.startsWith('[') ? host : parsed.hostname;
  const originPattern = `${parsed.protocol}//${bareHost}/*`;
  const granted = await chrome.permissions.request({ origins: [originPattern] });
  if (!granted) {
    throw new Error(`Host permission for ${originPattern} was not granted.`);
  }
}

async function saveSettings() {
  const hubUrl = validateHubUrl(els.hubUrl.value);
  await ensureHubHostPermission(hubUrl);
  const cfg = {
    hubUrl,
    callerToken: els.callerToken.value.trim(),
    collectionId: els.collectionId.value.trim() || 'browser-clips',
  };
  await chrome.storage.local.set(cfg);
  showStatus('Settings saved.');
  return cfg;
}

els.saveBtn.addEventListener('click', () => {
  saveSettings().catch((err) => showStatus(`Save failed: ${err.message}`));
});

function validateTabUrl(raw) {
  const trimmed = typeof raw === 'string' ? raw.trim() : '';
  if (!trimmed) {
    return { ok: false, reason: 'Cannot clip an empty browser tab.' };
  }
  let parsed;
  try {
    parsed = new URL(trimmed);
  } catch {
    return { ok: false, reason: 'Cannot clip this browser tab (invalid URL).' };
  }
  const proto = parsed.protocol.toLowerCase();
  if (proto !== 'http:' && proto !== 'https:') {
    return {
      ok: false,
      reason: `Cannot clip ${proto} tabs — only http:// and https:// pages are supported.`,
    };
  }
  return { ok: true, url: trimmed };
}

els.clipBtn.addEventListener('click', async () => {
  try {
    const cfg = await saveSettings();
    showStatus('Capturing active tab DOM...');
    const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
    if (!tab?.id || !tab.url) {
      showStatus('Cannot clip this browser tab.');
      return;
    }
    const tabCheck = validateTabUrl(tab.url);
    if (!tabCheck.ok) {
      showStatus(tabCheck.reason);
      return;
    }
    const frames = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      func: () => ({
        url: window.location.href,
        title: document.title,
        html: document.documentElement?.outerHTML || '',
      }),
    });
    const [frame] = Array.isArray(frames) ? frames : [];
    const result = frame?.result;
    if (!result) {
      showStatus('Cannot clip this browser tab (no page content captured).');
      return;
    }
    const capturedCheck = validateTabUrl(result.url);
    if (!capturedCheck.ok) {
      showStatus(capturedCheck.reason);
      return;
    }

    const headers = { 'content-type': 'application/json', 'x-edgefetch-clipper': '1' };
    if (cfg.callerToken) {
      headers.authorization = `Bearer ${cfg.callerToken}`;
    }

    const res = await fetch(`${cfg.hubUrl}/v1/ingest-tab`, {
      method: 'POST',
      headers,
      redirect: 'error',
      credentials: 'omit',
      signal: AbortSignal.timeout(15000),
      body: JSON.stringify({
        url: result.url,
        title: result.title,
        html: result.html,
        collectionId: cfg.collectionId,
      }),
    });
    const rawText = await res.text();
    let out = {};
    try {
      out = rawText ? JSON.parse(rawText) : {};
    } catch {
      out = { ok: false, error: rawText.slice(0, 200) || `http_${res.status}` };
    }
    if (!res.ok || !out.ok) {
      showStatus(`Error (${res.status}): ${out.error || out.message || 'failed'}`);
      return;
    }
    const capacityBanner =
      out.warning === 'capacity_reached'
        ? 'Warning: collection capacity reached — some clips may not be stored.\n\n'
        : '';
    showStatus(
      capacityBanner +
        `Clipped "${out.title}" -> collection "${out.collectionId}" (${out.indexedChunks} FTS5 chunks)!\n\n` +
        (out.markdown || '').slice(0, 600),
    );
  } catch (err) {
    if (err?.name === 'TimeoutError' || err?.name === 'AbortError') {
      showStatus('Clip failed: request to EdgeFetch Hub timed out after 15s.');
      return;
    }
    showStatus(`Clip failed: ${err.message}`);
  }
});

loadSettings();
