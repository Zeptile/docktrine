# The security screens, as a prototype

Every screen of [container security](../../../docs/plans/container-security.md#screens)
with made-up data. It uses the product's own parts and styles, but isn't part
of it: nothing in `web/src` imports it, and `npm run build` leaves it out.
Remove it once the last screen is built.

```sh
cd web && npm install
npx vite --config prototypes/container-security/vite.config.ts   # http://localhost:5180
```

`#/` lists every screen and situation. Buttons only say what they would do.

| Path | Contents |
| --- | --- |
| `data.ts` | A made-up node and app for each situation, in the API's shapes |
| `security.ts` | What the screens say about them, with nothing made up |
| `Overview`, `Machine`, `Environment`, `Configure` | The pages |
| `Elsewhere` | The lines other pages get |
| `drawers`, `parts` | The drawers, and parts that `web/src/lib/components/ui` doesn't have yet |
| `check.mjs` | With the prototype running: every screen in light and dark at 1440, 820 and 390 pixels, then the drawers used as someone would. `screens` or `use` runs one half |
| `shots.mjs` | The same way, the pictures in the design |

The scripts need Chromium and `playwright-core`, which isn't a dependency
here: set `PLAYWRIGHT` to the path of its `index.mjs`.
