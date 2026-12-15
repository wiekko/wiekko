// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

// Keeps the number on the bell up to date and shows toasts for notifications
// that arrive while the page is open (FR-125).
//
// live.js says when something changed; what changed is fetched from
// /notifications/unread. The ID of the newest notification seen so far is kept
// for the browser tab, so that one arriving between two pages still gets its
// toast on the next. Failures stay silent: the next signal or page tries again.
(function () {
  "use strict";

  var LATEST_KEY = "wiekko-notifications-latest";

  var bell = document.getElementById("notification-bell");
  if (!bell) return;
  var trigger = bell.querySelector("[data-notification-trigger]");
  var badge = bell.querySelector("[data-notification-count]");
  var panel = document.getElementById("notification-panel");

  // One request at a time, or two could both show the same toast.
  var loading = false;
  var again = false;

  function refresh() {
    if (loading) {
      again = true;
      return;
    }
    loading = true;
    var latest = window.sessionStorage.getItem(LATEST_KEY);
    var url = "/notifications/unread" + (latest === null ? "" : "?after=" + encodeURIComponent(latest));
    fetch(url, { credentials: "same-origin", redirect: "error" })
      .then(function (resp) {
        // An ID the server does not accept must not block the bell for good.
        if (resp.status === 404) window.sessionStorage.removeItem(LATEST_KEY);
        return resp.ok ? resp.text() : "";
      })
      .then(apply)
      .catch(function () {})
      .then(function () {
        loading = false;
        if (again) {
          again = false;
          refresh();
        }
      });
  }

  function apply(html) {
    var tpl = document.createElement("template");
    tpl.innerHTML = html;
    var update = tpl.content.querySelector("[data-notification-update]");
    if (!update) return;

    window.sessionStorage.setItem(LATEST_KEY, update.dataset.latest);
    var unread = parseInt(update.dataset.unread, 10) || 0;
    badge.textContent = unread > 99 ? "99+" : String(unread);
    badge.hidden = unread === 0;
    trigger.setAttribute("aria-label", unread ? "Notifications, " + unread + " unread" : "Notifications");

    var container = document.getElementById("toast-container");
    update.querySelectorAll("[data-notification-toast]").forEach(function (toast) {
      toast.addEventListener("animationend", function () {
        toast.remove();
      });
      container.append(toast);
    });
  }

  document.addEventListener("wiekko:live", function (evt) {
    if (evt.detail.resync || evt.detail.types.indexOf("notification") >= 0) refresh();
  });

  // Marking as read replaces the button that has the focus. The panel is shown
  // only while the focus is inside, so it takes it over.
  document.body.addEventListener("htmx:beforeSwap", function (evt) {
    if (evt.detail.target === panel && panel.contains(document.activeElement)) panel.focus();
  });
  document.body.addEventListener("htmx:afterRequest", function (evt) {
    var path = evt.detail.pathInfo && evt.detail.pathInfo.requestPath;
    if (evt.detail.successful && path && path.indexOf("/notifications") === 0) refresh();
  });

  bell.addEventListener("keydown", function (evt) {
    if (evt.key === "Escape" && document.activeElement) document.activeElement.blur();
  });

  refresh();
})();
