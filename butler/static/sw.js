'use strict';

// The service worker makes the page installable, shows doorbell alerts that
// butler pushes, and shows a "not at home" page when butler can't be
// reached. It never caches the call page or the API: the call page must
// always be the live one.

const CACHE = 'butler-v1'; // bump when the offline files change
const OFFLINE = ['/offline.html', '/style.css', '/icon-192.png'];

self.addEventListener('install', (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(OFFLINE)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', (e) => {
  e.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  );
});

// Always the network first; the cache only when butler can't be reached.
self.addEventListener('fetch', (e) => {
  const path = new URL(e.request.url).pathname;
  if (e.request.mode === 'navigate') {
    e.respondWith(fetch(e.request).catch(() => caches.match('/offline.html')));
  } else if (OFFLINE.includes(path)) {
    e.respondWith(fetch(e.request).catch(() => caches.match(path)));
  }
});

// butler decides what each alert says; this only shows it. Every push must
// show a notification, or Chrome shows its own "site updated" one.
self.addEventListener('push', (e) => {
  let m = {};
  try {
    m = e.data.json();
  } catch (err) {
    m = { title: 'Butler', body: 'Doorbell alert' };
  }
  e.waitUntil(self.registration.showNotification(m.title || 'Butler', {
    body: m.body || '',
    tag: m.tag || 'door',
    renotify: Boolean(m.renotify),
    silent: Boolean(m.silent),
    icon: '/icon-192.png',
    badge: '/badge-96.png',
    timestamp: m.time || Date.now(),
    data: { url: '/' },
  }));
});

// A tap opens the app, or brings an open one to the front.
self.addEventListener('notificationclick', (e) => {
  e.notification.close();
  e.waitUntil((async () => {
    const open = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    const page = open.find((c) => new URL(c.url).origin === self.location.origin);
    if (page) return page.focus();
    return self.clients.openWindow(e.notification.data?.url || '/');
  })());
});
