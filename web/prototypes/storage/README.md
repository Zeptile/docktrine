# The storage pages, before they're built

A clickable prototype of every screen of [the storage
layer](../../../docs/roadmap/blob-storage.md), with made-up data. What each
screen is for, and the parts it's made of, is in
[the storage screens](../../../docs/roadmap/blob-storage-screens.md). It uses
the product's sidebar, parts and styles, and no API. Nothing in `web/src`
imports it, and `npm run build` leaves it out.

```sh
cd web && npm install
npx vite build --config prototypes/storage/vite.config.ts   # one file: prototypes/storage/dist/index.html
npx vite --config prototypes/storage/vite.config.ts         # or http://localhost:5181
```

The bar at the bottom is the prototype's own: it picks the install, light or
dark, and a phone's width. What you change lasts until a reload. In "Add a
destination", a key or address with `wrong` in it is refused, and an upload
with `broken` in its name stops half way.

| Path | Contents |
| --- | --- |
| `model.ts` | What the pages show. Close to the design's tables |
| `data.ts` | The installs: some trouble, all fine, one machine, just rebuilt, shut out, and others |
| `store.svelte.ts` | The install on screen, and what its states are called |
| `pages/` | The screens |
| `ui/` | The new shared parts. They move to `src/lib/components/ui` with the first step that needs them |
| `check.mjs` | Every screen in light and dark at 1440, 820 and 390 pixels, then used as someone would. `AT=file://…/dist/index.html` checks the built file |

`check.mjs` needs Chromium and `playwright-core`, which isn't a dependency
here: set `PLAYWRIGHT` to the path of its `index.mjs`.

The last step that builds these screens removes this folder.
