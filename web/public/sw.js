/* SplitLedger PWA Service Worker: Web Push delivery only (no HTML/API caching). */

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
