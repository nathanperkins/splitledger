/* SplitLedger PWA Service Worker: Web Push delivery + Web Share Target handoff + static app-shell offline cache (no API/auth caching). */

const SHELL_CACHE = 'splitledger-shell-v1';
const SHELL_PRECACHE_URLS = [
  '/',
  '/manifest.webmanifest',
  '/icon.svg',
  '/icon-192.png',
  '/icon-512.png',
  '/icon-512-maskable.png',
  '/apple-touch-icon.png',
  '/badge-96.png',
];
const STATIC_ASSET_SET = new Set(SHELL_PRECACHE_URLS);

const SHARE_DB_NAME = 'splitledger-share-intake';
const SHARE_STORE_NAME = 'shares';
const SHARE_MAX_FILES = 10;
const SHARE_MAX_TOTAL_BYTES = 14 * 1024 * 1024;
const SHARE_MAX_STORE_BYTES = 28 * 1024 * 1024;
const SHARE_MAX_AGE_MS = 15 * 60 * 1000;
const SUPPORTED_RECEIPT_TYPES = new Set([
  'image/jpeg',
  'image/png',
  'image/webp',
  'application/pdf',
]);
const SUPPORTED_RECEIPT_EXT_RE = /\.(jpe?g|png|webp|pdf)$/i;

function isNonCacheablePath(pathname) {
  return (
    pathname.startsWith('/api/') ||
    pathname === '/api' ||
    pathname.startsWith('/oauth/') ||
    pathname === '/oauth' ||
    pathname === '/mcp' ||
    pathname.startsWith('/mcp/') ||
    pathname === '/share-receipt' ||
    pathname.startsWith('/share-receipt/') ||
    pathname.startsWith('/.well-known/')
  );
}

function isSupportedReceiptFile(file) {
  const type = typeof file.type === 'string' ? file.type.trim().toLowerCase() : '';
  if (SUPPORTED_RECEIPT_TYPES.has(type)) {
    return true;
  }
  if (!type || type === 'application/octet-stream') {
    const name = typeof file.name === 'string' ? file.name.trim() : '';
    return SUPPORTED_RECEIPT_EXT_RE.test(name);
  }
  return false;
}

function recordSizeBytes(val) {
  if (val && typeof val.sizeBytes === 'number' && val.sizeBytes >= 0) {
    return val.sizeBytes;
  }
  if (val && Array.isArray(val.files)) {
    return val.files.reduce((sum, f) => sum + ((f && typeof f.size === 'number' ? f.size : 0) || 0), 0);
  }
  return 0;
}

