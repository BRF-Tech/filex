/* eslint-disable no-undef */
//
// nav-sw.js — how the service worker answers a page being opened.
//
// The network first, the kept copy only when the server cannot be reached.
// The generated worker (web/pwa.config.ts) would answer from its precache
// first: after an update that is the page of the version BEFORE, and a reload
// brought the same one back until every tab of filex had been closed.
//
// ⚠ It has to run before the generated worker's own `fetch` listener, whose
// precache route answers `/admin/` with the kept index.html: `importScripts`
// comes first in the generated file, and `stopImmediatePropagation` keeps the
// second listener from answering again. Everything that is not a page (the
// hashed scripts and styles, whose address changes with their content) is
// still the precache's.
//
// Served verbatim from web/public, never compiled: no build steps, nothing
// newer than the browsers filex supports.

(function () {
  // A connection that is up but answers nothing must not hold the page: after
  // this long the kept copy is shown, when there is one.
  var PATIENCE_MS = 5000;

  // Answers a proxy gives while the server behind it is away (52x and 530 are
  // Cloudflare's). filex itself never answers a page of the app with these.
  function serverAway(status) {
    return (status >= 502 && status <= 504) || (status >= 520 && status <= 530);
  }

  // The page as it was installed with this worker. The precache keeps it under
  // `index.html?__WB_REVISION__=…`, beside this worker's own address.
  function keptPage() {
    return caches.match(new URL('index.html', self.location.href).href, { ignoreSearch: true, ignoreVary: true });
  }

  function openPage(request) {
    if (request.method !== 'GET') return fetch(request);
    return new Promise(function (resolve, reject) {
      var timer = setTimeout(function () {
        keptPage().then(function (kept) {
          if (kept) resolve(kept);
        }, function () {});
      }, PATIENCE_MS);
      function orKept(otherwise) {
        clearTimeout(timer);
        keptPage().then(
          function (kept) {
            if (kept) resolve(kept);
            else otherwise();
          },
          otherwise,
        );
      }
      fetch(request).then(
        function (res) {
          if (serverAway(res.status)) {
            orKept(function () {
              resolve(res);
            });
            return;
          }
          clearTimeout(timer);
          resolve(res);
        },
        function (err) {
          orKept(function () {
            reject(err);
          });
        },
      );
    });
  }

  // A new worker waits, as service workers do, until every page of the one
  // before is closed: an open page keeps the kept files it was built with, and
  // since pages come from the network, waiting keeps nobody on an old version.
  //
  // ⚠ Except behind a worker from before this file, which answers every page
  // from its own cache: there a reload brings the old filex back for as long
  // as the new worker waits. This cache is how the next one tells them apart.
  var MARK = 'filex-nav-network-first';
  self.addEventListener('install', function (event) {
    event.waitUntil(
      caches.has(MARK).then(function (marked) {
        return marked ? undefined : self.skipWaiting();
      }),
    );
  });
  self.addEventListener('activate', function (event) {
    event.waitUntil(caches.open(MARK));
  });

  self.addEventListener('fetch', function (event) {
    if (event.request.mode !== 'navigate') return;
    event.stopImmediatePropagation();
    event.respondWith(openPage(event.request));
  });
})();
