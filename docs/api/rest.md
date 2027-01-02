# REST API

The REST API under `/api/v1` is the interface for the `wiekko` CLI and third-party systems. The web UI uses
its own endpoints and does not go through it.

## Authentication

Requests authenticate with a personal access token, created in the web UI under `/user/tokens`:

```
Authorization: Bearer <token>
```

Tokens are accepted only under `/api/`; the web UI's pages ignore them.

### Restricted tokens

A token can be narrowed when it is created, and never grants more than its user holds at the time of the
request:

- **Scopes.** Each scope is granted as `read` or `write`; `write` includes `read`. Without scopes, a token
  gets `write` on every product scope, but never `account` or `admin`.

  | Scope | Covers |
  |---|---|
  | `structure` | components, capabilities, milestones, sprints |
  | `backlog` | requirements, tasks, constraints |
  | `documents` | documents and their revisions |
  | `defects` | defects |
  | `tests` | test cases, campaigns and their results, test runs |
  | `discussion` | comments and attachments |
  | `settings` | product settings, members, categories, statuses, pyramid levels, runtime environments |
  | `account` | `/user/me/*`: your profile, password, two-factor setup, tokens and notifications |
  | `admin` | `/admin/*`; without it, an administrator's token has no administrator rights |

  A request needs `read` on every resource named in its path, and `write` on the first one if it changes
  data: `POST /products/{p}/capabilities/{id}/requirements` needs `structure:write` and `backlog:read`. Side
  effects belong to the request's own scope, so uploading a test run needs only `tests:write` although it
  files defects. Linking a document to a requirement or constraint needs `documents:write` and `backlog:read`, to a
  test case `documents:write` and `tests:read`. Comments and attachments also need `read` on the item they belong to. The audit trail
  needs `read` on every product scope. `GET /user/me` is open to every token. A missing scope is answered
  with `403` and the code `TOKEN_SCOPE`.
- **Role cap.** The token acts with the lower of its user's role and the cap (`developer`, `tester` or
  `viewer`).
- **Products.** The token reaches only the listed products, and `GET /products` lists only those. Such a
  token cannot create products.

`GET /api/v1/user/me` shows the restriction of the token in use as `token`.

### Tokens

`POST /api/v1/user/me/tokens` (`account:write`) creates a token:

```json
{
  "name": "CI",
  "expires_at": "2027-01-31T23:59:59Z",
  "scopes": ["tests:write"],
  "role_cap": "tester",
  "products": ["7d1c…"]
}
```

