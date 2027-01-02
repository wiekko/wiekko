# Getting started

This page walks a product owner through setting up a product: creating it, adjusting its settings,
bringing in the team and describing its structure. The terms are explained in [Concepts](concepts.md).

## Create a product

On the dashboard, choose **Create Product** (`/products/new`). Any user can do this if the administrator has
enabled product creation; administrators always can. You become the product's owner.

| Field | Meaning |
|---|---|
| Name, description | Shown on the dashboard and the product overview |
| Estimation mode | How backlog items are estimated: story points, t-shirt sizes, hours, or disabled |
| Workflow mode | **Kanban** (one continuous board) or **scrum** (work planned into sprints); see [Backlog](backlog.md#kanban-or-scrum) |

## Adjust the settings

**Settings** in the product's sidebar has five tabs. Changes are saved as you make them.

- **General:** name, description, estimation mode, workflow mode, the defect identifier prefix
  (`DF` in `DF-17`), the document identifier prefix (`DOC` in `DOC-3`), and whether members must use **two-factor authentication**. With that switch
  on, members who have not set up 2FA cannot open the product until they do; the *Team* page marks
  them. You need 2FA on your own account to turn it on.
- **Categories:** the categories of requirements, tasks and constraints, each with a name and an
  identifier prefix. The defaults are listed in [Concepts](concepts.md#requirements-tasks-and-constraints).
  Settle the prefixes early, before identifiers like `FR-12` appear in commit messages.
- **Statuses:** the workflow columns. New products start with *New*, *In Progress*, *In Review* and
  *Done*. One status is the default for new items; statuses marked **closed** (like *Done*) count as
  finished, so their items drop out of "open" lists. In kanban mode, statuses marked **active** (at first
  *In Progress* and *In Review*) are where developers may work on items; see
  [Activation](backlog.md#activation-what-developers-may-move). At first, requirements, tasks and defects share one
  set of statuses. If defects need a different workflow, split the sets; **splitting cannot be undone**.
- **Environments:** the runtime environments tests run in, such as `linux`, `windows` or `firefox`.
  Name them the way your CI jobs will (see [CI integration](../cli/ci-integration.md)).
- **Pyramid levels:** the levels of the test pyramid, by default Unit, Integration and End-to-End.

## Bring in the team

On the **Team** page, search for existing users, add them with a role, and change or remove roles later.
The roles are explained in [Concepts](concepts.md#roles).

People who have no account yet can be invited:

1. Under **Invite New User**, enter their email address and the role they should get.
2. If your installation sends email, choose how the invitation gets there:
   - **Send the invitation by email**: Wiekko mails the link to that address. You do not see the link
     yourself, so only the owner of the mailbox can create the account.
   - **Create a link to pass on myself**: Wiekko shows the link, and you send it through a chat, a forum
     message or any other channel only that person reads: whoever opens it can use it.

   Without email, there is no choice: Wiekko always shows the link, and the form says so.
3. Choose **Send Invitation**, or **Create Link** for a link. A link is shown only this once, so copy it right
   away.
4. The link opens a page where they choose a username and password, or, if your server offers it, go on with
   an external provider such as Pocket ID and only choose a username. Their account gets the invited email
   address, joins the product with the invited role, and they are signed in right away.

An invitation link works once and expires after 7 days. If it was lost or has expired, choose **New Link** next to
the person under **Pending Invitations** on the same page: the old link stops working, and the 7 days start over.
The new link is shown to you, also if the first one was sent by email. Accounts created from an invitation never need an
administrator's approval.

If the administrator has enabled self-registration, people can also create an account themselves on the
sign-in page (**Register**) and then be added to the product by you. With moderation enabled, such an
account waits for an administrator's approval under `/admin/users` before it can sign in.

An administrator can also create accounts directly, for example for a whole team, with **Create User** under
`/admin/users`. They pass on the username and an initial password, and you then add the new users to the
product like any other. At the first sign-in Wiekko asks for that initial password once more and for a new
one of the user's own; nothing else is accessible before. The same happens after an administrator has set a
new password for someone.

A product can have **several owners**, for example co-owners or a deputy. To add one, choose the role
**Owner** when you add, invite or change a member; you stay an owner yourself. All owners have the same
rights, so each of them can also change or remove the others, or step down. The last owner can do neither
until someone else is an owner too.

To hand your ownership over in one step, use **Transfer Ownership** next to a member. They become an owner
and you become a developer. Any other owners stay.

## Describe the structure

Under **Structure** in the sidebar:

1. Create the **components** the product consists of.
2. Create **capabilities**, each under a component or at product level.
3. Optionally, lay out the roadmap as **milestones**.

The structure can grow over time; nothing else depends on it being complete.

## Fill the backlog and the test catalogue

- Write down the rules that always apply as **constraints**, and what the product must do as
  **requirements**, each with a definition of done. Link both to the capabilities they concern. See
  [Backlog](backlog.md).
- Describe how requirements are verified as **test cases**, linked to the requirements they cover. For
  automated tests, `wiekko test sync` can create the test cases from a test run instead; see
  [CI integration](../cli/ci-integration.md#setting-up).
- When it's time to test, run a **testing campaign**; see [Testing](testing.md).

## Your own account

Under your user menu:

- **Profile** (`/user/profile`): display name, email address, password, two-factor authentication,
  [notifications](concepts.md#notifications), theme, and a request to delete your account.
  If your server offers it, this is also where you connect an
  [external sign-in](#sign-in-through-an-external-provider).
- **API Tokens** (`/user/tokens`): personal access tokens for the [CLI](../cli/setup.md).

### Sign in through an external provider

If your administrator has set up a provider such as Pocket ID, the sign-in page has a button **Sign in with …**
next to username and password.

- **You already have an account:** connect it once. Sign in with your password, open your profile, enter your
  password in the provider's card and choose **Connect**. You sign in at the provider, come back to Wiekko, and
  can use the button from then on. Your password keeps working. Having the same email address at the provider
  does not connect anything by itself.
- **You are invited:** open the invitation and choose the provider there. You only pick a username.
- **You have no password** because you signed up through the provider: where Wiekko would ask others for their
  password, for example before it deletes your account, choose **Confirm with …** and sign in at the provider
  again. You then have five minutes. You can also set a password on your profile page.
- **Disconnect** on your profile page ends the connection. Set a password first if you have none: it would be
  your only way in.
