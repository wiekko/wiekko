// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

// Keeps a live event stream open while the page shows something that follows
// changes made elsewhere (FR-178), marked with data-live-product.
//
// Every signal becomes a "wiekko:live" event on document, with
// detail = {types: [...], resync: bool}. resync means anything may have
// changed: the stream does not replay what happened while it was closed, so
// each (re)connect counts as one. Without a working stream no event is ever
// sent and the page simply stays as it was loaded.
(function () {
  "use strict";

  if (typeof EventSource === "undefined") return;

  var RETRY_MIN_MS = 5000;
  var RETRY_MAX_MS = 60000;

  var source = null;
  var retryTimer = null;
  var retryDelay = RETRY_MIN_MS;
  var ended = false;

  function announce(detail) {
    document.dispatchEvent(new CustomEvent("wiekko:live", { detail: detail }));
  }

  function close() {
    window.clearTimeout(retryTimer);
    retryTimer = null;
    if (source) source.close();
    source = null;
  }

  function open() {
    if (source || retryTimer || ended || document.hidden) return;
    var el = document.querySelector("[data-live-product]");
    if (!el) return;

    var es = new EventSource("/products/" + encodeURIComponent(el.dataset.liveProduct) + "/events");
    source = es;
    es.onopen = function () {
      retryDelay = RETRY_MIN_MS;
      announce({ types: [], resync: true });
    };
    es.addEventListener("change", function (evt) {
      announce(JSON.parse(evt.data));
    });
    // Signed out or no longer a member: stop for good.
    es.addEventListener("end", function () {
      ended = true;
      close();
    });
    es.onerror = function () {
      // The browser reconnects a dropped stream by itself, but gives up when
      // it gets an error response, such as a proxy's 502 during a restart.
      if (source !== es || es.readyState !== EventSource.CLOSED) return;
      close();
      retryTimer = window.setTimeout(function () {
        retryTimer = null;
        open();
      }, retryDelay);
      retryDelay = Math.min(retryDelay * 2, RETRY_MAX_MS);
    };
  }

  // A page nobody sees needs no stream, and over HTTP/1.1 a browser allows
  // only six connections per server: more background tabs than that would
  // block the site. Coming back reconnects, and so refreshes.
  document.addEventListener("visibilitychange", function () {
    if (document.hidden) {
      close();
    } else {
      open();
    }
  });
  window.addEventListener("pagehide", close);
  window.addEventListener("pageshow", open);

  // A board may also arrive later, in a lazily loaded tab.
  document.body.addEventListener("htmx:afterSwap", open);
  open();
})();
