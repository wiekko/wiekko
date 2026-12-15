// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

// Keeps a live event stream open on every signed-in page, recognized by the
// bell in its header, for the user's notifications (FR-125). While the page
// shows something that follows the changes of a product (FR-178), marked with
// data-live-product, the same stream covers those.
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
  var current = ""; // product the stream covers
  var denied = {}; // products the user cannot see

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
    if (ended || document.hidden) return;
    var el = document.querySelector("[data-live-product]");
    if (!el && !document.getElementById("notification-bell")) return;
    var product = el ? el.dataset.liveProduct : "";
    if (denied[product]) product = "";
    if (source || retryTimer) {
      // Only a product the stream does not cover yet is worth a new one.
      if (!product || product === current) return;
      close();
    }

    current = product;
    var es = new EventSource("/events" + (product ? "?product=" + encodeURIComponent(product) : ""));
    source = es;
    es.onopen = function () {
      retryDelay = RETRY_MIN_MS;
      announce({ types: [], resync: true });
    };
    es.addEventListener("change", function (evt) {
      announce(JSON.parse(evt.data));
    });
    // Not a member (any more): go on with the notifications alone.
    es.addEventListener("denied", function () {
      denied[product] = true;
      close();
      open();
    });
    // Signed out: stop for good.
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
