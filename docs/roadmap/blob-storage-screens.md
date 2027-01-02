# The storage screens

Every screen of [the storage layer](blob-storage.md), designed together in
step 8 so that the steps that build them fit. The clickable version, with
made-up data, is
[`web/prototypes/storage`](../../web/prototypes/storage/README.md). Where the
two differ, the prototype counts. Rules for all pages are in
[the web UI's shared parts](../ui.md).

## Where things are

**Storage** is a page under Data, between Databases and Registry. What is about
one app is on the app's own page, and the lists in Storage lead there.
**Buckets** is a page of its own, next to Storage.

| Address | Shows | Step |
| --- | --- | --- |
| `#/storage` | What needs someone, what comes back after a loss, what is kept where | 14, and each step adds its lines |
| `#/storage/destinations[/new\|/<name>\|/edit-…\|/remove-…]` | The places, what each can do, adding one | 14 |
| `#/storage/destinations/use-<what>` | Which place each kind of thing goes to, and moving it | 14, moving in 43 |
| `#/storage/backups` | Every app: newest backup, newest off its node | 14 |
| `#/apps/<app>/<env>/backups[/places\|/restore-<id>]` | One app's backups, in which places, restoring, also on another node | 14 |
| `#/storage/docktrine[/setup\|/kit\|/recover]` | Whether Docktrine's copy is safe and why, the kit, test restores, steps for the day the gateway is lost | 22 |
| the same page after a rebuild | New keys by node, what differs, what is left to do | 22 |
| every Storage page, shut out | Who took over and when, and nothing to press | 22 |
| `#/storage/sqlite` | Every app with SQLite files, and what was left behind | 30 |
| `#/apps/<app>/<env>/sqlite[/restore\|/move\|/lost]` | One app's files, going back, moving, what happens when its node is lost | 30 |
| `#/storage/cluster[/new\|/add\|/outside\|/restore\|/upgrade]` | What is at risk, nodes, the copy outside, upkeep, the engine and its licence | 39 |
| `#/storage/cluster/nodes/<node>[/drain\|/replace]` | One node, and how it reaches the others | 39 |
| `#/buckets[/new]` | Every bucket | 48 |
| `#/buckets/<name>[/files/<folders>[/-/<file>]]` | Its files, a folder at a time, uploads | 46, 48 |
| `#/buckets/<name>/access[/link\|/key]` | Linked apps and other keys, what this place can do | 48 |
| `#/buckets/<name>/settings[/public\|/rules\|/delete]` | Public address, limit, old files | 48 |

A tab is added with the step that builds it, not before. Each drawer has an
address, as on the other pages. Creating a cluster is a page, as creating a
database is.

## What was decided

- **"If you lose…"** is the heart of the overview: a node, the gateway, the
  cluster, the outside S3; what comes back, and what is missing at most. It
  goes by copies that were checked.
- **"Safe" is only said of Docktrine's own copy,** and the page lists the four
  things it takes, also when all hold.
- **A backup's two ages** are shown apart: the newest, and the newest off its
  node. The second is what counts when the node is gone.
- **One button for each problem,** which opens the place that solves it.
- **No copy outside the cluster** is a warning over the cluster's page that
  can't be put away.
- **Removing a destination and deleting a bucket** ask for the name to be
  typed. Deleting one backup, file or key asks once. What is kept for 7 days
  asks nothing extra.
- **Files are only downloaded,** never opened in Docktrine.
- **Words:** destination, copy, backup, kit, left behind. Not on screen: stream,
  gate, door, LTX, layout, scrub, drain. Garage's "metadata" is "the index".

## Parts

From `ui/` as they are: `PageHeader`, `Tabs`, `Summary`, `Readout`, `Section`,
`Facts`, `Fact`, `State`, `Items`, `Setting`, `Table`, `Cell`, `Drawer`,
`Choice`, `Segments`, `SearchBox`, `Steps`, `Checks`, `Progress`, `Lines`,
`TypeName`, `Alert`, `Empty`, `Loading`, `Button`.

New shared parts, in the prototype's `ui/`. The step that first needs one moves
it to `web/src/lib/components/ui` and adds it to `docs/ui.md`:

| Part | For | First in step |
| --- | --- | --- |
| `Fill` | How full something is, in words and as a bar | 14 |
| `Places` | The places a copy is in, each with its lamp | 14 |
| `Several` | As `Choice`, for more than one | 14 |
| `Moment` | A moment to go back to, over a bar of what there is. Takes over the bars of `databases/RestoreRange`, which also has gaps and snapshots | 25, 30 |
| `Once` | Secrets shown this once. Replaces `databases/NewPassword`'s | 48 |
| `Crumbs` | Where one is in a tree of folders | 46 |
| `Uploads` | Files on their way, each stopped or gone on with | 46 |

Shared within Storage: `S3Fields` (also for `databases/S3Form`, until step 41
takes that form's place), `Supports` (what a place can do, by trying it) and
`KeptTable` (what moves and restores left behind).

## What the API has to answer

Beyond the tables of [the design in
detail](blob-storage-details.md#tables):

- for each app, the newest backup and the newest off its node, without the
  page reading every backup
- for a destination, the size and number of objects that the database doesn't
  name
- for what was left behind, how much was written after the cut, or that it
  isn't known yet
- what comes back after each loss, worked out by the server, so that the CLI
  and MCP say the same
- what differs after a rebuild, and what a person chose about each

## What the user answered

On 2027-01-02, to the three questions of step 8. Everything else stays as
proposed. Until step 14 has changed the prototype to match, this counts where
the two differ.

1. **Buckets are a page of their own** under Data, next to Storage: people
   create, browse and link them, as they do databases. SQLite stays a tab of
   Storage, which then has six.
2. **"If you lose…" stays, right after what needs someone.** Its column "Then"
   is called "What happens", and a row that isn't fine gives the reason itself,
   such as "May not come back: the recovery kit is out of date", not "see what
   needs you".
3. **An app's Backups and SQLite stay two tabs.** SQLite is only there for an
   app that uses it.
