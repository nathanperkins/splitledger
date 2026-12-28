/* SplitLedger PWA Service Worker: Web Push delivery + Web Share Target handoff (no HTML/API caching). */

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

self.addEventListener('install', (event) => {
  event.waitUntil(self.skipWaiting());
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.map((key) => caches.delete(key))))
      .then(() => self.clients.claim()),
  );
});

self.addEventListener('fetch', (event) => {
  if (event.request.method !== 'POST') {
    return;
  }
  let url;
  try {
    url = new URL(event.request.url);
  } catch {
    return;
  }
  if (url.origin !== self.location.origin || url.pathname !== '/share-receipt') {
    return;
  }
  event.respondWith(handleShareReceiptPost(event.request));
});

self.addEventListener('push', (event) => {
  let payload = {
    title: 'SplitLedger',
    body: 'New activity in your group.',
    url: '/',
    tag: 'splitledger-update',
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
      }
    } catch {
      const text = event.data.text();
      if (text && text.trim()) {
        payload.body = text.trim();
      }
    }
  }

  event.waitUntil(
    self.registration.showNotification(payload.title, {
      body: payload.body,
      icon: '/icon-192.png',
      badge: '/badge-96.png',
      tag: payload.tag,
      data: { url: safeRelativeUrl(payload.url) },
    }),
  );
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const targetPath = safeRelativeUrl(event.notification.data && event.notification.data.url);
  const targetUrl = new URL(targetPath, self.location.origin).href;

  event.waitUntil(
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
  );
});
