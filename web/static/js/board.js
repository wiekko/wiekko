// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

(function () {
  "use strict";

  // While a card is held or its move is being saved, the board must not be
  // replaced under it (see refresh).
  var holding = false;
  var saving = 0;

  // updateCount sets a column's counter (the [data-board-count] in its header,
  // a sibling of the drop target) to the number of cards it holds.
  function updateCount(col) {
    var counter = col.parentElement && col.parentElement.querySelector("[data-board-count]");
    if (counter) counter.textContent = col.querySelectorAll("[data-entity-type]").length;
  }

  function initColumn(col) {
    if (col.dataset.sortableInit === "1") return;
    col.dataset.sortableInit = "1";
    new Sortable(col, {
      group: col.dataset.group,
      // Cards without a move URL are read-only for this viewer (for example
      // not activated for work, FR-116), so they cannot be picked up.
      draggable: "[data-move-url]",
      animation: 150,
      ghostClass: "opacity-40",
      dragClass: "shadow-lg",
      onChoose: function () {
        holding = true;
      },
      onUnchoose: function () {
        holding = false;
      },
      onEnd: function (evt) {
        holding = false;
        var card = evt.item;
        var from = evt.from;
        var to = evt.to;
        if (from === to) return;
        // The counters were rendered with the page; recount both columns at
        // once (DF-5). A failed move reloads the page, which recounts anyway.
        updateCount(from);
        updateCount(to);

        var entity = card.dataset.entityType;
        var url = card.dataset.moveUrl;
        // The drop target names the field it moves and the value per entity
        // type, so status boards and the sprint planning lists share this code.
        var field = to.dataset.moveField || "status_id";
        var value = entity === "defect" ? to.dataset.defMoveValue : to.dataset.reqMoveValue;
        // An empty value is meaningful (it clears the sprint), so only a
        // missing attribute counts as "this column can't take the card".
        if (!url || value === undefined) {
          window.location.reload();
          return;
        }

        // The status endpoints name the entity type in their URL, but the
        // sprint endpoint is one URL for all three types, so send it along.
        var values = { entity_type: entity };
        values[field] = value;

        // The cards no longer match what the server last sent.
        forgetRefreshes();
        saving++;
        card.classList.add("opacity-60");
        htmx.ajax("PATCH", url, {
          values: values,
          swap: "none",
          source: card,
        }).finally(function () {
          saving--;
          // Also undoes a move the server refused.
          scheduleRefresh();
        }).then(function () {
          card.classList.remove("opacity-60");
          card.dataset[field === "status_id" ? "statusId" : "sprintId"] = value;
        }).catch(function () {
          window.location.reload();
        });
      },
    });
  }

  function initBoard(root) {
    root.querySelectorAll("[data-board-column]").forEach(initColumn);
  }

  // --- Changes made elsewhere (FR-178) ---

  // The kinds of items that show on a board.
  var BOARD_TYPES = ["requirement", "task", "defect", "status", "category", "sprint", "product"];
  // Changes often come in bursts, e.g. from a bulk operation.
  var REFRESH_DELAY_MS = 400;

  var refreshTimer = null;
  var refreshing = false;
  var refreshAgain = false;
  var lastHTML = new Map(); // surface URL -> what the last refresh rendered

  function forgetRefreshes() {
    lastHTML.clear();
  }

  function scheduleRefresh() {
    if (refreshing) {
      refreshAgain = true;
      return;
    }
    if (refreshTimer) return;
    refreshTimer = window.setTimeout(function () {
      refreshTimer = null;
      if (holding || saving > 0) {
        scheduleRefresh();
        return;
      }
      refreshing = true;
      var surfaces = Array.from(document.querySelectorAll("[data-live-url]"));
      Promise.all(surfaces.map(refresh)).finally(function () {
        refreshing = false;
        if (refreshAgain) {
          refreshAgain = false;
          scheduleRefresh();
        }
      });
    }, REFRESH_DELAY_MS);
  }

  // refresh loads the page or tab a surface came from again and takes over
  // its cards. It uses fetch rather than htmx so that a failure (the server
  // restarting, the session expired) stays silent and leaves the board alone.
  function refresh(surface) {
    var url = surface.dataset.liveUrl;
    return fetch(url, { credentials: "same-origin" })
      .then(function (resp) {
        return resp.ok && !resp.redirected ? resp.text() : "";
      })
      .then(function (html) {
        if (!html) return;
        // A card was picked up or moved while this was loading, so the answer
        // may be older than the board.
        if (holding || saving > 0) {
          refreshAgain = true;
          return;
        }
        var doc = new DOMParser().parseFromString(html, "text/html");
        var fresh = doc.querySelector('[data-live-url="' + CSS.escape(url) + '"]');
        if (!fresh || !surface.isConnected) return;
        if (lastHTML.get(url) === fresh.innerHTML) return;
        lastHTML.set(url, fresh.innerHTML);
        replaceCards(surface, fresh);
      })
      .catch(function () {});
  }

  // replaceCards fills the scroll boxes of a surface with the fresh columns.
  // The boxes themselves and the tabs of a split board stay, and with them
  // the scroll positions and the selected tab.
  function replaceCards(surface, fresh) {
    var boards = surface.querySelectorAll("[data-board]");
    var freshBoards = fresh.querySelectorAll("[data-board]");
    if (boards.length !== freshBoards.length) {
      // The statuses were split or merged: this is a different page now.
      window.location.reload();
      return;
    }

    var focused = surface.contains(document.activeElement) ? document.activeElement.getAttribute("href") : null;

    boards.forEach(function (board, i) {
      board.querySelectorAll("[data-board-column]").forEach(function (col) {
        var sortable = typeof Sortable !== "undefined" && Sortable.get(col);
        if (sortable) sortable.destroy();
      });
      var left = board.scrollLeft;
      var top = board.scrollTop;
      board.replaceChildren.apply(board, Array.from(freshBoards[i].childNodes));
      board.scrollLeft = left;
      board.scrollTop = top;
    });

    var stranded = surface.querySelector("[data-board-stranded]");
    if (stranded) stranded.remove();
    var freshStranded = fresh.querySelector("[data-board-stranded]");
    if (freshStranded) surface.appendChild(freshStranded);

    if (focused) {
      var card = surface.querySelector('a[href="' + CSS.escape(focused) + '"]');
      if (card) card.focus({ preventScroll: true });
    }
    boot();
  }

  document.addEventListener("wiekko:live", function (evt) {
    var relevant = evt.detail.resync || evt.detail.types.some(function (t) {
      return BOARD_TYPES.indexOf(t) >= 0;
    });
    if (relevant && document.querySelector("[data-live-url]")) scheduleRefresh();
  });

  function boot() {
    if (typeof Sortable === "undefined") return;
    document.querySelectorAll("[data-board]").forEach(initBoard);
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot);
  } else {
    boot();
  }

  // Board surfaces also arrive via htmx (the sprint detail loads its tabs
  // lazily), so re-run after every swap. initColumn is idempotent.
  document.body.addEventListener("htmx:afterSwap", boot);
})();
