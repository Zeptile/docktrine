<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type LBRoute, type LBStatus, type LBConfigVersion, type RoutePlan, type RouteTest } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { canEverywhere } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import Drawer from "./ui/Drawer.svelte";
  import { Plus, Pencil, Trash2, LoaderCircle, Search, Undo2, Play, ArrowRightLeft } from "lucide-svelte";

  let routes = $state<LBRoute[] | null>(null);
  let status = $state<LBStatus | null>(null);
  let history = $state<LBConfigVersion[]>([]);
  let error = $state<string | null>(null);
  let manage = $derived($canEverywhere("routes.manage"));

  // Test a URL
  let testURL = $state("");
  let testing = $state(false);
  let tested = $state<RouteTest | null>(null);

  // The add/edit form
  type Form = {
    id?: number;
    name: string;
    hostnames: string;
    backends: string;
    paths: string;
    tls: string;
    enabled: boolean;
    websockets: boolean;
    hsts: boolean;
    authUser: string;
    authPassword: string;
    hadAuth: boolean;
    allowIPs: string;
    priority: number;
  };
  let form = $state<Form | null>(null);
  let editing = $state<LBRoute | null>(null);
  let plan = $state<RoutePlan | null>(null);
  let saving = $state(false);
  let formError = $state<string | null>(null);

  // Comparing two config versions
  let compare = $state<{ a: number; b: number; lines: { kind: " " | "+" | "-"; text: string }[] } | null>(null);

  onMount(load);

  async function load() {
    try {
      routes = await api.routes.list();
      if (manage) {
        [status, history] = await Promise.all([api.lb.status(), api.lb.history(30)]);
      }
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the routes";
    }
  }

  const sourceLabel: Record<string, string> = {
    generated: "app",
    custom: "custom",
    imported: "imported",
    system: "Docktrine",
  };

  function targets(r: LBRoute) {
    const paths = r.match.path_prefixes?.length ? r.match.path_prefixes : [""];
    return r.hostnames.flatMap((h) => paths.map((p) => h + p));
  }

  function to(r: LBRoute) {
    if (r.options.redirect) return `redirect to ${r.options.redirect.to}`;
    return r.backends.map((b) => b.address).join(", ");
  }

  const lines = (s: string) => s.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);

  function openForm(r?: LBRoute) {
    editing = r ?? null;
    plan = null;
    formError = null;
    const auth = r?.options.basic_auth?.[0];
    form = {
      id: r?.id,
      name: r?.name ?? "",
      hostnames: r?.hostnames.join("\n") ?? "",
      backends: r?.backends.map((b) => b.address).join("\n") ?? "",
      paths: r?.match.path_prefixes?.join("\n") ?? "",
      tls: r?.tls ?? "auto",
      enabled: r?.enabled ?? true,
      websockets: r?.options.websockets !== false,
      hsts: r?.options.hsts !== false,
      authUser: auth?.username ?? "",
      authPassword: "",
      hadAuth: !!auth,
      allowIPs: r?.options.allow_ips?.join("\n") ?? "",
      priority: r?.priority ?? 0,
    };
  }

  function toRoute(f: Form): Partial<LBRoute> {
    // Keep the options the form doesn't show
    const options: LBRoute["options"] = { ...(editing?.options ?? {}) };
    options.websockets = f.websockets ? undefined : false;
    options.hsts = f.hsts ? undefined : false;
    options.allow_ips = lines(f.allowIPs);
    options.basic_auth = f.authUser ? [{ username: f.authUser, password: f.authPassword || undefined }] : undefined;
    return {
      id: f.id,
      name: f.name.trim() || lines(f.hostnames)[0] || "",
      kind: "http",
      hostnames: lines(f.hostnames),
      backends: lines(f.backends).map((address) => ({ address })),
      match: { ...(editing?.match ?? {}), path_prefixes: lines(f.paths) },
      tls: f.tls,
      enabled: f.enabled,
      priority: Number(f.priority) || 0,
      options,
    };
  }

  // First a dry run, shown in the form; then the same route for real
  async function submit() {
    if (!form) return;
    saving = true;
    formError = null;
    try {
      const dry = !plan;
      const p = await api.routes.save(toRoute(form), dry);
      if (dry) {
        plan = p;
      } else {
        form = null;
        toast(p.loaded ? `Route ${p.route?.name} is live` : `Route ${p.route?.name} saved; the load balancer will load it when it can`);
        await load();
      }
    } catch (e) {
      plan = null;
      formError = e instanceof ApiError ? e.message : "Couldn't save the route";
    } finally {
      saving = false;
    }
  }

  async function remove(r: LBRoute) {
    let p: RoutePlan;
    try {
      p = await api.routes.remove(r.id, true);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't delete the route", "error");
      return;
    }
    const ok = await confirmAction({
      title: `Delete route ${r.name}?`,
      message: `${r.hostnames.join(", ")}${p.warning ? `: ${p.warning}` : ""}.`,
      confirmLabel: "Delete route",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.routes.remove(r.id);
      toast(`Deleted route ${r.name}`);
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't delete the route", "error");
    }
  }

  async function test() {
    if (!testURL.trim()) return;
    testing = true;
    try {
      tested = await api.routes.test(testURL.trim());
    } catch (e) {
      tested = null;
      toast(e instanceof ApiError ? e.message : "Couldn't test the URL", "error");
    } finally {
      testing = false;
    }
  }

  async function revert(v: LBConfigVersion) {
    const ok = await confirmAction({
      title: `Revert to version ${v.id}?`,
      message: "The load balancer loads that config and stays on it: route changes wait until you resume.",
      confirmLabel: "Revert",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.lb.revert(v.id);
      toast(`Reverted to version ${v.id}`);
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't revert", "error");
    }
  }

  async function resume() {
    try {
      status = await api.lb.resume();
      toast("Resumed: the load balancer runs what the routes say");
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't resume", "error");
    }
  }

  // A line diff of two versions' configs, pretty-printed
  async function diff(a: number, b: number) {
    try {
      const [va, vb] = await Promise.all([api.lb.version(a), api.lb.version(b)]);
      const pretty = (v: LBConfigVersion) => JSON.stringify(JSON.parse(v.config_json || "{}"), null, 2).split("\n");
      compare = { a, b, lines: lineDiff(pretty(va), pretty(vb)) };
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't load the versions", "error");
    }
  }

  function lineDiff(x: string[], y: string[]) {
    const n = x.length, m = y.length;
    const lcs: number[][] = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0));
    for (let i = n - 1; i >= 0; i--)
      for (let j = m - 1; j >= 0; j--)
        lcs[i][j] = x[i] === y[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
    const out: { kind: " " | "+" | "-"; text: string }[] = [];
    let i = 0, j = 0;
    while (i < n || j < m) {
      if (i < n && j < m && x[i] === y[j]) out.push({ kind: " ", text: x[i++] }), j++;
      else if (j < m && (i >= n || lcs[i][j + 1] >= lcs[i + 1][j])) out.push({ kind: "+", text: y[j++] });
      else out.push({ kind: "-", text: x[i++] });
    }
    // Only the changes, with two lines around each
    return out.filter((_, k) => out.slice(Math.max(0, k - 2), k + 3).some((o) => o.kind !== " "));
  }

  const modeText: Record<string, string> = {
    off: "Off: NPM serves everything",
    live: "Live",
    paused: "Paused: route changes wait until you resume",
    reverted: "Reverted to an older config: route changes wait until you resume",
    safe: "Safe mode: only Docktrine's own routes are served",
  };
</script>

<header class="flex flex-wrap items-end justify-between gap-4 mb-8">
  <div>
    <h1 class="page-title">Routes</h1>
    <p class="text-muted-foreground mt-1.5">
      Which hostnames the load balancer sends where: apps' routes from their deploys, Docktrine's own, and custom routes to anything else.
    </p>
  </div>
  {#if manage}
    <div class="flex gap-2">
      <a href="#/routes/migrate" class="h-10 px-4 inline-flex items-center gap-2 rounded-md border border-input bg-card text-sm hover:bg-muted [&_svg]:size-4">
        <ArrowRightLeft /> Migrate from NPM
      </a>
      <Button onclick={() => openForm()}><Plus /> Add a route</Button>
    </div>
  {/if}
</header>

{#if error}
  <Alert>{error}</Alert>
{:else if !routes}
  <Loading />
{:else}
  {#if status}
    <div class="mb-6 flex flex-wrap items-center gap-x-6 gap-y-2 text-sm" data-testid="lb-status">
      <span><span class="text-muted-foreground">Load balancer:</span> <strong>{modeText[status.mode] ?? status.mode}</strong></span>
      <span><span class="text-muted-foreground">New deploys go to:</span> {status.router === "lb" ? "the load balancer" : "NPM"}</span>
      {#if status.npm}<span><span class="text-muted-foreground">NPM behind it at:</span> <span class="font-mono text-[13px]">{status.npm}</span></span>{/if}
      {#if status.mode !== "off"}
        <span class={status.in_sync ? "text-success" : "text-warning"}>{status.in_sync ? "Running what the routes say" : "Not running what the routes say yet"}</span>
      {/if}
    </div>
    {#if status.mode === "paused" || status.mode === "reverted" || status.mode === "safe"}
      <Alert kind="warning" class="mb-6">
        <span class="flex-1">{modeText[status.mode]}.</span>
        <Button size="sm" variant="outline" onclick={resume}><Play /> Resume</Button>
      </Alert>
    {/if}
    {#if status.error}<Alert class="mb-6">{status.error}</Alert>{/if}
  {/if}

  <form class="mb-8 flex flex-wrap gap-2 items-center" onsubmit={(e) => { e.preventDefault(); test(); }}>
    <label for="test-url" class="text-sm font-medium">Test a URL</label>
    <input id="test-url" bind:value={testURL} class="input font-mono flex-1 min-w-[16rem]" placeholder="https://nas.example.com/photos" autocomplete="off" spellcheck="false" />
    <Button variant="outline" type="submit" disabled={testing}>
      {#if testing}<LoaderCircle class="animate-spin" />{:else}<Search />{/if} Test
    </Button>
    {#if tested}
      <p class="basis-full text-sm" data-testid="test-result">
        {#if tested.route}
          <span class="font-mono">{tested.hostname}{tested.path}</span> → route <strong>{tested.route.name}</strong>
          ({sourceLabel[tested.route.source]}) → <span class="font-mono">{to(tested.route)}</span>.
          <span class="text-muted-foreground">Because: {tested.why}.</span>
        {:else}
          <span class="font-mono">{tested.hostname}{tested.path}</span>: {tested.why}.
        {/if}
      </p>
    {/if}
  </form>

  {#if routes.length === 0}
    <p class="text-sm text-muted-foreground">No routes yet. Apps get theirs when they're deployed through the load balancer.</p>
  {:else}
    <div class="riveted overflow-x-auto relative">
      <table class="w-full text-sm" data-testid="routes">
        <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
          <tr class="border-b">
            <th class="font-medium px-4 py-2.5">Route</th>
            <th class="font-medium px-3 py-2.5">Hostnames</th>
            <th class="font-medium px-3 py-2.5">Sends to</th>
            <th class="font-medium px-3 py-2.5">TLS</th>
            <th class="font-medium px-3 py-2.5">State</th>
            <th class="px-3 py-2.5"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          {#each routes as r (r.id)}
            <tr class="border-b last:border-0 align-top">
              <td class="px-4 py-3">
                <span class="font-semibold">{r.name}</span>
                <span class="block text-[12px] text-muted-foreground">
                  {#if r.source === "generated" && r.app}
                    <a href="#/apps/{encodeURIComponent(r.app)}/{encodeURIComponent(r.env ?? '')}" class="text-link hover:underline">app {r.app}/{r.env}</a>
                  {:else}{sourceLabel[r.source]}{/if}
                </span>
              </td>
              <td class="px-3 py-3 font-mono text-[13px]">
                {#each targets(r) as t}<span class="block">{t}</span>{/each}
              </td>
              <td class="px-3 py-3 font-mono text-[13px] break-all">{to(r)}</td>
              <td class="px-3 py-3 text-[13px]">{r.tls}</td>
              <td class="px-3 py-3 text-[13px] whitespace-nowrap">
                {#if r.enabled}<span class="text-success">on</span>{:else}<span class="text-muted-foreground" title="Imported routes stay off until their hostnames move">off</span>{/if}
              </td>
              <td class="px-3 py-2.5">
                {#if manage && (r.source === "custom" || r.source === "imported")}
                  <div class="flex items-center justify-end gap-1">
                    <Button size="icon" variant="ghost" class="h-8 w-8" title="Edit {r.name}" aria-label="Edit {r.name}" onclick={() => openForm(r)}><Pencil /></Button>
                    <Button size="icon" variant="ghost" class="h-8 w-8 hover:text-destructive" title="Delete {r.name}" aria-label="Delete {r.name}" onclick={() => remove(r)}><Trash2 /></Button>
                  </div>
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}

  {#if manage && history.length}
    <section class="mt-10">
      <h2 class="section-title mb-3">History</h2>
      <p class="text-sm text-muted-foreground mb-3">Every config loaded into the load balancer. Revert loads an older one and pauses route changes until you resume.</p>
      <div class="riveted overflow-x-auto relative">
        <table class="w-full text-sm" data-testid="history">
          <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
            <tr class="border-b">
              <th class="font-medium px-4 py-2.5">Version</th>
              <th class="font-medium px-3 py-2.5">Cause</th>
              <th class="font-medium px-3 py-2.5">Result</th>
              <th class="font-medium px-3 py-2.5">When</th>
              <th class="px-3 py-2.5"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            {#each history as v, i (v.id)}
              <tr class="border-b last:border-0 align-top">
                <td class="px-4 py-2.5 font-mono">{v.id}{#if status?.pinned?.id === v.id} <span class="text-warning font-sans text-[12px]">(pinned)</span>{/if}</td>
                <td class="px-3 py-2.5 font-mono text-[13px]">{v.cause}</td>
                <td class="px-3 py-2.5 text-[13px]">
                  {#if v.accepted === true}<span class="text-success">accepted</span>
                  {:else if v.accepted === false}<span class="text-destructive" title={v.error}>refused</span>
                  {:else}<span class="text-muted-foreground" title={v.error}>no answer</span>{/if}
                </td>
                <td class="px-3 py-2.5 text-[13px] whitespace-nowrap" title={new Date(v.created_at).toLocaleString()}>{timeAgo(v.created_at)}</td>
                <td class="px-3 py-2">
                  <div class="flex items-center justify-end gap-1">
                    {#if history[i + 1]}
                      <Button size="sm" variant="ghost" onclick={() => diff(history[i + 1].id, v.id)}>Changes</Button>
                    {/if}
                    {#if v.accepted && i > 0}
                      <Button size="sm" variant="ghost" onclick={() => revert(v)}><Undo2 /> Revert</Button>
                    {/if}
                  </div>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>
  {/if}
{/if}

<Drawer open={!!compare} title={compare ? `Version ${compare.a} → ${compare.b}` : ""} subtitle="The lines that changed in the config" onclose={() => (compare = null)}>
  {#if compare}
    {#if compare.lines.length === 0}
      <p class="text-sm text-muted-foreground">The two configs are the same.</p>
    {:else}
      <pre class="text-[12px] leading-5 overflow-x-auto" data-testid="diff">{#each compare.lines as l}<span class="block {l.kind === '+' ? 'text-success bg-success/[0.07]' : l.kind === '-' ? 'text-destructive bg-destructive/[0.07]' : 'text-muted-foreground'}">{l.kind} {l.text}</span>{/each}</pre>
    {/if}
  {/if}
</Drawer>

<Drawer open={!!form} title={form?.id ? `Edit ${editing?.name}` : "Add a route"} subtitle="For anything that isn't a Docktrine app: a NAS, Home Assistant, another server" onclose={() => (form = null)}>
  {#if form}
    <form id="route-form" class="space-y-4" onsubmit={(e) => { e.preventDefault(); submit(); }} oninput={() => (plan = null)}>
      <div>
        <label class="label" for="r-hosts">Hostnames</label>
        <textarea id="r-hosts" bind:value={form.hostnames} class="input font-mono h-20 py-2" placeholder={"nas.example.com\n*.lab.example.com"} spellcheck="false"></textarea>
      </div>
      <div>
        <label class="label" for="r-backends">Backends (host:port)</label>
        <textarea id="r-backends" bind:value={form.backends} class="input font-mono h-16 py-2" placeholder="192.168.1.20:5000" spellcheck="false"></textarea>
      </div>
      <div class="grid grid-cols-2 gap-3">
        <div>
          <label class="label" for="r-name">Name</label>
          <input id="r-name" bind:value={form.name} class="input" placeholder="The first hostname" />
        </div>
        <div>
          <label class="label" for="r-tls">TLS</label>
          <select id="r-tls" bind:value={form.tls} class="input">
            <option value="auto">Automatic certificate</option>
            <option value="none">None (plain HTTP)</option>
            {#if form.tls.startsWith("certificate:")}<option value={form.tls}>{form.tls}</option>{/if}
          </select>
        </div>
      </div>
      <div>
        <label class="label" for="r-paths">Path prefixes (optional)</label>
        <textarea id="r-paths" bind:value={form.paths} class="input font-mono h-14 py-2" placeholder="Every path" spellcheck="false"></textarea>
      </div>
      <div class="grid grid-cols-2 gap-3">
        <div>
          <label class="label" for="r-user">Basic auth user (optional)</label>
          <input id="r-user" bind:value={form.authUser} class="input" autocomplete="off" />
        </div>
        <div>
          <label class="label" for="r-pass">Password</label>
          <input id="r-pass" type="password" bind:value={form.authPassword} class="input" autocomplete="new-password"
            placeholder={form.hadAuth ? "Unchanged" : ""} />
        </div>
      </div>
      <div>
        <label class="label" for="r-allow">Only from these addresses (optional)</label>
        <textarea id="r-allow" bind:value={form.allowIPs} class="input font-mono h-14 py-2" placeholder="192.168.1.0/24" spellcheck="false"></textarea>
      </div>
      <div class="flex flex-wrap gap-x-6 gap-y-2 text-sm">
        <label class="flex items-center gap-2"><input type="checkbox" bind:checked={form.enabled} class="accent-[rgb(var(--brass))]" /> Enabled</label>
        <label class="flex items-center gap-2"><input type="checkbox" bind:checked={form.websockets} class="accent-[rgb(var(--brass))]" /> WebSockets</label>
        <label class="flex items-center gap-2"><input type="checkbox" bind:checked={form.hsts} class="accent-[rgb(var(--brass))]" /> HSTS</label>
        <label class="flex items-center gap-2">Priority <input type="number" bind:value={form.priority} class="input h-8 w-20" /></label>
      </div>
      {#if formError}<Alert>{formError}</Alert>{/if}
      {#if plan}
        <Alert kind="success">
          <div data-testid="plan">
            {#if plan.action === "none"}Nothing changes.
            {:else}This {plan.action === "create" ? "creates" : "changes"} route <strong>{plan.route?.name}</strong>: {plan.route ? targets(plan.route).join(", ") : ""} → {plan.route ? to(plan.route) : ""}.{/if}
            {#if plan.certificates?.length}<br />Caddy requests certificates for {plan.certificates.join(", ")}.{/if}
            {#if plan.route && !plan.route.enabled}<br />It's off: nothing is served until it's enabled.{/if}
          </div>
        </Alert>
      {/if}
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={() => (form = null)}>Cancel</Button>
      <Button type="submit" form="route-form" disabled={saving || plan?.action === "none"}>
        {#if saving}<LoaderCircle class="animate-spin" />{/if}
        {plan ? (form?.id ? "Save changes" : "Create route") : "Check"}
      </Button>
    </div>
  {/snippet}
</Drawer>
