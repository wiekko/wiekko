# Access token decisions

Decisions behind restricted personal access tokens (SC-51 – SC-59): what was chosen, and why. What each
scope covers is described in the [REST API reference](../api/rest.md#restricted-tokens).

## Three independent limits

A token can be limited to products, capped at a role, and restricted to scopes. They answer different
questions: *where* (products), *as whom* (role cap), *on what* (scopes). The role ladder alone cannot say
"defects, read-only", and scopes alone cannot keep a product owner's token from activating items, so
both exist. All three are optional; a token without restrictions gets write access to all product data.

## Documents have a scope of their own

Documents define the product, like the structure, but are written and read for different reasons: an
agent that maintains a protocol need not restructure components, and a token that may change the
structure need not touch the definitions. `documents` is therefore a scope of its own rather than part
of `structure`. Linking a document follows the general rule (write on the document, read on the linked
item). A requirement, constraint or test case names its linked documents in its own response even to a
token without `documents:read`, but only by identifier, so the token learns that a definition exists
without reading it.

The *Agent, spec author* preset grants what an agent maintaining the specification needs: write on
`structure`, `backlog`, `documents` and `discussion`, read on `defects` and `tests`, nothing on
`settings`. *Full access* and *Agent, read-only* include `documents` because they cover every product
scope; *CI ingestion* does not need it.

## Account and admin are never granted by default

A token that can manage its user's tokens can mint a token without restrictions, and an administrator's
token can reach the instance settings. Both rights are therefore scopes of their own that a token only
receives when asked for, even when it is otherwise unrestricted. A token-authenticated request can only
create tokens that are a subset of its own token: no more scopes, no higher role cap, no further
products.

## Administrator rights are removed once, at authentication

Without the `admin` scope, an administrator's token authenticates as a copy of the user with the
administrator flag cleared. About a dozen places check that flag (the admin routes, the role bypass,
product creation, product listings); clearing it once covers all of them, including future ones, instead
of teaching each check about tokens. The role cap applies to administrators too.

## Scopes are declared per route

Every authenticated API route is registered with the scopes it needs, so a route cannot be added without
deciding that. The declarations follow one rule: every resource named in the path needs `read`, and a
state-changing method needs `write` on the first one. A test checks every route against an independent
implementation of the rule. Three cases cannot be read from the path. Comments and attachments (the item
they belong to is in the body or the stored row) and transfers to another product (one request may move
defects as well as backlog items) are checked in the services. Side effects by design count as part of the
request's own scope (a test run files defects with `tests:write`).

## Products and the role cap are checked where roles are

The product restriction and the role cap are applied in `Authorizer.RequireRole`, which every
product-scoped service operation already calls. Handlers that branch on the returned role (an owner may
edit, a developer may only move) see the capped role without any change. The restriction travels in the
request context, which keeps the services' signatures unchanged.

## Tokens only reach the API

Pages accept sessions only. Their CSRF protection exempts requests that are not session-authenticated,
and they are not covered by route scopes, so a token there would have bypassed both. Bearer tokens are
therefore ignored outside `/api/`.

## Restricted products fail closed

The products of a token live in their own table with a foreign key to the products. Deleting a product
removes it from every token while the token stays restricted, so a token restricted to only that product
reaches nothing rather than everything.

## Restrictions are evaluated per request

A restriction narrows the user's current rights; it is not a snapshot of them. If the user loses a role,
their tokens lose it at once, and a role cap never raises a role.
