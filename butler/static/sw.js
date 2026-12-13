'use strict';

// The service worker makes the page installable and shows a "not at home"
// page when butler can't be reached. It never caches the call page or the
// API: the call page must always be the live one.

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