All fields but `name` are optional; leave out `products` for a token that reaches every product of its
user. A request made with a web session has to add `"password"`, the user's current password, to grant
the `account` or `admin` scope; so does `POST /api/v1/user/me/delete`. Users without a password
confirm at their [sign-in provider](#external-sign-in) instead; until they have, the answer is
`403 CONFIRMATION_REQUIRED`. The response contains the token once, as `raw_token`. A request made with a token can only create
tokens that are narrower than its own. If the instance limits the token lifetime, `expires_at` is required
and must lie within the limit. `GET /api/v1/user/me/tokens` lists the tokens with their restrictions, and
`DELETE /api/v1/user/me/tokens/{id}` revokes one.

## Identifiers

Wherever a path names a requirement, task, constraint, document or defect by ID, its identifier works as well:
`GET /api/v1/products/{p}/defects/DF-17` is the same as using the defect's ID. Identifiers are not case
sensitive. Responses carry both: `id` and `identifier`. Defect identifiers are also accepted for the
`defect_ids` of a campaign result and for the `owner_id` of comments and attachments on a defect. The
defect prefix is the product's `defect_prefix`, the document prefix (`DOC-3`) its `document_prefix`;
`PATCH /api/v1/products/{p}` changes either. The two must differ from each other and from every category
prefix of the product.

## Responses

Successful responses wrap their payload in `data`; errors carry a machine-readable `code` and a
human-readable `message`:

```json
{"data": { … }}
{"error": {"code": "…", "message": "…"}}
```

## Concurrent edits

A `PATCH` of a requirement, task, defect, constraint, component, capability, milestone, sprint,
document, test case, campaign or product accepts `if_updated_at`: the `updated_at` of the version the
change is based on. If the item has been changed since, nothing is written and the answer is
`409 CONFLICT`; read it again and reapply the change. Without `if_updated_at` the change applies to
whatever is current.

## Links and assignments

Creating a link or an assignment that already exists succeeds and changes nothing, so a request can
safely be repeated. This holds for every `POST` that links two items or assigns a user, e.g.
`…/defects/{id}/links`, `…/test-cases/{id}/requirements`, `…/test-cases/{id}/environments` and
`…/assignees`. A test case's link to a requirement carries a `link_type`, `requirement` (the default)
or `definition_of_done`: linking the pair again with a `link_type` changes it, without one keeps it.

## Endpoints

### Team, workflow and campaign scope

- `POST /api/v1/products/{p}/invitations` (owner; `settings:write`) invites someone who has no account
  yet, with `{"email": …, "role": …}`, and answers with the invitation's `url`. With
  `"delivery": "email"` (only if the server [sends mail](../admin/configuration.md#mail)), Wiekko emails
  the link to that address instead, and the answer carries neither `url` nor `raw_token`. Invitation
  emails are limited per inviter and per address (`429 TOO_MANY_ATTEMPTS`); if the email cannot be sent,
  the answer is `502 MAIL_NOT_SENT` and no invitation is left behind. `"delivery": "link"` is the
  default.
- `GET /api/v1/products/{p}/invitations` (owner; `settings:read`) lists the product's pending invitations,
  expired ones included. `POST /api/v1/products/{p}/invitations/{id}/link` (owner; `settings:write`)
  replaces the link of one: the old link stops working, the expiry starts over, and the answer carries the
  new `url`. Administrators do the same for any invitation with
  `POST /api/v1/admin/invitations/{id}/link` (`admin:write`). An invitation that was accepted gets no new
  link (`400 REQUEST_FAILED`).
- `POST /api/v1/products/{p}/statuses/split` (owner; `settings:write`) gives defects a status set of
  their own. It cannot be undone.
- `POST /api/v1/products/{p}/campaigns/{id}/test-cases` with `{"test_case_ids": […]}` and
  `DELETE /api/v1/products/{p}/campaigns/{id}/test-cases/{testCaseId}` (owner; `tests:write`) change the
  scope of a draft campaign; an active campaign's scope is locked.
- A campaign keeps its own copy of each test case in its scope. A draft campaign follows edits to the
  test case; from activation on, the copy is frozen. Campaign results carry the copy's `test_title`
  and the `environment_name` they ran in.
  - **Deleting a test case or an environment:**
    - Draft campaigns drop it.
    - Active campaigns keep the results that have a verdict and drop those still `pending` or `retest`.
    - Closed campaigns keep everything.
  - Kept results then have `test_case_id` `null`, or `environment_id` empty, but keep their title,
    environment name and history.
- `PATCH /api/v1/products/{p}/requirements/{id}` (owner) with `{"parent_id": …}` moves a requirement
  or task below another item, given by ID; `""` moves it to the top level. The checks are those of the
  web UI: the parent belongs to the same product, the move creates no cycle, and a requirement's parent
  is a requirement (tasks may hang below either). A refused move answers `400 REQUEST_FAILED`, an
  unknown parent `404 NOT_FOUND`.
- `DELETE /api/v1/products/{p}/requirements/{id}` deletes a requirement or task. With
  `?children=keep`, the default, the items below it move up one level, to its parent or to the top
  level; with `?children=delete`, they are deleted too.
- `PATCH …/requirements/{id}` and `PATCH …/defects/{id}` (owner) with `{"archived": true}` archive a
  closed item, `{"archived": false}` brings it back. A requirement or task is archived together with every
  item below it, which must all be closed. Moving an archived item to an open status unarchives it, its
  subtree and its archived ancestors. Items carry `archived` and `archived_at`.
- `GET …/requirements` and `GET …/defects` leave archived items out; `?archived=include` lists them
  too, `?archived=only` lists only them. Every other read, such as the linked items of a capability, a
  milestone or a test case, includes them.

### Transferring items to another product

`POST /api/v1/products/{p}/transfers` moves requirements, tasks and defects to another product on the same
server, as [the guide describes](../guide/backlog.md#transferring-items-to-another-product):

```json
{"target_product_id": "…", "items": ["DF-17", "FR-12"], "categories": ["FR=SR"], "dry_run": true}
```

- `items` are identifiers or IDs, of any mix of kinds. Everything below a requirement or task moves along.
- `categories` is only needed for items whose category has no counterpart in the target: `"FR=SR"` files
  those of the source category `FR` under `SR`, a plain `"SR"` all items of that kind. Categories are given by
  prefix, name or ID.
- With `dry_run`, nothing changes. The answer is the same either way: `items` with `old_identifier`,
  `new_identifier`, `status_to`, `cleared` values and `removed_links`. A dry run also lists the items that
  cannot move (`refused`) and the categories still to choose (`missing_categories`, `target_categories`);
  without it, either one fails the whole request and nothing is transferred.
- A defect needs the owner role here and the tester role in the target, and the `defects:write` scope;
  requirements and tasks need the owner role in both and `backlog:write`. A token limited to certain products
  has to include both.

Afterwards, a `GET` below the item's old path, by identifier or ID, answers `307` with the same path in the new
product. Writes do not follow: they answer `404` with the code `MOVED`, the old `identifier`, and in `moved_to`
the `product_id`, `product_name`, `id` and `identifier` of the item now. Without access to the new product, every
request answers `404 MOVED` without `moved_to`.

Campaign results carry `defect_identifiers` next to `defect_ids`. For a transferred defect this is the
identifier it had in the campaign's product.

### Moving a product to another server

[Moving a product](../admin/moving-products.md) takes two requests, one to each server.

`GET /api/v1/products/{p}/export` returns the complete product as a zip file (`application/zip`). It needs
the owner role, and a restricted token needs read access to everything in the product. The format is
internal: only a server of the same version can read it.

`POST /api/v1/admin/products/import` adds the product. It is for administrators; a restricted token needs
`admin:write` and write access to everything in products, and may be limited neither to certain products
nor to a role below owner. The body is a multipart form:

- `users` (optional, before `file`): a JSON object that maps usernames in the file to users of this
  server, such as `{"ada": "ada.l"}`
- `file`: the exported file

```sh
curl -H "Authorization: Bearer $TOKEN" -F 'users={"ada":"ada.l"}' -F file=@aviary.zip \
  https://new.example.com/api/v1/admin/products/import
```

The answer is `201` with the `product`, the number of added `rows` by table, and `lost_defects`: results
whose defect is not on this server, each with `identifier`, `campaign` and `test_title`. An import that
fails changes nothing:

| Status | Code | Reason |
|---|---|---|
| 400 | `INVALID_BODY`, `INVALID_FILE` | The form, or the file in it, is incomplete or damaged |
| 409 | `UNKNOWN_USERS` | Users are missing; `unknown_users`, next to `error`, lists them |
| 409 | `PRODUCT_EXISTS` | The product, or another one with its name, is on this server |
| 409 | `VERSION_MISMATCH` | The file was written by a different version |
| 413 | `FILE_TOO_LARGE` | The product exceeds `WIEKKO_MAX_IMPORT_BYTES` |

### Test cases and constraints

A test case can verify a constraint, or part of it, e.g. that session cookies are HttpOnly. Passing it
is evidence for the constraint's compliance; compliance itself stays the owner's decision.

- `GET`, `POST` (with `{"constraint_id": …}`, an ID or an identifier such as `SC-30`) and
  `DELETE …/{conId}` on `/api/v1/products/{p}/test-cases/{id}/constraints` read and change the links
  (developer; tokens need `tests:write` and `backlog:read`). Linking a linked pair again changes
  nothing. The list holds the linked constraints.
- `GET /api/v1/products/{p}/constraints/{id}/test-cases` (`backlog:read` and `tests:read`) lists the
  linked test cases, then the test cases of the constraint's capabilities that are not linked to it.
  Each carries `latest_result` (its most recently executed result in any campaign, with `status`,
  `executed_at`, `campaign_id` and `environment_name`, or `null`) and `via`: empty for a linked test
  case, the capabilities (`id`, `name`) it comes through otherwise.

### Documents

Documents are the protocols, schemas and other texts that define the product. Wiekko holds them; a
repository gets copies through the [export](#specification-export).

- `GET /api/v1/products/{p}/documents` lists them, without bodies unless `?body=true`; filter with
  `state`, `format`, `component_id`, `capability_id`, `milestone_id` and `q` (title or identifier).
- `POST /api/v1/products/{p}/documents` (owner) creates one from `title`, `body`, `format` (`markdown`,
  the default, or `text`, `json`, `yaml`, `xml`, `proto`, `sql`, `graphql`), `state` (`draft`, the
  default, `current` or `superseded`), and optionally `component_id` or `capability_id` (not both),
  `milestone_id` and, for a superseded document, `superseded_by_id`. The body is stored byte for byte, up
  to 512 KiB of valid UTF-8 without NUL characters.
- `GET`, `PATCH` and `DELETE /api/v1/products/{p}/documents/{id}`. A `PATCH` that changes the title, body
  or format creates a new revision; `revision` is the number of the latest one.
- `GET …/documents/{id}/raw[?revision=n]` returns the body itself, always as a `text/plain` attachment
  named like `DOC-3.json`, so a browser never renders it.
- `GET …/documents/{id}/revisions` lists the revisions, `GET …/revisions/{n}` returns one with its body,
  `GET …/diff?from=&to=` compares two (by default the latest with the one before) as `unified` text and
  as `lines`, and `POST …/restore` with `{"revision": n}` (owner) makes an earlier content current
  again as a new revision.
- `GET`, `POST` (with `{"target_id": …}`, an ID or identifier) and `DELETE …/{targetId}` on
  `…/documents/{id}/requirements`, `…/constraints` and `…/test-cases` read and change the links (owner).
  `GET …/requirements/{id}/documents`, `…/constraints/{id}/documents` and `…/test-cases/{id}/documents`
  read them from the other side.

A single requirement, constraint or test case (`GET …/requirements/{id}` and so on) names its documents
in `documents`; for a token without `documents:read`, only their identifiers.

### Specification export

`GET /api/v1/products/{productId}/specification` (viewer role; tokens need `structure:read` and
`backlog:read`) returns the product's specification as Markdown (`text/markdown`), not wrapped in
`data`: the structure, constraints and requirements, and with `?tasks=true` the tasks. For a token with
`documents:read` it also lists the current documents, with `?drafts=true` the drafts too, each with the
file name its body is exported under; the bodies come from the documents endpoints. The document is
ordered by stable keys and contains no timestamps, so an unchanged product exports identically. Errors
are JSON as usual.

### Test runs

`POST /api/v1/products/{productId}/test-runs` (tester role) takes

```json
{
  "source": "go-test",
  "campaign_id": "",
  "environment": "linux-amd64",
  "revision": "4161949",
  "branch": "main",
  "dry_run": false,
  "results": [
    {"test_identifier": "pkg.TestA", "status": "passed", "duration_ms": 12},
    {"test_identifier": "pkg.TestB", "status": "failed", "output": "b_test.go:9: got 1, want 2"}
  ]
}
```

and answers with `recorded`, `campaign`, `environment`, a `summary` (counts per status, per outcome, `defects_created`, `defects_reused`, `total`) and per-test `results` with `outcome` (`updated`, `unchanged`, `unknown_test_case`, `not_in_campaign`, `environment_required`, `not_recorded`), `defect` (`created`, `reused`) and the result's defects as `defect_ids` and `defect_identifiers` (`defect_id` and `defect_identifier` are the first of them). Uploads are limited to 32 MiB and 50,000 results; statuses are `passed`, `failed` and `skipped`.

### Campaign results

`PATCH /api/v1/products/{p}/campaigns/{c}/results/{r}` records a result in an active campaign:

```json
{"status": "failed", "defect_ids": ["DF-17", "DF-18"]}
```

- `failed` needs at least one defect. The list replaces the defects on the result, so send all of them to
  add or remove one. Each is linked to the test case.
- `passed` and `skipped` clear the defects. Other statuses keep them if the request names none.
- Responses carry `defect_ids`. `defect_id` is the first of them, from before a result could have several;
  a request may still send it instead of a list of one.
- Events of a result have `defect_ids` (the defects after the change), `added_defect_ids` and
  `removed_defect_ids`. Adding or removing a defect on a failed result is an event with the same
  `from_status` and `to_status`.

### Notifications

Your own notifications, newest first. Reading needs `account:read`, marking as read `account:write`. A
token sees only notifications about products and kinds of items it can read.

- `GET /api/v1/user/me/notifications[?unread=true&limit=&offset=]` lists them as
  `{"notifications": […], "total": n, "unread": n, "limit": …, "offset": …}`; `limit` defaults to 50, at
  most 500.
- `GET /api/v1/user/me/notifications/{id}` returns one.
- `POST /api/v1/user/me/notifications/{id}/read` marks one as read and returns it.
- `POST /api/v1/user/me/notifications/read` marks all as read and answers with `{"marked": n}`.

A notification has `id`, `kind` (`assigned`, `status` or `comment`), `product`, `actor` (`null` once that
account is deleted), `entity_type`, `items` with `id`, `identifier` and `title`, `item_count`, `status` (the
name of the new status, for the kind `status`), `created_at` and `read_at` (`null` while unread). After a
bulk operation it is about several items. Lists then name the first three; the single notification names all.

`GET /api/v1/user/me/notification-settings` tells which kinds you get:
`{"assigned": true, "status": true, "comment": true}`. `PATCH` the same address to switch some on or off; kinds
you leave out stay as they are. This affects new notifications only.

### Creating accounts

`POST /api/v1/admin/users` (`admin:write`) creates an active account with an initial password:

```json
{"username": "ada", "email": "ada@example.com", "display_name": "Ada", "password": "…"}
```

`display_name` is optional. The answer is `201` with the user. A username or email address in use, or a
password that violates the policy, is refused with `400 CREATE_FAILED`. No email is sent.

The user has to replace the initial password before a session gives access to anything else; the same goes
for a password set with `POST /api/v1/admin/users/{id}/password` for another user. Until then:

- `password_change_required` is `true` in the user object, which signing in, `GET /api/v1/user/me` and
  `GET /api/v1/admin/users` return.
- Requests with the session get `403 PASSWORD_CHANGE_REQUIRED`, except for `GET /api/v1/user/me`, signing
  out, and the change itself: `POST /api/v1/user/me/password` with `old_password` and a different
  `new_password`.
- Access tokens are not affected.

### External sign-in

If the server has an external sign-in provider, users can connect their account to it. Signing in there
takes a browser, so the API has no sign-in of its own for it: programs use access tokens.

- `GET /api/v1/user/me/external-sign-in` (`account:read`) tells how things stand: `available`, `provider`
  (its name), `connected`, `connected_at`, `has_password`, and `confirmed` (see below).
- `POST /api/v1/user/me/external-sign-in/connect` with the user's `password` starts connecting. The answer
  has an `authorization_url` to open in the same browser within `expires_in` seconds, and sets a cookie that
  the way back needs.
- `POST /api/v1/user/me/external-sign-in/confirm` works the same way, without a password: users who have
  none sign in at the provider again. For five minutes after that, `confirmed` is `true` and the session may
  do what otherwise needs the password: create tokens with the `account` or `admin` scope, turn 2FA off,
  delete the account, and set a first password with `POST /api/v1/user/me/password`, without
  `old_password`.
- `DELETE /api/v1/user/me/external-sign-in` (`account:write`) disconnects. It is refused with
  `409 ONLY_WAY_TO_SIGN_IN` while the user has no password.

`connect` and `confirm` need a web session; with an access token they answer `403 SESSION_REQUIRED`. Without
a provider, all but the first answer `404 NOT_AVAILABLE`.

### Deleting and locking accounts

- `POST /api/v1/user/me/delete` is refused with `400 DELETION_FAILED` while you are the only active
  owner of a product.
- `GET /api/v1/admin/users/{id}` (`admin:read`) lists the products that have no other active owner in
  `sole_owner_of`, each with `id` and `name`. Check it before you lock or delete the account.
- `POST /api/v1/admin/users/{id}/lock` and `DELETE /api/v1/admin/users/{id}` (`admin:write`) go ahead
  regardless, and list the products left without an active owner in `products_without_owner`.

### Administrator role

- `POST /api/v1/admin/users/{id}/grant-admin` and `POST /api/v1/admin/users/{id}/withdraw-admin`
  (`admin:write`) make a user an administrator and withdraw the role again. Both answer with
  `{"is_admin": …, "changed": …}`; `changed` is `false` if the user already had, or did not have, the role.
- Users without an active account cannot be promoted, and the last active administrator cannot lose the
  role (`400 ADMIN_CHANGE_FAILED`). An unknown user is a `404 NOT_FOUND`.

### Audit trail (administrators)

The audit trail of every product, including deleted ones, is open to administrators (`admin:read`,
purging `admin:write`). The filters `product_id`, `entity_type`, `user_id`, `action`, `from` and `to`
(dates as `YYYY-MM-DD` or RFC 3339; `to` includes the whole day) apply to the list and the export.

- `GET /api/v1/admin/audit[?limit=&offset=]` lists entries, newest first, as
  `{"entries": […], "total": n, "limit": …, "offset": …}`; `limit` defaults to 50, at most 500.
- `GET /api/v1/admin/audit/export?format=jsonl|csv` downloads the matching entries, oldest first, as
  an archive file.
- `GET /api/v1/admin/audit/deleted-products` lists deleted products whose history is still kept, with
  their name and number of entries.
- `DELETE /api/v1/admin/audit/products/{productId}` purges the history of a deleted product and
  answers with `{"purged": n}`. A product that still exists keeps its history (`409 PRODUCT_EXISTS`).
  The purge itself is recorded as one entry with the action `purge_audit`.

Accounts created by an administrator and changes of the administrator role are entries without a product:
`entity_type` is `user`, `entity_id` the user concerned, and `action` is `create`, `grant_admin` or
`withdraw_admin`.