function openShareDB() {
  return new Promise((resolve, reject) => {
    const req = indexedDB.open(SHARE_DB_NAME, 1);
    req.onupgradeneeded = () => {
      const db = req.result;
      if (!db.objectStoreNames.contains(SHARE_STORE_NAME)) {
        db.createObjectStore(SHARE_STORE_NAME, { keyPath: 'id' });
      }
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

function makeShareId() {
  if (self.crypto && typeof self.crypto.randomUUID === 'function') {
    return self.crypto.randomUUID();
  }
  return `${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

async function storeSharedFiles(files, totalBytes) {
  const db = await openShareDB();
  try {
    const id = makeShareId();
    const now = Date.now();
    await new Promise((resolve, reject) => {
      const tx = db.transaction(SHARE_STORE_NAME, 'readwrite');
      const store = tx.objectStore(SHARE_STORE_NAME);
      const unexpired = [];
      const cursorReq = store.openCursor();
      cursorReq.onsuccess = () => {
        const cursor = cursorReq.result;
        if (cursor) {
          const val = cursor.value;
          if (!val || typeof val.createdAt !== 'number' || now - val.createdAt > SHARE_MAX_AGE_MS) {
            cursor.delete();
          } else {
            unexpired.push({ key: cursor.key, createdAt: val.createdAt, sizeBytes: recordSizeBytes(val) });
          }
          cursor.continue();
          return;
        }
        // Evict oldest unexpired records so total stored bytes stay within SHARE_MAX_STORE_BYTES.
        unexpired.sort((a, b) => a.createdAt - b.createdAt);
        let cumulative = unexpired.reduce((sum, rec) => sum + rec.sizeBytes, 0);
        for (const rec of unexpired) {
          if (cumulative + totalBytes <= SHARE_MAX_STORE_BYTES) {
            break;
          }
          store.delete(rec.key);
          cumulative -= rec.sizeBytes;
        }
        store.put({ id, createdAt: now, sizeBytes: totalBytes, files });
      };
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
      tx.onabort = () => reject(tx.error || new Error('IndexedDB transaction aborted'));
    });
    return id;
  } finally {
    db.close();
  }
}

async function handleShareReceiptPost(request) {
  try {
    const formData = await request.formData();
    const rawFiles = formData.getAll('files');
    const files = [];
    for (const entry of rawFiles) {
      if (entry && typeof entry !== 'string' && typeof entry.size === 'number' && entry.size > 0) {
        files.push(entry);
      }
    }
    if (files.length === 0) {
      for (const [, entry] of formData.entries()) {
        if (entry && typeof entry !== 'string' && typeof entry.size === 'number' && entry.size > 0) {
          files.push(entry);
        }
      }
    }
    if (files.length === 0) {
      return Response.redirect('/?share_error=empty', 303);
    }
    if (files.length > SHARE_MAX_FILES) {
      return Response.redirect('/?share_error=too_many', 303);
    }
    if (files.some((f) => !isSupportedReceiptFile(f))) {
      return Response.redirect('/?share_error=unsupported', 303);
    }
    const totalBytes = files.reduce((sum, f) => sum + (f.size || 0), 0);
    if (totalBytes > SHARE_MAX_TOTAL_BYTES) {
      return Response.redirect('/?share_error=too_large', 303);
    }
    const id = await storeSharedFiles(files, totalBytes);
    return Response.redirect(`/?share_id=${encodeURIComponent(id)}`, 303);
  } catch {
    return Response.redirect('/?share_error=failed', 303);
  }
}

function safeRelativeUrl(raw) {
  if (typeof raw !== 'string') {
    return '/';
  }
  const trimmed = raw.trim();
  if (
    !trimmed ||
    !trimmed.startsWith('/') ||
    trimmed.startsWith('//') ||
    trimmed.includes('\\')
  ) {
    return '/';
  }
  try {
    const parsed = new URL(trimmed, self.location.origin);
    if (parsed.origin !== self.location.origin) {
      return '/';
    }
    return parsed.pathname + parsed.search + parsed.hash;
  } catch {
    return '/';
  }
}

async function networkFirstShell(request, fallbackKey) {
  try {
    const response = await fetch(request);
    if (response && response.ok && response.type === 'basic' && request.cache !== 'no-store') {
      const cache = await caches.open(SHELL_CACHE);
      await cache.put(fallbackKey, response.clone());
    }
    return response;
  } catch {
    const cache = await caches.open(SHELL_CACHE);
    const cached = await cache.match(fallbackKey);
    if (cached) {
      return cached;
    }
    return new Response('Offline — please reconnect to load SplitLedger.', {
      status: 503,
      headers: { 'Content-Type': 'text/plain; charset=utf-8' },
    });
  }
}

async function cacheFirstAsset(request) {
  const cache = await caches.open(SHELL_CACHE);
  const cached = await cache.match(request);
  if (cached) {
    return cached;
  }
  const response = await fetch(request);
  const contentType = (response?.headers.get('content-type') || '').toLowerCase();
  if (response && response.ok && response.type === 'basic' && !contentType.startsWith('text/html')) {
    await cache.put(request, response.clone());
  }
  return response;
}

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches
      .open(SHELL_CACHE)
      .then((cache) =>
        Promise.allSettled(
          SHELL_PRECACHE_URLS.map((url) =>
            cache.add(new Request(url, { cache: 'reload' })),
          ),
        ),
      )
      .then(() => {
        if (!self.registration.active) {
          return self.skipWaiting();
        }
        return undefined;
      }),
  );
});

self.addEventListener('message', (event) => {
  if (event.origin && event.origin !== self.location.origin) {
    return;
  }
  if (event.data && event.data.type === 'SKIP_WAITING') {
    event.waitUntil(self.skipWaiting());
  }
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) =>
        Promise.all(
          keys
            .filter((key) => key !== SHELL_CACHE)
            .map((key) => caches.delete(key)),
        ),
      )
      .then(() => self.clients.claim()),
  );
});

self.addEventListener('fetch', (event) => {
  let url;
  try {
    url = new URL(event.request.url);
  } catch {
    return;
  }
  if (url.origin !== self.location.origin) {
    return;
  }
  if (event.request.method === 'POST' && url.pathname === '/share-receipt') {
    event.respondWith(handleShareReceiptPost(event.request));
    return;
  }
  if (event.request.method !== 'GET' || isNonCacheablePath(url.pathname)) {
    return;
  }
  if (event.request.mode === 'navigate') {
    event.respondWith(networkFirstShell(event.request, '/'));
    return;
  }
  if (url.pathname.startsWith('/assets/')) {
    event.respondWith(cacheFirstAsset(event.request));
    return;
  }
  if (STATIC_ASSET_SET.has(url.pathname)) {
    if (event.request.cache === 'no-store') {
      return;
    }
    event.respondWith(networkFirstShell(event.request, url.pathname));
  }
});

function isValidGroupIdSegment(id) {
  if (!id || id === '.' || id === '..') {
    return false;
  }
  return !id.includes('/') && !id.includes('\\');
}

function extractGroupIdFromUrl(rawUrl) {
  const safe = safeRelativeUrl(rawUrl);
  const match = /^\/groups\/([^/?#]+)/.exec(safe);
  if (!match || !match[1]) {
    return undefined;
  }
  try {
    const decoded = decodeURIComponent(match[1]).trim();
    return isValidGroupIdSegment(decoded) ? decoded : undefined;
  } catch {
    return undefined;
  }
}

function setAppBadgeSafe(count) {
  try {
    if (
      self.navigator &&
      typeof self.navigator.setAppBadge === 'function' &&
      typeof count === 'number' &&
      Number.isInteger(count) &&
      count > 0
    ) {
      return Promise.resolve(self.navigator.setAppBadge(count)).catch(() => {});
    }
  } catch {
    // Ignore Badging API errors on unsupported platforms.
  }
  return Promise.resolve();
}

function clearAppBadgeSafe() {
  try {
    if (self.navigator && typeof self.navigator.clearAppBadge === 'function') {
      return Promise.resolve(self.navigator.clearAppBadge()).catch(() => {});
    }
  } catch {
    // Ignore Badging API errors on unsupported platforms.
  }
  return Promise.resolve();
}

function parseBadgeCount(raw) {
  if (typeof raw === 'number' && Number.isSafeInteger(raw) && raw >= 0) {
    return raw;
  }
  return undefined;
}

function syncBadgeForPush(clientList, badgeCount) {
  const hasVisibleClient = clientList.some((client) => {
    try {
      return (
        new URL(client.url).origin === self.location.origin &&
        (client.focused === true || client.visibilityState === 'visible')
      );
    } catch {
      return false;
    }
  });
  if (hasVisibleClient) {
    return clearAppBadgeSafe();
  }
  if (badgeCount === undefined) {
    return Promise.resolve();
  }
  return badgeCount > 0 ? setAppBadgeSafe(badgeCount) : clearAppBadgeSafe();
}

function notifyOpenClientsForPush(clientList, message) {
  for (const client of clientList) {
    let sameOrigin = false;
    try {
      sameOrigin = new URL(client.url).origin === self.location.origin;
    } catch {
      sameOrigin = false;
    }
    if (!sameOrigin || typeof client.postMessage !== 'function') {
      continue;
    }
    try {
      client.postMessage(message);
    } catch {
      // Ignore individual client postMessage failures.
    }
  }
}

self.addEventListener('push', (event) => {
  let payload = {
    title: 'SplitLedger',
    body: 'New activity in your group.',
    url: '/',
    tag: 'splitledger-update',
    groupId: undefined,
    badgeCount: undefined,
  };
  if (event.data) {
    try {
      const parsed = event.data.json();
      if (parsed && typeof parsed === 'object') {
        if (typeof parsed.title === 'string' && parsed.title.trim()) {
          payload.title = parsed.title.trim();
        }
        if (typeof parsed.body === 'string' && parsed.body.trim()) {
          payload.body = parsed.body.trim();
        }
        payload.url = safeRelativeUrl(parsed.url);
        if (typeof parsed.tag === 'string' && parsed.tag.trim()) {
          payload.tag = parsed.tag.trim();
        }
        const explicitGroupId =
          typeof parsed.group_id === 'string' && parsed.group_id.trim()
            ? parsed.group_id.trim()
            : typeof parsed.groupId === 'string' && parsed.groupId.trim()
              ? parsed.groupId.trim()
              : undefined;
        payload.groupId =
          explicitGroupId && isValidGroupIdSegment(explicitGroupId)
            ? explicitGroupId
            : undefined;
        payload.badgeCount = parseBadgeCount(parsed.badge_count);
      }
    } catch {
      try {
        const text = event.data.text();
        if (text && text.trim()) {
          payload.body = text.trim();
        }
      } catch {
        // Leave default body when push payload cannot be read as text.
      }
    }
  }

  const safeUrl = safeRelativeUrl(payload.url);
  const groupId = payload.groupId || extractGroupIdFromUrl(safeUrl);
  const refreshMsg = {
    type: 'splitledger:push-refresh',
    url: safeUrl,
    tag: payload.tag,
    ...(groupId ? { groupId } : {}),
    ...(payload.badgeCount !== undefined ? { badgeCount: payload.badgeCount } : {}),
  };

  event.waitUntil(
    Promise.all([
      self.registration.showNotification(payload.title, {
        body: payload.body,
        icon: '/icon-192.png',
        badge: '/badge-96.png',
        tag: payload.tag,
        data: { url: safeUrl },
      }),
      self.clients
        .matchAll({ type: 'window', includeUncontrolled: true })
        .then((clientList) => {
          notifyOpenClientsForPush(clientList, refreshMsg);
          return syncBadgeForPush(clientList, payload.badgeCount);
        })
        .catch(() => {
          // Never block notification display if client enumeration fails.
        }),
    ]),
  );
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const targetPath = safeRelativeUrl(event.notification.data && event.notification.data.url);
  const targetUrl = new URL(targetPath, self.location.origin).href;

  event.waitUntil(
    Promise.all([
      clearAppBadgeSafe(),
      self.clients
        .matchAll({ type: 'window', includeUncontrolled: true })
        .then((clientList) => {
          for (const client of clientList) {
            let sameOrigin = false;
            try {
              sameOrigin = new URL(client.url).origin === self.location.origin;
            } catch {
              sameOrigin = false;
            }
            if (sameOrigin) {
              if ('navigate' in client) {
                return client
                  .navigate(targetUrl)
                  .then((navigated) => (navigated || client).focus())
                  .catch(() => self.clients.openWindow(targetUrl));
              }
              return client.focus();
            }
          }
          return self.clients.openWindow(targetUrl);
        }),
    ]),
  );
});
