// The product's own app, with mock.ts in place of its API. A browser session
// has data of its own: the cookie "mock" names it, "view" the situation.
import { defineConfig, type Plugin } from "vite";
import { createReadStream, existsSync } from "fs";
import path from "path";
import base from "../../vite.config";

const web = path.resolve(import.meta.dirname, "../..");
type Mock = ReturnType<typeof import("./mock").mock>;

// module: the mock, from web/ on. firewall-suggestions has one of its own
export const api = (module: string): Plugin => ({
  name: "mock-api",
  configureServer(server) {
    const sessions = new Map<string, Mock>();
    server.middlewares.use("/api", async (req, res) => {
      // The guides, as they are in the repository
      const guide = path.join(web, "..", path.normalize(decodeURIComponent((req.url ?? "").replace(/^\/docs/, "").split("?")[0])));
      if (req.url?.startsWith("/docs/") && /\.(md|png|svg)$/.test(guide) && existsSync(guide)) {
        if (guide.endsWith(".svg")) res.setHeader("Content-Type", "image/svg+xml");
        return void createReadStream(guide).pipe(res);
      }
      const cookies = Object.fromEntries((req.headers.cookie ?? "").split("; ").map((c) => c.split("=")));
      const key = `${cookies.mock ?? ""} ${cookies.view ?? ""}`;
      try {
        if (!sessions.has(key)) sessions.set(key, ((await server.ssrLoadModule(module)) as typeof import("./mock")).mock(cookies.view ?? ""));
        let text = "";
        for await (const part of req) text += part;
        const url = new URL(req.url ?? "/", "http://mock");
        const a = sessions.get(key)!(req.method ?? "GET", url.pathname, url.searchParams, text ? JSON.parse(text) : undefined);
        if (a === "never") return;
        if (!a) console.log(`not mocked: ${req.method} ${url.pathname}`);
        res.statusCode = a?.status ?? 404;
        res.setHeader("Content-Type", "application/json");
        res.end(a?.body === undefined ? (a ? "" : '{"error":"not mocked"}') : JSON.stringify(a.body));
      } catch (e) {
        console.log(e);
        res.statusCode = 500;
        res.end('{"error":"the mock failed"}');
      }
    });
  },
});

export default defineConfig({ ...base, root: web, plugins: [...(base.plugins ?? []), api("/prototypes/container-security/mock.ts")], resolve: { alias: { $lib: path.join(web, "src/lib") } }, server: { port: 5180 } });
