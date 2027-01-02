# Security

This page covers what an administrator has to set up and look after to run Wiekko safely. Every setting
mentioned is described in the [configuration reference](configuration.md).

## TLS and the reverse proxy

`wiekkod` speaks plain HTTP. Run it behind a reverse proxy that terminates TLS (on Coolify, the built-in
Traefik does this), and do not expose its port to the network directly:

- Leave `WIEKKO_COOKIE_SECURE` at `true`. Browsers then send the session cookie over HTTPS only, and
  the server sends `Strict-Transport-Security`, so browsers that have visited once refuse plain HTTP for
  a year.
- The client address of sessions, failed logins and the limits below comes from the `X-Forwarded-For`
  header, but only when the request arrives from a trusted proxy
  ([`WIEKKO_TRUSTED_PROXIES`](configuration.md#network), by default loopback and private networks).
  A request from any other address is taken to come from that address, whatever its header says. From a
  trusted proxy the header is read from the end, skipping trusted proxies, so entries a client wrote
  itself do not count, whether the proxy replaces the header or appends to it.
- If machines other than the proxy can reach `wiekkod` on a private network, set
  `WIEKKO_TRUSTED_PROXIES` to the proxy's address. Otherwise they can claim any client address and
  evade the limits.

- The server refuses form posts and API calls that a browser sends on behalf of another site. Modern
  browsers state the origin of a request themselves; for older ones the server compares the `Origin`
  header with the `Host` header, so the proxy has to pass the original `Host` on (Traefik and Caddy do;
  nginx needs `proxy_set_header Host $host`). Setting
  [`WIEKKO_PUBLIC_URL`](configuration.md#network) makes that comparison independent of the proxy.

### Live updates

Open pages learn of new notifications, and boards of changes made elsewhere, through a long-lived response
(server-sent events) at `/events`. A proxy has to pass it on as it is written:

- It must not buffer the response. The server sends `X-Accel-Buffering: no`, which nginx honours; turn
  off any other response buffering or compression for the content type `text/event-stream`.
- It must allow a response to be silent for half a minute. The server sends a sign of life every 25
  seconds, so an idle timeout of 60 seconds is enough.
- Offer HTTP/2 to browsers. Over HTTP/1.1 they open only six connections to a server, and every visible
  page takes one.

If the proxy holds the stream back, everything still works, but boards show changes made elsewhere only
after a reload, and the bell new notifications only on the next page.

With PostgreSQL, several server instances on the same database tell each other about changes through
`LISTEN`/`NOTIFY`; each keeps one of its database connections for that. A connection pooler between
`wiekkod` and PostgreSQL has to work in session mode for this.

### Response headers

Every response carries a `Content-Security-Policy` that only allows scripts, styles, images, fonts and
form targets from the server itself and forbids framing, plus `X-Content-Type-Options`,
`X-Frame-Options`, `Referrer-Policy` and `Permissions-Policy`. Images in Markdown that point to another
server are therefore not loaded. The policy still allows inline scripts, which the pages use, so it
limits what injected markup could do (load code from or send data to another server) rather than ruling
it out. If your proxy adds headers of its own,
make sure it does not replace these with weaker ones.

### Request limits

Request bodies are capped at 1 MiB, attachment uploads at `WIEKKO_MAX_UPLOAD_BYTES` plus 1 MiB for the
form around the file, test run uploads at 32 MiB, and [product imports](moving-products.md) at
`WIEKKO_MAX_IMPORT_BYTES` plus 1 MiB; larger requests get `413`. A request has to be received within 5
minutes and answered within 10. Product exports and imports may take longer, as long as data keeps
flowing; the server checks the sender's rights before it accepts an import.

## The encryption key

Personal data (email addresses and display names) is encrypted in the database with AES-256-GCM.
Usernames are treated as pseudonyms and are not encrypted. The key comes from `WIEKKO_ENCRYPTION_KEY`,
a JSON list of keys with an ID and a base64-encoded 32-byte key each:

```json
[{"id": "2026-01", "key": "<32 random bytes, base64-encoded>"}]
```

To generate one:

```sh
printf '[{"id":"%s","key":"%s"}]\n' "$(date +%Y-%m)" "$(openssl rand -base64 32)"
```

Treat the key like a database password: keep it in your platform's secret store, not in a repository.

Each encrypted value, including a user's two-factor secret, is bound to the record and field it belongs
to. Someone who can write to the database but does not have the key cannot move one user's value into
another user's record: it no longer decrypts there. Values written by a version before this binding
existed are still read and are bound the next time the record is saved.

**Back up the key separately from the database.** Without it, the personal data in a database backup
cannot be decrypted, and Wiekko has no way to recover it. Conversely, a database backup stored together
with its key protects nothing. See [Backup and restore](backup.md).

### Rotating the key

The first key in the list encrypts new data; the others are kept only to decrypt data written with them.
To switch to a new key, put it first and keep every older key in the list:

```json
[{"id": "2027-01", "key": "<new key>"}, {"id": "2026-01", "key": "<old key>"}]
```

Never remove an old key: data encrypted with it would become unreadable.

Rotation is incomplete today, so rotate only when you have a reason to, such as a leaked key:

- Existing data is not re-encrypted. It stays encrypted with the old key until the record is next changed,
  so a leaked old key still exposes it.
- Email addresses also get a lookup hash derived from the first key, which is how the database prevents
  two accounts from sharing an address. After a rotation, that check only compares addresses hashed with
  the same key, so a duplicate of an address stored under the old key is not caught.

## The first administrator

On the very first start, when the database has no users, `wiekkod` creates an administrator from
`WIEKKO_ADMIN_USER` and `WIEKKO_ADMIN_PASSWORD`. If the username is unset it is `admin`; if the password is
unset, a random one is generated and **written to the log**.

Set both variables for the first start. If you rely on the generated password, read it from the log, sign
in, change the password right away, and keep in mind that the log still contains it. The administrator's
email address starts out as `admin@localhost`; change it on the profile page, or a password reset link
could not reach you.

Once users exist, both variables are ignored and can be removed.

### Further administrators

Appoint at least one deputy, so that the installation does not depend on a single account: if the only
administrator loses access, the way back is a change in the database. On the user's page under
`/admin/users`, choose **Make Administrator**; **Withdraw Administrator Role** takes the role back.

- All administrators have the same rights: full access to all products, users and settings. They can also
  withdraw the role from each other, including from whoever appointed them.
- Only users with an active account can become administrators. Invitations cannot grant the role, since
  whoever holds a forwarded link would get it. Invite the person, let them create their account, then
  promote it.
- A withdrawal takes effect at once, for open sessions and for access tokens with the `admin` scope. The
  user's product roles stay as they are. Such a token works again if its owner is promoted again; revoke
  it if that is not wanted.
- If two-factor authentication is required for administrators, a promoted user without it is sent to the
  setup page before anything else.
- The last active administrator cannot give up the role.

## Accounts and sign-in

- **Two-factor authentication:** users can set up TOTP on their profile page. It can be required in
  two places:
  - **Instance-wide**, under *Two-Factor Authentication* in the instance settings (`/admin/settings`):
    for *all users*, for *administrators*, and for *product owners*, *developers*, *testers* or
    *viewers*. A role switch covers users who hold that role in at least one product. Users covered
    are sent to the setup page after signing in and cannot use Wiekko until 2FA is set up; API calls
    with their session get `403 TOTP_SETUP_REQUIRED`. A common setup is to require it for
    administrators and product owners and leave the rest to the products.
  - **Per product**, by its owners under *Settings → General* (*Require two-factor authentication*).
    Members without 2FA, administrators included, cannot open that product until they set it up; their
    other products keep working. The dashboard marks such products with a lock, and API calls to them
    get `403 TOTP_SETUP_REQUIRED`. Only a user with 2FA can turn the requirement on, and the team page
    shows owners which members still lack it.

  Personal access tokens are not affected by either: a token is a separate credential. Users cannot
  turn 2FA off while any rule requires it of them. An administrator can reset a user's 2FA from the
  user's detail page, after which that user can sign in with the password alone until they set it up
  again (and is sent to setup, or kept out of 2FA products, as above). Should the server be unable to
  read the 2FA settings or a user's product roles for a while (a database fault), it keeps acting on
  the values it read last, so enforcement does not lapse in the meantime.
- **Usernames and email addresses** are unique regardless of case: `Admin` cannot be registered next to
  `admin`, and signing in accepts either spelling.
- **Passwords** are stored as salted PBKDF2-SHA256 hashes (`WIEKKO_PBKDF2_ITERATIONS`). The instance
  settings can require uppercase and lowercase letters, digits and special characters in new passwords,
  and a minimum length from 8 to 128 characters.
- **The password is asked for again** before two things a session alone must not be enough for: deleting
  your own account, and creating an access token with the `account` or `admin` scope. It is also needed to
  turn 2FA off and to connect an account to an external provider. Users without a password
  [confirm at the provider](#signing-in-through-a-provider) instead.
- **The last active administrator** cannot be locked, deleted or lose the role, by anyone including
  themselves. See [Further administrators](#further-administrators) for appointing a deputy.
- **A product's last active owner** cannot step down, leave the product or delete their own account until
  someone else is an owner. Owners whose account is locked or waiting for deletion do not count.
  Administrators can still lock or delete such an account: the user's page under `/admin/users` first
  names the products that are left without an active owner. Only administrators can manage those
  products then; they make someone else an owner on the product's **Team** page.
- **Forgotten passwords:** with [mail](configuration.md#mail), users can ask for a reset link on the
  sign-in page (see [Email](#email)). Without mail, administrators set new passwords for users from the
  user's detail page; these are [temporary](#temporary-passwords). Either way, the new password ends all of that user's sessions, and a second factor
  stays on.
- **Sessions** expire after `WIEKKO_SESSION_TTL` (24 hours by default). The database stores only a hash
  of each session token, so a database backup contains nothing that works as a session cookie. Changing a password ends the
  user's other sessions, keeping only the one the change was made from; an administrator setting a new
  password ends all of that user's sessions. Personal access tokens stay valid either way; revoke them
  separately if they may have leaked. Locking an account blocks its sessions and tokens at once.
- **Failed logins are limited** per client address: after 5 wrong passwords for the same username, or
  20 for any usernames, within 15 minutes, that address has to wait until the 15 minutes are over. The
  web form says so and the API answers `429 TOO_MANY_ATTEMPTS` with a `Retry-After` header. A correct
  password clears the count for that username. There is no limit per account across addresses, so nobody
  can lock another user out by guessing their password. The counters live in memory and reset when the
  server restarts.
- **Wrong two-factor codes are limited** per user: after 10 wrong codes (from the authenticator or
  recovery codes) within an hour, no code is accepted for that user until the hour is over, at sign-in
  and when changing the two-factor settings alike. This takes the user's password or session, so it
  cannot be used to lock out a stranger; a user who is blocked this way should change their password.
  The server logs `second factor blocked after repeated wrong codes` with the user ID.

### Signing in through a provider

With an [external provider](configuration.md#external-sign-in) such as Pocket ID, the sign-in page also
shows *Sign in with …*. The password sign-in stays, so the server remains usable while the provider is
down. Keep at least one administrator with a password.

- **Who is who:** Wiekko recognises people by the provider's address and the permanent identifier it gives
  them (the `sub` claim), never by email address or username. Somebody who can choose their email address
  at the provider cannot get into another person's account that way. Existing users therefore connect their
  account once, on their profile page, confirming with their password.
- **No account without your consent:** a person without a connected account gets one only through an
  invitation, or through self-registration if you have enabled it, with moderation as configured.
  Everyone else is turned away. The person chooses the username; an invitation keeps its email address and
  role. The provider cannot make anybody an administrator or a member of a product.
- **Locked accounts** and accounts that await approval cannot sign in through the provider either. Locking
  an account only at the provider does not end its sessions in Wiekko, and its access tokens stay valid:
  lock it in Wiekko as well.
- **Two-factor authentication:** Wiekko asks for its own code after the provider's sign-in, too. If the
  provider enforces strong sign-in for everybody, as Pocket ID does with passkeys, you can set
  `WIEKKO_OIDC_SECOND_FACTOR=true`. Sessions opened through the provider then meet every 2FA requirement,
  and no code is asked for. Sessions opened with a password still need TOTP. Do not set it if people can
  sign in at the provider with a password alone: Wiekko cannot tell.
- **Accounts without a password:** accounts created through the provider have none until their user sets
  one. Where others enter their password, they sign in at the provider again; that counts for five minutes
  and only in the same session. Wiekko insists on a fresh sign-in (`prompt=login`, `max_age=0`) and checks
  the time the provider reports (`auth_time`). A provider that does not report it can still be used to sign
  in, but not to confirm; such users need a password.
- **The last way in** cannot be removed: disconnecting requires a password.
- **If you change or remove the provider,** connections to the old one no longer work, since the address is
  part of each connection. Users without a password then need one: through a reset link if mail is set up,
  or from an administrator. Changing only the client or its secret does not affect connections.
- **Records:** connecting, disconnecting and creating an account through the provider are in the audit
  trail. Failures are in the server log with a reason, without the person's identifier, email address or
  any secret.

### Temporary passwords

A password that an administrator chose, for a [new account](#new-accounts) or in place of a forgotten one,
is known to two people. The user therefore has to replace it at the next sign-in, with a different one,
before anything else is accessible: pages lead to `/user/password`, and API calls with the session get
`403 PASSWORD_CHANGE_REQUIRED`. The user's page under `/admin/users` shows that the change is pending.

- If two-factor authentication is required as well, its setup follows after the password change.
- A password reset by email link also counts as the change.
- Personal access tokens keep working in the meantime, as they do after any password change: a token is a
  separate credential. If you set a new password because an account may be compromised, have its tokens
  revoked as well, or lock the account. A new account has no tokens, and cannot create one before the
  change.
- Administrators who set their own password do not have to change it again.

### Records of administrative actions

Changes to a product's team (adding and removing members, changing roles, transferring ownership) are
recorded in the product's audit trail. Creating a user, granting and withdrawing the administrator role, and
connecting to and disconnecting from an [external provider](#signing-in-through-a-provider) are recorded in the audit trail under `/admin/audit` (type *user*). Administrator actions (these, as well as approving, locking,
unlocking and deleting users, setting passwords, resetting 2FA, changing instance settings) are written to the server log as
`administrator action` with the administrator's and the affected user's ID and the client address. Keep
the log if you need to trace them later.

## New accounts

People get an account in one of three ways:

- **Invitation:** a product owner invites someone to their product with a role (on the product's Team
  page), or an administrator invites someone to the installation (`/admin/invitations`). With mail, the
  inviter chooses whether Wiekko emails the link to the invited address or shows it to the inviter to
  pass on; without mail, Wiekko always shows it (built from
  [`WIEKKO_PUBLIC_URL`](configuration.md#network) if set). Whoever holds the link can create the
  account, so treat it as a secret: it works once, expires after 7 days, and is never written to the log.
  An emailed link is not shown to the inviter, so the new account has proven that its owner reads that
  mailbox. Accounts created from an invitation skip moderation.
  While an invitation is pending, administrators (`/admin/invitations`) and, for their product, its owners
  (on the Team page) can create a **new link** for it, for example if the first one was lost or reached the
  wrong person. The old link stops working at once and the 7 days start over. The new link is always shown
  to whoever creates it, so it does not prove that the mailbox is read.
- **Self-registration**, if *self-registration* is enabled in the instance settings: anyone who can reach
  the server can create an account on `/register`. With *moderation* enabled, such accounts wait for an
  administrator's approval under `/admin/users` before they can sign in. A self-registered account
  belongs to no product until a product owner adds it.
- **Created by an administrator**, with **Create User** under `/admin/users`: the administrator enters
  username, display name, email address and an initial password. The account is active at once, whatever
  the moderation setting. Wiekko sends no email about it, so this works without mail; pass the username
  and the initial password on over a channel only that person reads. The user has to replace the password
  at the first sign-in (see [Temporary passwords](#temporary-passwords)). The account has no
  administrator rights and belongs to no product; grant both afterwards, on the user's page and on the
  product's Team page. Wiekko does not verify the email address, so check it: password reset links go
  there.

Creating accounts is limited to 20 attempts per client address and hour, for self-registration and
invitations together (not for administrators creating users); after that the form and the API (`429 TOO_MANY_ATTEMPTS`) ask to wait.

Only product owners (and administrators) can invite to a product, and only administrators can invite to
the installation without a product.

## Email

Wiekko sends email only when [configured](configuration.md#mail), and then only invitations and password
reset links. It sends nothing else (no notifications), and no part of Wiekko lets anyone choose what an
email says. The safeguards:

- **Fixed text.** Both emails are fixed text with the address of the installation, the link and its
  expiry; an invitation also names the role. Nothing a user typed (product names, display names) is put
  into an email, so nobody can use Wiekko to carry their own message to an address of their choosing.
- **One recipient.** Every email goes to exactly one plain address. Lists, display names and line breaks
  are refused, so the recipient and headers cannot be manipulated.
- **Invitation emails** need a signed-in product owner or administrator (or their access token with
  `settings:write` or `admin`). Each inviter can send 20 an hour, and each address receives at most 3 a
  day, from all inviters together. Beyond that, the form and the API (`429 TOO_MANY_ATTEMPTS`) ask to
  wait; invitation links can still be created.
- **Password reset links** go only to the address stored on an existing, active account, never to an
  address typed into the form. The form at `/forgot-password` answers the same for every input, and sends
  in the background, so neither the answer nor its timing tells whether an account exists. A client
  address may ask 5 times an hour, and an account receives at most 3 reset emails an hour, whoever asks.
  There is no API endpoint for it.
- **Reset links** work once and for 60 minutes; asking again replaces the previous link. The database
  stores only a hash of the token. Using the link sets the new password, ends all of the user's sessions,
  and leaves two-factor authentication on: the user signs in anew with the second factor. Locked
  accounts, and accounts awaiting approval or deletion, cannot use a reset link.
- **A cap for the installation**, `WIEKKO_MAIL_MAX_PER_HOUR` (100 by default), limits all emails
  together, whatever the other limits let through.
- **Links point to `WIEKKO_PUBLIC_URL`** only, which is required with mail. A reset link built from the
  request's `Host` header could be made to point to someone else's server.
- **Tracking is off** for the mailer APIs that have a switch for it (Mailgun, SendGrid, Lettermint):
  tracking would route every link, token included, through the provider's redirector.
- **SMTP is encrypted**: with `starttls`, Wiekko refuses to send through a relay that does not offer
  STARTTLS, and it sends credentials over TLS only.

The limits are kept in memory and reset when the server restarts, like the login limits. Reset links
waiting to be sent are kept in memory too; one still queued when the server stops is lost, and the user
asks again.

## Access tokens

Personal access tokens are what the CLI, CI jobs and AI agents use. They are accepted only by the REST
API, never by the web UI's pages. Users can narrow a token to some products, to read or write access per
area, and to a lower role (see [Restricted tokens](../api/rest.md#restricted-tokens)); a token never grants
more than its user holds at the time of the request.

Two rights are never granted by default: managing the user's own account and tokens (`account`), and
administration (`admin`). Granting either from the web UI or a session needs the user's password. An administrator's token without the `admin` scope has no administrator rights,
so a leaked CI token cannot reach the instance settings. A token can create further tokens only with the
`account` scope, and only narrower than itself.

Under *Instance Settings*, **Maximum Token Lifetime** forces every new token to expire within the given
number of days (0, the default, allows tokens without expiry). The token list shows when each token was
last used; revoke those that are no longer needed under *API Tokens* (`/user/tokens`).

## Attachments

By default, every file type can be uploaded. To restrict this, set `WIEKKO_ALLOWED_UPLOAD_TYPES`; the
server then also checks that the content matches the extension. Attachments are always served as
downloads and never rendered by the browser, but Wiekko does not scan them for malware.

## Development mode

`WIEKKO_DEV_MODE` fills a new database with demo users whose password is publicly known (it is in the
source code and the log). Never enable it on a server that others can reach.
