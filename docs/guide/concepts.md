# Concepts

Wiekko keeps everything about a product in one place: what it is made of, what it must do, the work to
get there, how it is tested and what is broken. This page explains the building blocks and how they
relate.

## Products

Everything in Wiekko belongs to a **product**. Each product has its own team, settings, structure,
backlog and tests; nothing is shared between products. The dashboard shows the products you are a member
of, and the product switcher in the header moves between them while staying in the same section.

## Structure: components and capabilities

- **Components** are the parts a product is built from, such as the server, the mobile app or the
  billing module.
- **Capabilities** are what the product can do, such as "export reports" or "sign in with 2FA". A
  capability belongs to a component, or directly to the product if it spans several.

Structure is optional, but it is what everything else hangs off: requirements, constraints, test cases and
defects can all be linked to capabilities, which tells you, per feature area, what is required, how it is
tested and what is broken.

## Documents

A **document** is a longer text that defines part of the product: a protocol, a data schema, a file
format, an interface contract. It belongs to the product, or to one of its components or capabilities,
and has an identifier like `DOC-3`, from a counter of its own (the prefix `DOC` can be changed under
**Settings → General**).

- **Format.** A document is written in Markdown, or kept verbatim in a machine-readable format such as
  JSON, YAML, XML, Protocol Buffers, SQL or GraphQL. Verbatim documents are shown and exported exactly as
  written.
- **State.** Only **current** documents are binding. A **draft** is work in progress; a **superseded**
  document is history and can name the document that replaced it.
- **Revisions.** Every change to a document's title, content or format is kept as a revision. Any two
  revisions can be compared, and an earlier one can be made current again; that becomes a new revision,
  so nothing is lost.
- **Links.** Requirements that introduce or change a document, constraints that require conformance to
  it, and test cases that verify it are linked to it. Each of them lists its documents.

Wiekko is where documents are written. A repository gets copies through the
[specification export](../cli/setup.md#exporting-the-specification), never the other way round, so
someone (or an AI agent) with access to Wiekko has everything needed to implement the product or check
code against it.

## Requirements, tasks and constraints

These three look alike, but they are different things:

| | Requirement | Task | Constraint |
|---|---|---|---|
| What it is | A statement of what the product must do | Work that says nothing about the product: maintenance, tooling, research | A rule the product must keep following |
| Example | "Users can export a report as PDF" | "Upgrade the PDF library" | "All traffic is encrypted with TLS" |
| Done when | Its definition of done holds | It is finished | Never: it is met or violated, continuously |
| Moves through the workflow | Yes | Yes | No; it has a compliance state instead |
| Linked to capabilities and test cases | Yes | No | Capabilities only |

Each one gets an **identifier** from its **category**: `FR-12` is the 12th item in the product's
numbering, in the category with prefix `FR`. Requirements, tasks and [defects](#defects) share one
counter, so a new item never gets a number that another one already has: after `FR-12` comes `MT-13` or
`DF-13`. Use identifiers in conversation, commit messages and code comments.

New products start with these categories, which the product owner can change:

- **Requirements:** Functionality (`FR`), Architecture (`AR`), Security (`SR`), UX (`UR`)
- **Tasks:** Maintenance (`MT`), Tooling (`TL`), Spike (`SP`)
- **Constraints:** Architecture (`AC`), Security (`SC`), UX (`UC`)

Requirements and tasks can be broken down: a requirement can have child requirements or tasks, and a task
can have child tasks. A requirement never sits below a task. Items that still need breaking down can be
marked **coarse**.

Together, the open requirements and tasks are the product's **backlog**. See [Backlog](backlog.md).

## Defects

A **defect** is something that does not work as it should. It has a **criticality** (low, medium, high,
critical), moves through the same kind of workflow as the backlog, and can be linked to the components,
capabilities, requirements and test cases it affects.

Defects get identifiers like `DF-17`, numbered together with requirements and tasks. The prefix `DF` can
be changed under **Settings → General**; it must differ from every category prefix.

Up to version 1.1, defects had a counter of their own. Defects from that time keep their identifiers, so an
older defect can have the same number as a requirement or task, such as `DF-12` and `FR-12`.

## Test cases and testing campaigns

- A **test case** describes one check. It is **manual** (a person carries it out) or **automatic** (a test
  in code, identified by its **test identifier**, such as a Go test function name). It can run in several
  **runtime environments**, such as operating systems or browsers, and sit at a level of the **test
  pyramid** (by default Unit, Integration, End-to-End).
- A **testing campaign** is one round of testing: a selection of test cases, each with a result per
  environment. Results start as *pending* and become *passed*, *failed*, *blocked*, *skipped* or *re-test*.
  A failed result always names the defect, or defects, that explain it.

See [Testing](testing.md).

## Milestones and sprints

- **Milestones** mark points on the product's roadmap. Their type says what they are: *planning*,
  *release* or *internal*. Components, capabilities, requirements, constraints, defects and sprints can
  be assigned to a milestone; an item belongs to at most one.
- **Sprints** are time boxes of work, used when a product works in scrum mode. See
  [Backlog](backlog.md#kanban-or-scrum).

## Comments, attachments and history

Requirements, tasks, constraints, documents, defects, test cases, components, capabilities and milestones all have
comments and attachments, and every change to them is recorded in their **History** tab: who changed what,
and when. Descriptions and comments are written in Markdown.

## Notifications

The bell in the header shows how many unread notifications you have. You get one when someone

- assigns you to a requirement, task or defect,
- changes the status of an item that concerns you, or
- comments on an item that concerns you.

An item concerns you if you created it, are assigned to it or have commented on it. What you do yourself
never notifies you, and a bulk operation is a single notification however many items it changes.

Click the bell for the latest ones. Opening a notification leads to its item and marks it as read; the
check mark does so without opening it. **Mark all as read** clears the number on the bell. While Wiekko is
open, new notifications also pop up for a few seconds. Notifications are kept for 90 days. They disappear
earlier when their item is deleted or you leave the product.

Under **Notifications** in your [profile](getting-started.md#your-own-account) you switch each of the three
kinds on or off: assignments, status changes and new comments. All are on at first, and the setting applies
to all products. A kind that is off creates no new notifications; the ones you already have stay.

## Roles

What you can do in a product depends on your role in it. Each role includes everything the roles below it
can do:

| Role | Can |
|---|---|
| **Product owner** | Everything in the product: settings, team, structure, documents, backlog, campaigns |
| **Developer** | Create and edit test cases; comment; change the status of requirements, tasks and defects once they are activated |
| **Tester** | Record campaign results; create defects; comment on defects and test cases |
| **Viewer** | Read everything, change nothing |

**Administrators** manage the whole installation (users and instance settings) and can act in every
product. There can be several; administrators appoint each other.
