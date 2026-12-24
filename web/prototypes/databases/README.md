# The database screens, as a prototype

Every screen of [managed databases](../../../docs/roadmap/managed-databases.md#screens)
with made-up data. It uses the product's own parts and styles, but isn't part
of it: nothing in `web/src` imports it, and `npm run build` leaves it out.
Remove it once the last screen is built.

```sh
cd web && npm install
npx vite --config prototypes/databases/vite.config.ts   # http://localhost:5179
```

`#/` lists every screen and situation. Buttons only say what they would do.

| Path | Contents |
| --- | --- |
| `data.ts` | A made-up database for each situation |
| `List`, `Create`, `Detail`, `DashboardCard` | The pages |
| `tabs` | What's in a database's page, each with its drawers |
| `parts` | Parts that `web/src/lib/components/ui` doesn't have yet; the rest moved there with the pages |
| `check.mjs` | With the prototype running: every screen in light and dark at 1440, 820 and 390 pixels, then the drawers used as someone would |
| `shots.mjs` | The same way, the pictures in the design |

The scripts need Chromium and `playwright-core`, which isn't a dependency
here: set `PLAYWRIGHT` to the path of its `index.mjs`.
