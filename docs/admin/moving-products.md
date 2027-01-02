# Moving a product to another server

A complete product can be moved from one Wiekko server to another, for example when a team sets up a
server of its own. The old server writes the product to a file, the new one reads it; the
[CLI](../cli/setup.md) only carries the file. Both servers have to run the same version, but may use
different databases: a product can move from SQLite to PostgreSQL and back.

The product is copied exactly, including its internal ID. A repository that is connected to it keeps
working after you change the server's address in `.wiekko.json`.

## What moves and what stays behind

Everything in the product moves: its settings (statuses, categories, prefixes, pyramid levels,
environments), members and roles, milestones, sprints, components and capabilities, requirements, tasks,
defects, constraints, documents with all revisions, test cases, campaigns with their results, all links,
comments, attachments and the audit trail. Numbers, authors and timestamps stay as they are.

These stay behind:

- **Accounts.** Users are matched by username, see [below](#users).
- **Access tokens.** Everyone creates new ones on the new server, including those used in CI.
- **Open invitations** and **notifications**.

## Steps

You need the owner role in the product on the old server and the administrator role on the new one.

1. Bring both servers to the same version. `wiekko version --server <URL>` shows a server's version.
2. Create accounts on the new server for the users that appear in the product, with the same usernames.
3. Ask the team to stop working in the product: changes made after the export are not in the file.
4. In the connected repository, export the product:

   ```sh
   wiekko product export aviary.zip
   ```

5. Import the file on the new server:

   ```sh
   wiekko login --server https://new.example.com
   wiekko product import aviary.zip --server https://new.example.com
   ```

6. Change `server` in the `.wiekko.json` of every repository connected to the product, and create new
   access tokens where the old ones were used.
7. Once the product works on the new server, [remove the old one](#removing-the-old-product), and delete
   the file.

**Keep the file safe.** It is not encrypted and holds everything in the product, including attachments
and the usernames of everyone who worked on it. It holds no email addresses, display names, passwords or
tokens.

## Users

The new server looks for an account with the same username for everyone who appears in the product: as a
member, an assignee, the author of a comment or in the history. Upper and lower case do not matter. If
accounts are missing, the import stops before changing anything and lists them. Either create them, or
name another user for each:

```sh
wiekko product import aviary.zip --server https://new.example.com --user ada=ada.l --user former=admin
```

Several users can be mapped to the same one, who then gets the highest of their roles. The import creates no accounts.

Accounts that had been deleted on the old server have no username any more; what they wrote stays in the
product without a name, as before.

## When the import is refused

An import adds either everything or nothing. Besides missing users, it is refused if

- the servers run different versions: update the older one and export again,
- the product is on the new server already: it cannot be imported twice, or merged into another product,
- another product there has the same name: rename one of the two,
- the file is incomplete or damaged,
- the product is larger than `WIEKKO_MAX_IMPORT_BYTES` (2 GiB unless
  [configured](configuration.md#attachments) otherwise, measured unpacked). A reverse proxy in front of
  the server may have a lower limit for request bodies, or a time limit.

Both servers need free disk space in `WIEKKO_UPLOAD_DIR`: the old one for a temporary copy of the file,
the new one for the file and the unpacked attachments.

## Items transferred to another product

If items were [transferred](../guide/backlog.md#transferring-items-to-another-product) from this product
to another one, their numbers stay reserved. Their old identifiers lead to them once the other product is
on the new server as well.

Campaign results can refer to defects that were transferred later. If you move both products, import the
one with the defects first. Otherwise those results keep their verdict but lose the defect; the import
lists them, and a comment on the test case names the defect.

## Removing the old product

The export changes nothing on the old server, and the import does not know about it. When you no longer
need the old product, an owner deletes it in the product's settings, or with

```sh
wiekko api DELETE "/products/<product ID>" --server https://old.example.com
```

This cannot be undone. Until then, both products exist independently of each other, and changes in one do
not appear in the other.
