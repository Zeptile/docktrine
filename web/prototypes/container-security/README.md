# The web UI on a made-up install

The product's own web UI with a mock of its API behind it: a node and an app
in every situation of [container
security](../../../docs/plans/container-security.md#screens), most of which are
hard to bring about for real. Nothing in `web/src` imports it, and `npm run
build` leaves it out. Remove it when the milestone is done.

```sh
cd web && npm install
npx vite --config prototypes/container-security/vite.config.ts   # http://localhost:5180/#/security
```

What you change lasts until it's stopped. The cookie `view` picks another
install: `fine`, `empty`, `error`, `slow` (nodes never answer),
`long` (names), `up` (no node is away) or `viewer`.

| Path | Contents |
| --- | --- |
| `data.ts` | The nodes and apps |
| `mock.ts` | The API's answers about them. It prints what it was asked and doesn't have |
| `check.mjs` | With it running: every screen in light and dark at 1440, 820 and 390 pixels, then the drawers used as someone would. `screens`, `use` or a width runs a part; `SHOTS=<directory>` keeps pictures |
| `shots.mjs` | With it running: the user docs' pictures of security, into `docs/assets/screenshots`, or of the names it's given |

The scripts need Chromium and `playwright-core`, which isn't a dependency
here: set `PLAYWRIGHT` to the path of its `index.mjs`.
