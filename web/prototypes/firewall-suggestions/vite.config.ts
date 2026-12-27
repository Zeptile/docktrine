// The product's own app with these screens put into its pages, and mock.ts
// in place of its API. web/src stays as it is: the lines step 10 adds to the
// pages are added here, as they're loaded.
import { defineConfig, type Plugin } from "vite";
import autoprefixer from "autoprefixer";
import path from "path";
import tailwindcss from "tailwindcss";
import base from "../../vite.config";
import tailwind from "../../tailwind.config";
import { api } from "../container-security/vite.config";

const web = path.resolve(import.meta.dirname, "../..");
const here = "/prototypes/firewall-suggestions";

// Each line it's put beside, and what the two become
const edits: Record<string, [string, string][]> = {
  "Firewall.svelte": [
    [`  import EventLog from "./firewall/EventLog.svelte";`, `  import EventLog from "./firewall/EventLog.svelte";
  import Suggestions from "${here}/Suggestions.svelte";
  import { likely, loadAll, type Loaded } from "${here}/suggestions";`],
    [`  onMount(() => {\n    load();`, `  // Judging isn't free: as the page opens and after a change, not with the counts
  let suggested = $state<Loaded | null>(null);
  let suggestError = $state<string | null>(null);
  async function loadSuggested() {
    try {
      suggested = await loadAll();
      suggestError = null;
    } catch (e) {
      suggestError = e instanceof ApiError ? e.message : "Couldn't load the suggestions";
    }
  }

  onMount(() => {
    loadSuggested();
    load();`],
    [`tab === "events" ||`, `tab === "events" || tab === "suggestions" ||`],
    [`    { id: "patches", label: "Virtual patches"`, `    { id: "suggestions", label: "Suggestions", href: "#/firewall/suggestions", count: likely(suggested) },
    { id: "patches", label: "Virtual patches"`],
    [`  {:else if active === "bans" && settings}`, `  {:else if active === "suggestions"}
    {#if suggestError}<Alert>{suggestError}</Alert>{:else}<Suggestions loaded={suggested} {routes} base="#/firewall/suggestions" {query} off={!!settings && modes.every((m) => m === "off")} onchange={() => { load(); loadSuggested(); }} />{/if}
  {:else if active === "bans" && settings}`],
  ],
  "firewall/RouteFirewall.svelte": [
    [`whitespace-nowrap">All its events</a>`, `whitespace-nowrap">All its events</a>
        {#if fw && fw.mode !== "off"}<a href="#/firewall/suggestions?route={route.id}" class="text-link hover:underline ml-2 whitespace-nowrap">Suggestions</a>{/if}`],
  ],
  "EnvironmentDetail.svelte": [
    [`  import ModeBadge from "./firewall/ModeBadge.svelte";`, `  import ModeBadge from "./firewall/ModeBadge.svelte";
  import EnvFirewall from "${here}/EnvFirewall.svelte";
  import { likely, loadOne, type Loaded } from "${here}/suggestions";`],
    [`    { id: "security", label: "Security" },`, `    ...(detail?.firewall ? [{ id: "firewall", label: "Firewall", count: likely(suggested) }] : []),
    { id: "security", label: "Security" },`],
    [`  let error: string | null = null;`, `  let error: string | null = null;
  // Once for each route, not each time the page asks again
  let suggested: Loaded | null = null;
  let suggestedOf = 0;
  $: if (detail?.firewall && detail.firewall.route_id !== suggestedOf) loadSuggested(detail.firewall.route_id);
  async function loadSuggested(route: number) {
    suggestedOf = route;
    suggested = await loadOne(route, \`\${app}/\${env}\`);
  }`],
    [`class="text-link hover:underline">Events</a>{/if}`, `class="text-link hover:underline">Events</a>{/if}
            {#if likely(suggested)}<a href="{base}/firewall" class="text-link hover:underline" data-testid="env-suggestions">{likely(suggested)} suggestion{likely(suggested) === 1 ? "" : "s"}</a>{/if}`],
    [`  {:else if activeTab === "security"}`, `  {:else if activeTab === "firewall" && detail.firewall}
    <EnvFirewall firewall={detail.firewall} loaded={suggested} base="{base}/firewall" {query} file={current?.spec?.origin !== "ui"} onchange={() => detail?.firewall && loadSuggested(detail.firewall.route_id)} />
  {:else if activeTab === "security"}`],
  ],
};

const pages = (): Plugin => ({
  name: "suggestions-in-pages",
  enforce: "pre",
  transform(code, id) {
    const page = Object.keys(edits).find((p) => id === path.join(web, "src/lib/components", p));
    if (!page) return;
    for (const [line, both] of edits[page]) {
      if (code.split(line).length !== 2) throw new Error(`${page} changed: "${line.trim()}" has to be in it once`);
      code = code.replace(line, () => both);
    }
    return code;
  },
});

const src = (glob: string) => path.join(web, glob);
export default defineConfig({
  ...base, root: web,
  plugins: [pages(), ...(base.plugins ?? []), api(`${here}/mock.ts`)],
  resolve: { alias: { $lib: src("src/lib") } },
  css: { postcss: { plugins: [tailwindcss({ ...tailwind, content: [src("index.html"), src("src/**/*.{svelte,ts}"), src("prototypes/firewall-suggestions/*.svelte")] }), autoprefixer()] } },
  server: { port: 5187 },
});
