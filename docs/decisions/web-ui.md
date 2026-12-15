# Web UI decisions

Decisions behind the [UI structure](../spec/ui-structure.md): what was chosen, and why.

## Product switcher dropdown with section preservation

This supersedes an earlier decision to switch products via the dashboard only. That decision rested on two premises that did not hold: that a dropdown means loading the product list into every page, and that switching is a low-frequency action. The panel is fetched lazily over htmx on first open (`GET /products/switcher`), so ordinary page renders cost nothing; and for a QC/Jira replacement, someone covering several products switches many times a day.

The switcher **preserves the current section**: from `/products/A/defects`, picking product B lands on `/products/B/defects`, not B's overview. This is the capability the dashboard route cannot offer, and it is what justifies the dropdown. `patterns.SwitchTargetURL` resolves the layout's `ActiveSection` against the target product:

- 11 sections map straight onto `/products/{id}/<section>`
- Detail and form pages set the same `ActiveSection` as their list page, so they degrade to the list — the entity id is meaningless in another product
- `overview`, non-product sections (`dashboard`, `admin-*`) and unrecognised input fall back to the target's overview
- `board`/`sprints` resolve against the **target's** workflow mode, so the two map onto each other: a scrum target lands on `/sprints`, a kanban target on `/board`
- Query parameters are dropped, so `/milestones?view=timeline` resets to the default table view

The section arrives as a query parameter, so the URL is always built from a whitelisted section name rather than from the raw input.

The dashboard remains a product selector, reachable as **All products** in the panel.

## Tabs on detail pages (not separate routes)

Entity detail pages use in-page tabs loaded via htmx (`hx-get` to tab content endpoint, `hx-target` to tab panel). This means:

- Related data is one click away without full page navigation
- The URL updates to reflect the active tab (e.g. `?tab=comments`) for bookmarking
- Tab content loads lazily, keeping initial page load fast
- The sidebar active state doesn't change when switching tabs

Where the page content is narrower than 40rem, the tab bar becomes an accordion (UR-163). Both are rendered by `ui.Tabs` around one set of panels, and a container query shows one or the other. It queries the content's width rather than the viewport's, because the sidebar takes 16rem of it from the `md` breakpoint on.

## Board views as alternate routes (not tab)

The backlog and defects have both table views (`/requirements`, `/tasks`, `/defects`) and board views (`/board` for the whole backlog in kanban mode, `/defects/board`). These are separate routes rather than tabs because:

- They represent fundamentally different interaction patterns
- The sidebar link can indicate which view is active
- Users can bookmark their preferred view

## List state lives in the URL, on the list's own route

Sortable, filterable tables (UC-72..UC-78) keep their whole state in one canonical
parameter set: `sort`, `dir`, `q`, the facet names, and `page`. The rules are:

- Changing the sort or a filter resets to page 1 — the row that was 51st under
  the old order has nothing to do with the row that is 51st under the new one.
- A column header cycles ascending → descending → unsorted. The third step is
  what makes the default order reachable again; a two-state toggle leaves a
  table permanently sorted once it has been sorted at all. Clicking a different
  column always starts it ascending.
- Clearing the sort clears only the sort. A single control clears the search and
  every facet in one step while leaving the sort order alone, since re-sorting
  is not what the user is undoing.
- Changing the page preserves everything else.
- Sorting follows a column's meaning, not its stored value: severities sort by
  severity, and workflow statuses by the column order the product owner
  configured. Sort keys are resolved against a per-entity allowlist, so an
  unknown or stale key renders the default order rather than an error.
- Server-side paging needs a unique tiebreaker in the ORDER BY. Without one,
  rows that tie on the sort key have no defined order between them and paging
  can show the same row twice while never showing another.

Unlike the tab fragments, a list does **not** get a separate fragment route. Its
controls push their request URL into the address bar, so that URL has to be the
page's own; and the search box cannot precompute a page URL to push instead,
because its URL depends on what has been typed. The list route therefore serves
the full page normally and just the table fragment when `HX-Request` is set.

## Theme preference on user profile

The theme toggle in the header provides quick access for in-session switching (persisted to `localStorage`). The user profile page is where the preference is formally configured and persisted to the database, so it follows the user across devices.

## Sprint board as sprint detail

The sprint detail page defaults to the board tab (kanban view of items in that sprint). This avoids a separate top-level "Board" nav entry and makes it clear which sprint's board the user is looking at.

