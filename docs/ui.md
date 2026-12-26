# The web UI's shared parts

How a page of the web UI is put together, for whoever changes one. Pages are
built from the parts in `web/src/lib/components/ui` and the classes in
`web/src/app.css`. A part that is missing is added there, not made in a page:
copied markup is how the pages came to differ.

`web/src/lib/ui.test.ts` checks the pages that are on these parts: Routes,
Firewall, Network, Security, Access, Databases and Registry. Add a page to it when you move or
write one. The others still have markup of their own.

## A page, from the top

| Part | For |
|---|---|
| `PageHeader` | The page's name, one or two sentences, and its buttons, the main one last. `back` and `light` are for a page under another, such as one route |
| `Summary`, `Readout` | Up to four numbers that sum the page up, on a plate under the header; each can be a link to what it counts. One that isn't known has no `value`, and says why in `of` |
| `Tabs` | Names and maybe a count, no icons. Each tab has its own address |
| `Section` | A titled part, with an optional `lead` under the title and small buttons beside it. `level={3}` in a drawer |
| `Facts`, `Fact` | The plate at the top of a detail page: up to four things about it now. `bare` in a drawer |
| `State` | A lamp with a word, coloured when it isn't fine, and maybe a second line. The levels are in `ui/state.ts`, for a lamp alone too |
| `Progress` | A change that's running, over the tabs of what it changes: its steps and its log |
| `Setting` | One setting on a plate: what it is now, what that means, and a small button to change it |
| `FormSection` | Settings filled in on the page: fields in two columns on a plate, buttons at the end |
| `Checks` | What was checked before a change, or what goes and stays with it |
| `Items` | What needs someone, a line each with the button that goes there. The `Item`s are in `ui/state.ts` |
| `Findings` | What the checks of a machine found, worst first, with what to do. The fine ones are folded, what isn't known never is |
| `Lines` | Lines for a file, such as `docktrine.yaml`, to copy |
| `Choice` | One of a few that need a sentence each, the safe one selected. Short ones are `Segments`, up to five; more are a `select` |
| `Steps` | What a change will do, in order, with how long it takes something away. Or what someone does themselves, each with its `command` to copy |
| `TypeName` | Type the name to go on, for what can't be undone |
| `Table`, `Cell` | Any list with columns |
| `Empty` | Nothing to show |
| `Drawer` | One item's details, or a form that adds or changes one, over the page. Its buttons are `actions`, the main one last |
| `Range` | How far back a section's charts go, beside its title |
| `Alert`, `Loading` | What went wrong, and waiting |
| `Button` | Also for links that look like one: give it an `href` |

Sections are 2rem apart: put them in a `space-y-8`. A drawer among them goes
outside of it, or it gets the space too.

## Tables

```svelte
<Table columns={[
  { id: "name", label: "Name" },
  { id: "state", label: "State", card: "corner" },
  { id: "from", label: "Connects from", wide: true },
  { id: "size", label: "Size", align: "right" },
  { id: "actions", label: "Actions", quiet: true },
]}>
  {#each rows as r (r.id)}
    <tr>
      <Cell col="name">{r.name}</Cell>
      …
      <Cell col="actions"><div class="row-actions"><Button size="sm" variant="ghost">Remove</Button></div></Cell>
    </tr>
  {/each}
</Table>
```

Under 44rem of its own width, so on phones, tablets and in drawers, each row
becomes a card. Its title is the first column (or the one with `title`), and
every other cell is a line with the column's label. In `columns`:

- `card: "corner"` puts a cell beside the title, usually the state; one per
  table. `"plain"` leaves out its label, `"hide"` the cell.
- `wide` leaves a column out between 44 and 56rem. Cards show it.
- `quiet` keeps the label for screen readers, as over buttons.
- `head` replaces the label, such as with a checkbox for every row, and stays
  above the cards.

A cell with nothing in it isn't shown on a card. Something with the class
`cards-only` is only shown on cards. `bare` leaves out the plate, for a table
in a panel that has one. Don't hide cells by the window's width (`md:`): the
table goes by its own.

The roles' matrix (`access/Roles.svelte`) isn't a list and has its own table.

## Empty states

- **A page or tab with nothing yet:** `<Empty title="No nodes yet" icon={…}>`,
  a plate with what would be here and, if there is one, the button that adds
  the first.
- **A list inside a page, or one the filters emptied:** `<Empty>` without a
  title, a line of text.

## Text sizes

| Size | Class | For |
|---|---|---|
| 32px slab | `page-title` | The page's name |
| 25.6px slab | `figure` | Numbers that sum up |
| 20px slab | `text-xl` | A drawer's name |
| 18px slab | `section-title` | A section's title |
| 15px | none, the default | The sentence under the page's name |
| 14px | `text-sm` | Text, fields, buttons, tabs; semibold for a plate's title |
| 13px | `text-[13px]` | Tables, small buttons, a plate's text; `hint` under a field |
| 12px | `text-[12px]` | The second line of a cell, counts, chips |
| 11px | `smallcaps` | What a column or number is, in spaced capitals; `text-[11px]` in a badge |

Nothing in between. Names, addresses, versions and commands are `font-mono`,
at the size around them.

## Forms

`label` over a field, `input` on it, `hint` under it. The button that submits
is last, on the right, with Cancel or Reset as an `outline` before it. While
it works it says so, with an ellipsis: "Saving…".

What one should know but isn't asked is a `footnote` under the fields. Why it
was refused is an `Alert` after that, the last thing before the buttons.

`copy(text, "the address")` in `$lib/copy.ts` copies, and says that it did.

## Long names

Names, addresses and messages can be long, and on a phone there is no
hovering to read the rest: let them break (`[overflow-wrap:anywhere]`) rather
than cut them off. `PageHeader`, `Drawer`, `Setting` and cards do. Unlike
`break-all`, it breaks a word only if it doesn't fit, and lets a table's
column get narrower.

## Before opening a pull request

Look at the page in light and dark, at 1440, 820 and 390 pixels wide, with
data, without, with very long names and with an API that fails, beside one
that is on these parts already.
