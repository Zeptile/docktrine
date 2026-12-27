# The firewall's suggestions, as a prototype

The screens of [firewall exceptions](../../../docs/plans/firewall-exceptions.md#screens),
in the product's own web UI on a made-up install. They're made of the shared
components, but aren't in the product: `web/src` is as it was, and
`vite.config.ts` adds the lines its pages need as they're loaded.

```sh
cd web && npm install
npx vite --config prototypes/firewall-suggestions/vite.config.ts   # http://localhost:5187/#/firewall/suggestions
```

Where to look:

| Address | Shows |
| --- | --- |
| `#/firewall/suggestions` | Every route's. Open one of shop's for the lines to copy, `/api/posts/` for a custom route's form, any for **Not ours…** |
| `#/apps/shop/production/firewall` | An environment's own |
| `#/apps/blog/production/firewall`, `#/apps/notes/production/firewall` | Nothing to suggest, and a firewall that's off |

What you change lasts until it's stopped. For another install, set the cookie
`view` in the browser's console (`document.cookie = "view=old"`) and reload:
`old` (a gateway that sends no evidence), `empty` (nothing to suggest), `quiet`
(nothing matched), `off`, `error` (one route can't be judged), `slow`, `long`
(names) or `viewer`. `view=` goes back.

`check.mjs`, with it running, checks every screen in light and dark at 1440,
820 and 390 pixels, then uses them as someone would. Like
[container-security](../container-security/README.md)'s, which it shares the
browser and the rest of the mock with, it needs Chromium and `PLAYWRIGHT`.
