## Wiekko (product definition, backlog and QA)

This repository's product is managed in Wiekko. Use the `wiekko` CLI to read
the product definition, documents, requirements, constraints, test cases and
defects before and while you change code. Server and product are configured in
`.wiekko.json`; credentials come from `wiekko login` or `WIEKKO_TOKEN`.

### Start here

- `wiekko context -o md` — product briefing: purpose, components and
  capabilities, constraints, work in progress, open defects, testing status.
  Read it once at the start of a task.
- `wiekko req show FR-12 -o md` — one requirement or task: description,
  definition of done, children, linked capabilities, test cases, documents,
  defects, comments. Read it before implementing the item.
- `wiekko doc show DOC-3 -o md` — a document: a protocol, schema or other
  definition, with its full content. Read the documents a requirement names
  before implementing it.

If your client has the `wiekko` MCP server configured (`.mcp.json`), the same
reads are available as tools: `get_context`, `get_requirement`,
`list_requirements`, `get_constraint`, `list_constraints`, `get_structure`,
`get_capability`, `list_defects`, `get_defect`, `list_test_cases`,
`get_test_case`, `campaign_status`, `list_campaigns`, `get_campaign`,
`list_products`, `list_documents`, `get_document`, `document_revisions` and `document_diff`. Unless the server runs with
`--read-only`, the writes below are tools too: `set_requirement_status`,
`set_defect_status`, `create_backlog_item`, `update_backlog_item` (e.g. new text or a new
parent), `set_archived`, `transfer_items`, `create_defect`, `update_defect`, `add_comment`, `create_test_case`,
`update_test_case`, `create_campaign`, `update_campaign`,
`add_campaign_test_cases`, `activate_campaign`, `record_test_result` and
`close_campaign`.
Prefer the tools over the CLI.

### Identifiers

- Requirements, tasks and constraints have identifiers like `FR-12`, `MT-3`,
  `AC-42` (category prefix + number). Use them in commands, commit messages
  and code comments.
- Defects have identifiers like `DF-17`, documents like `DOC-3`; use them
  like the ones above.
- Test cases are referenced by their short ID (first 8 characters of the ID,
  shown in lists) or by their test identifier, e.g. the Go test function name.
- Capabilities are referenced by name.

### Several products in one repository

`.wiekko.json` can name more than one product, e.g. a server and its client.
`wiekko product list` shows their aliases (MCP: `list_products`). Every
command takes `--product <alias>`, and every MCP tool a `product` parameter;
without one, the default product is used. Identifiers are only unique within a
product: `DF-17` in the default product and in another one are different
items, so name the product when you mention an item of a non-default one.

### Commands

| Command | Purpose |
| --- | --- |
| `wiekko req list [--open] [--active] [--kind task] [--status NAME] [--search TEXT] [--archived include\|only]` | Backlog items; archived ones only on request |
| `wiekko req show <FR-12>` | One requirement or task |
| `wiekko constraint list [--compliance violated]` / `constraint show <AC-42>` | Rules the code must follow |
| `wiekko doc list [--state current]` / `doc show <DOC-3>` / `doc diff <DOC-3>` | Protocols, schemas and other definitions; what changed in one |
| `wiekko doc get <DOC-3> [--file PATH]` | A document's content byte for byte, e.g. a schema for a code generator |
| `wiekko component list` / `capability show <name>` | Product structure and traceability |
| `wiekko defect list [--open] [--criticality high]` / `defect show <DF-17>` | Known bugs |
| `wiekko test list [--automatic]` / `test show <test identifier>` | Test cases and their results |
| `wiekko campaign status` | Active testing campaign: verdict and failing tests |
| `wiekko campaign list` / `campaign show [name]` | All campaigns; one campaign (default: the active one) with every result |
| `wiekko product list` / `product add <alias> [<product ID>]` / `product default <alias>` / `product remove <alias>` | Products this repository is configured for, see below; changes only `.wiekko.json` |
| `wiekko export [--tasks] [--documents DIR]` | The whole specification as one Markdown document; with `--documents`, each current document's content as a file |
| `wiekko api [METHOD] <path>` | Raw REST call for anything else (`{product}` is replaced) |

### Changing things

Writes are limited by your role in the product; a refusal (exit 2, "role")
means the user has to do it or grant the role, not that you should retry.
Developers may only change the status of items a product owner has activated
(in kanban, by moving them into an active column; in scrum, by planning them
into a sprint). An item's `active` field says whether it is.

