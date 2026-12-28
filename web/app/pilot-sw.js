// Leave authenticated requests, including long-lived worker streams, to the
// browser. Replace older pilot registrations without touching the local UI.
self.addEventListener('install', event => event.waitUntil(self.skipWaiting()))
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()))