Because it is the default tab, the board is rendered server-side with the page; the other three
tabs load lazily over htmx like every other detail page.

## Sprint lifecycle: planned → active → completed

A sprint carries an explicit `status` rather than deriving its state from its dates. Dates say when
a sprint is *scheduled*; status says whether the team has actually started it, and real sprints slip.
Owners move a sprint with the **Start Sprint** / **Close Sprint** actions on the detail page.

**At most one sprint per product may be active**, mirroring the single-active-campaign rule
(FR-95). Starting a second one fails and names the sprint already running. The dashboard's
"current sprint" prefers the active sprint and only falls back to the date range when none is started.

## One board implementation, three surfaces

The product board, the defects board and the sprint board tab all render `patterns.BoardSurface`
over `templates.BoardSurfaceProps`, built by `buildBoardSurface` in `internal/controller/board_view.go`.
They differ only in what they load: everything, defects only, or the items assigned to one sprint.

Card moves always PATCH the product-level `/products/{id}/board/…/status` endpoints, whichever
board they came from — a status change is the same operation regardless of the surface. The sprint
planning lists reuse the same drag machinery with `data-move-field="sprint_id"`, so `board.js`
stays one implementation.

## Live updates are hints, not data (FR-178)

Open boards follow changes made elsewhere. The audit trail already records every change of a product in
the transaction that makes it, so `auditStore.Create` is the one place that raises a signal; a service
that writes its audit entry needs nothing else. The signal goes to `live.Hub` after the commit and, on
PostgreSQL, to other server instances with `NOTIFY`, which is transactional itself. `GET
/events?product=…` passes it on to browsers as server-sent events.

A signal names the product and the kind of item, nothing more. The browser then loads the page or tab
the board came from again, and `board.js` takes over the cards. This keeps permission checks and
rendering in one place and allows signals to be merged or lost: whenever the stream (re)opens, the board
refreshes once. Anything that must not get lost has to be stored in the database.

Considered and rejected: polling, which is either slow or wasteful; WebSockets, which need a library and
offer a direction nobody uses; and sending rendered cards, which would need every viewer's permissions
on the sending side.

- There is one stream per page. Every signed-in page has it for the user's notifications, see below; a
  page with a board names its product, and the stream covers that too.
- The stream checks the session and the product access again before every event and every 25 seconds.
- A refresh waits while a card is held or its move is being saved. It replaces the columns inside the
  scroll boxes, so scroll positions and the selected tab stay.
- `live.js` closes the stream while the page is hidden: over HTTP/1.1 a browser has only six connections
  per server.

## Notifications are stored with the change (FR-125)

A notification must not get lost, so unlike a live signal it is a row, written in the transaction that
makes the change. Services call `notifier.notify` next to their audit entry. Only the signal that a user's
notifications changed goes over the live stream; the number on the bell and the toasts are then fetched
from `/notifications/unread`.

- Who is notified is decided when it happens, what a user may see when they look: listing applies the
  product membership, the 2FA requirement and the limits of a token.
- A bulk operation changes every item in a transaction of its own. The first one that commits creates the
  recipient's notification, the others add their item to it. If the server stops in between, the
  notification covers exactly the items that were changed. It is announced once, at the end.
- Items are named when the list is shown, not when the notification is written, so a renamed item appears
  under its current title. The name of the new status is stored, as it says what happened.
- Users can switch kinds off (FR-126). Only what is off is stored, so a new kind starts switched on for
  everyone. It is applied when notifying, not when listing: switching a kind back on does not bring back
  what happened in between.
- Opening a notification is a `GET` that marks it as read. This keeps it an ordinary link, which can be
  opened in a new tab.
- The newest notification a browser tab knows is kept in its `sessionStorage`. What arrives between two
  pages, or while the tab is hidden, gets its toast afterwards.

## Sprint planning requires owner role

Assigning an item to a sprint is a full requirement update, which the service layer restricts to
owners (developers may only change the status of activated items, FR-116). The Planning tab therefore gates
drag on owner-or-admin, unlike the board, which developers can also use.

## Settings pages use auto-save (UC-65)

Product settings (statuses, environments, pyramid levels), admin instance settings and the notification settings in the profile use auto-save on change. Entity create/edit forms use explicit submit buttons. This distinction is reflected in the form patterns used on each page.