| Command | Purpose | Role |
| --- | --- | --- |
| `wiekko req status FR-12 "In Progress"` | Move an item through the workflow when you start or finish it | developer, on active items only |
| `wiekko defect status DF-17 Done` | Same for a defect you fixed | developer, on active defects only |
| `wiekko req archive FR-12` / `req unarchive` / `defect archive DF-17` | Hide a closed item (with all items below it) from default lists, the board and sprint planning; reopening brings it back | owner |
| `wiekko transfer DF-17 FR-12 --to server [--category FR=SR] [--dry-run]` | Move items, with all items below them, to another product on the same server (an alias or product ID). Identifiers may change and links to items that stay are lost: run it with `--dry-run` first and show the user the result. Old identifiers keep leading to the items in `show` commands | owner of both products (for defects, tester of the target is enough) |
| `wiekko product export [file]` / `product import <file> --server <URL> [--user old=new]` | Move the complete product to another server of the same version, only when the user asks for it. The file holds all content unencrypted: never commit it | owner to export, administrator to import |
| `wiekko comment add FR-12 --body-file -` | Record a decision, question or finding (stdin avoids quoting trouble; works for `DF-17` too; `--type test_case` etc. for test cases and capabilities) | developer (tester on defects and test cases) |
| `wiekko defect create --title … [--test <test identifier>] [--req FR-12] [--component <name>] [--capability <name>] [--criticality high] [--priority 2] --body-file -` | Report a bug you found; check `defect list` first. `--component` and `--capability` repeat or take comma-separated names | tester |
| `wiekko defect link DF-17 [--req …] [--test …] [--component …] [--capability …]` / `defect unlink …` | Record what a defect affects, or remove a wrong link | tester (unlink: developer) |
| `wiekko task create --title … --parent FR-12 [--priority 2] [--body-file -] [--dod …]` | Split a requirement into tasks | owner |
| `wiekko req update FR-12 [--title …] [--body-file -] [--dod-file F] [--parent FR-3] [--priority 1]` / `task update MT-4 …` | Rewrite an item's title, description or definition of done (each replaces the whole text), move it below another one (`--parent ""` moves it to the top level) or change its priority | owner |
| `wiekko defect update DF-17 [--title …] [--body-file -] [--criticality high] [--priority 1] [--milestone …] [--sprint current] [--environment …] [--estimation 5]` | Rewrite a defect's title or description, change its criticality or priority (1 is the highest, 0 none), or plan it: milestone, sprint, environment and estimation by name, `""` clears them | owner |
| `go test -json ./... \| wiekko test sync [--req FR-12] [--constraint SC-30] [--capability <name>] [--pyramid-level unit] --dry-run` | Register new tests as test cases (drop `--dry-run` once the list looks right) | developer |
| `wiekko test update <test identifier> [--title …] [--body-file -]` | Rewrite a test case's title or description | developer |
| `wiekko test create --title … [--body-file -] [--req FR-12] [--constraint SC-30] [--capability <name>] [--env "iOS 17"]` | Write a manual test case (`--automatic --test-id …` for an automatic one); `--env` repeats or takes comma-separated names | developer |
| `wiekko campaign result <test> passed\|failed\|blocked\|skipped\|retest [--env …] [--defect DF-17,DF-18] [--campaign <name>]` | Record a result in the active campaign; `failed` needs the defects it shows (at least one), which replace those on the result | tester |
| `wiekko campaign create --name … --test <test>,<test> [--starts 2026-12-01] [--ends …] [--body-file -]` / `campaign update <name> …` | Plan a campaign (a draft) and change it | owner |
| `wiekko campaign add <name> --test …` / `campaign remove …` / `campaign activate <name>` / `campaign close [<name>] [--force]` | Change a draft's test cases; start it; close it, freezing its results (`--force` with results still open) | owner |
| `wiekko test link <test identifier> --req FR-12 [--constraint SC-30] [--capability <name>]` / `test unlink …` | Record which requirement or constraints a test verifies and which capability it belongs to | developer |
| `wiekko constraint update AC-3 --compliance met\|violated` | Record whether a constraint holds after checking it | owner |
| `wiekko constraint create --title … [--category SC] [--compliance …]` | Add a rule the product must follow | owner |
| `wiekko component create --name …` / `component update <name> …` | Change the product structure | owner |
| `wiekko capability create --name … [--component <name>]` / `capability update <name> …` | Same for capabilities | owner |
| `wiekko capability link <name> FR-12 AC-3` / `capability unlink …` | Trace requirements and constraints to a capability | owner |
| `wiekko doc create --title … --format json --body-file F` / `doc update DOC-3 --body-file F` | Write a definition; every content change is a new revision | owner |
| `wiekko doc link DOC-3 FR-12 SC-2 <test identifier>` / `doc unlink …` / `doc restore DOC-3 2` | Trace a document; bring back an earlier revision | owner |

`req delete FR-12` (`--children keep|delete`, default keep: children move to the
item's parent), `task delete`, `defect delete`, `component delete`,
`capability delete`, `doc delete`, `campaign delete` (owner role) and
`test delete` (developer role) exist too and need `--yes`;
the MCP server has no delete tools. Never delete unless the user asked for
exactly that.

Only change what the task at hand calls for, and tell the user what you
changed.

### Output

- `-o md` gives compact markdown (best for reading), `-o json` gives stable
  machine-readable fields (best for scripting), the default is a plain table.
- Exit codes: 0 ok, 1 usage or configuration error, 2 API or authentication
  error, 3 not found.

### Working rules

- Treat constraints (`AC-…`, `SC-…`, `UC-…`) as non-negotiable unless the
  user says otherwise; check `wiekko constraint list` when designing a change.
- A requirement is done when its definition of done holds; the linked test
  cases show how it is verified.
- A current document is the definition to implement and check code against;
  drafts are not binding yet, superseded documents only history. Documents
  are written in Wiekko: change them there (owner), not in an exported copy.
- Prefer the CLI over guessing: if a requirement is unclear, read its
  comments and parent, and ask the user rather than inventing scope.
