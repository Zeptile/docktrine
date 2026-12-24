<script lang="ts">
  // The Firewall page's Local patches tab: virtual patches added to this
  // install only, with the CLI or an assistant. Each opens in a drawer with
  // its rules, sources and test, where routes.manage may switch it or
  // remove it.
  import { onMount } from "svelte";
  import { api, ApiError, type LocalPatch, type WAFEventCount } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { timeAgo, timeUntil } from "$lib/format";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Pager from "../ui/Pager.svelte";
  import SearchBox from "../ui/SearchBox.svelte";
  import { ChevronRight, ExternalLink, Power, ShieldAlert, ShieldCheck, ShieldOff, Trash2 } from "lucide-svelte";
  import { localPatchEvents, localPatchState, matches, writeQuery } from "./util";

  let { manage = false }: { manage?: boolean } = $props();

  let list = $state<LocalPatch[] | null>(null);
  let rules = $state<WAFEventCount[]>([]);
  let error = $state<string | null>(null);
  let openId = $state<string | null>(null);
  let busy = $state(false);

  // Search, a state, and a page at a time
  const PAGE = 25;
  let q = $state("");
  let stateF = $state("");
  let page = $state(1);
  let found = $derived((list ?? []).filter((p) => (!stateF || (stateF === "caught" ? caught(p) > 0 : localPatchState(p) === stateF)) && matches(q, p.id, p.file.title, p.file.software, ...p.file.cves)));
  let current = $derived(Math.min(page, Math.max(1, Math.ceil(found.length / PAGE))));
  let shown = $derived(found.slice((current - 1) * PAGE, current * PAGE));
  $effect(() => { void [q, stateF]; page = 1; });

  let selected = $derived(list?.find((p) => p.id === openId));
  let logging = $derived((list ?? []).filter((p) => localPatchState(p) === "logging"));
  // When the first of them starts following the routes' modes
  let nextUntil = $derived(logging.map((p) => p.detect_until).sort()[0]);

  async function load() {
    try {
      list = await api.firewall.localPatches();
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the local patches";
    }
  }

  async function loadEvents() {
    try {
      const since = new Date(Date.now() - 7 * 24 * 3600_000).toISOString().replace(/\.\d+Z$/, "Z");
      rules = (await api.firewall.counts("rule", { since }, 1000)).groups;
    } catch {
      rules = [];
    }
  }

  onMount(() => {
    load();
    loadEvents();
  });

  const caught = (p: LocalPatch) => localPatchEvents(p.id, rules).reduce((n, g) => n + g.events, 0);
  const when = (iso: string) => new Date(iso).toLocaleString(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
  const n = (k: number, word: string) => `${k} ${word}${k === 1 ? "" : "s"}`;

  const look = {
    active: { icon: ShieldCheck, class: "text-success border-success/40 bg-success/[0.08]" },
    logging: { icon: ShieldAlert, class: "text-warning border-warning/50 bg-warning/[0.08]" },
    off: { icon: ShieldOff, class: "text-muted-foreground border-border bg-muted/40" },
  };
  const kinds = { advisory: "Advisory", "request-template": "Exploit request", rule: "Detection rule" };

  const host = (url: string) => new URL(url).hostname.replace(/^www\./, "");

  function label(p: LocalPatch): string {
    const s = localPatchState(p);
    if (s !== "logging") return s === "off" ? "Off" : "Active";
    const left = timeUntil(p.detect_until);
    return left === "expired" ? "Logging" : `Logging · ${left} left`;
  }

  function explain(p: LocalPatch): string {
    const s = localPatchState(p);
    if (s === "off") return "Off on every route. It stays here, and can be turned back on.";
    if (s === "active") return "Follows each route's mode: refuses what it catches where the route blocks, logs it where the route detects.";
    return `Only logs what it catches until ${when(p.detect_until)}. Then it follows each route's mode by itself.`;
  }

  async function act(p: LocalPatch, action: "on" | "off" | "remove") {
    busy = true;
    try {
      let message = "It stops running on every route, and stays in this list so you can turn it back on.";
      if (action === "remove") message = "It stops running on every route, and its rules, sources and tests are deleted from this install. To only stop it, turn it off.";
      if (action === "on") {
        const plan = await api.firewall.setLocalPatch(p.id, true, true);
        const blocking = plan.routes.filter((r) => r.mode === "block").length;
        message = `It will run on ${n(plan.routes.length, "route")}. `;
        message += p.detect ? `It only logs until ${when(p.detect_until)}, then follows each route's mode.` : blocking ? `It refuses what it catches on the ${n(blocking, "route")} in block mode straight away.` : "None is in block mode, so it only logs.";
        if (plan.warning) message += ` Note: ${plan.warning}.`;
      }
      const verb = action === "remove" ? "Remove" : action === "on" ? "Turn on" : "Turn off";
      if (!(await confirmAction({ title: `${verb} ${p.id}?`, message, confirmLabel: verb, danger: action === "remove" }))) return;
      const plan = action === "remove" ? await api.firewall.removeLocalPatch(p.id) : await api.firewall.setLocalPatch(p.id, action === "on");
      const done = action === "remove" ? "removed" : action === "on" ? "on" : "off";
      toast(plan.loaded || plan.action === "none" ? `${p.id} is ${done}` : `${p.id} is ${done}; the load balancer will load the change when it can`);
      if (action === "remove") openId = null;
    } catch (e) {
      toast(e instanceof ApiError ? e.message : `Couldn't change ${p.id}`, "error");
    } finally {
      busy = false;
    }
    await load();
  }
</script>

{#if error || list}
  <section class="mb-8" aria-labelledby="fw-local-title">
    <h2 class="section-title mb-1" id="fw-local-title">Local patches</h2>
    <p class="text-sm text-muted-foreground mb-3">Virtual patches added to this install only. A new one just logs at first, then follows each route's mode.</p>
    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {:else if !list?.length}
      <div class="riveted px-4 sm:px-6 py-4 text-sm text-muted-foreground" data-testid="local-patches-empty">
        None yet. Add one with <code class="font-mono text-[13px] text-foreground">docktrine waf patch add</code>, or have an assistant write it from a CVE.
        <a href="#/docs/firewall/local-patches" class="text-link hover:underline whitespace-nowrap">How to</a>
      </div>
    {:else}
      <div class="riveted" data-testid="local-patches">
        {#if logging.length}
          <p class="px-4 sm:px-6 py-3 text-[13px] text-muted-foreground border-b" data-testid="local-patches-logging">
            <span class="font-medium text-foreground">{logging.length === list.length ? (list.length === 1 ? "It only logs" : `All ${list.length} only log`) : `${logging.length} of ${list.length} only log${logging.length === 1 ? "s" : ""}`}</span>
            for now{#if timeUntil(nextUntil) !== "expired"}; {logging.length === 1 ? "it starts" : "the first starts"} following the routes' modes on {when(nextUntil)}{/if}.
          </p>
        {/if}
        {#if list.length > 5}
          <div class="px-4 sm:px-6 py-2.5 border-b flex flex-wrap items-center gap-2">
            <SearchBox bind:value={q} label="Search local patches" placeholder="Search {list.length} patches: name, CVE, software" />
            <select class="input h-9 w-auto py-0 pr-8 text-sm" aria-label="Filter by state" bind:value={stateF}>
              <option value="">Any state</option>
              <option value="caught">Caught something</option>
              <option value="active">Active</option>
              <option value="logging">Logging</option>
              <option value="off">Off</option>
            </select>
          </div>
        {/if}
        {#if !found.length}<p class="px-4 sm:px-6 py-4 text-sm text-muted-foreground">No patch matches.</p>{/if}
        <ul>
          {#each shown as p (p.id)}
            {@const hits = caught(p)}
            {@const off = !p.enabled}
            <li class="border-b last:border-0">
              <button
                class="group w-full text-left px-4 sm:px-6 py-2.5 flex items-center gap-x-4 hover:bg-muted/40 focus-visible:bg-muted/40"
                onclick={() => (openId = p.id)} data-testid="local-patch" data-patch={p.id} data-state={localPatchState(p)}
              >
                <span class="font-mono text-[13px] whitespace-nowrap self-start mt-px lg:self-center lg:mt-0 {off ? 'text-muted-foreground' : ''}">{p.id}</span>
                <span class="min-w-0 grow lg:flex lg:items-baseline lg:gap-4">
                  <span class="block text-sm lg:grow lg:min-w-0 lg:truncate {off ? 'text-muted-foreground' : ''}">{p.file.title}</span>
                  <span class="block text-[12px] text-muted-foreground mt-0.5 lg:mt-0 lg:shrink-0 lg:max-w-[45%] lg:truncate" title={p.file.cves.join(", ")}>
                    <span class="font-mono">{p.file.cves.join(", ")}</span>
                    {#if hits}<span class="sm:hidden"> · {hits.toLocaleString()} caught</span>{/if}
                  </span>
                  <span class="block sm:hidden mt-1.5">{@render badge(p)}</span>
                </span>
                <span class="hidden sm:block w-28 shrink-0 text-right text-[13px] tabular-nums whitespace-nowrap {hits ? '' : 'text-muted-foreground'}" title="Events in the last 7 days">{hits ? `${hits.toLocaleString()} caught` : "–"}</span>
                <span class="hidden sm:flex w-40 shrink-0">{@render badge(p)}</span>
                <ChevronRight class="size-4 shrink-0 text-muted-foreground/60 group-hover:text-foreground" aria-hidden="true" />
              </button>
            </li>
          {/each}
        </ul>
      </div>
      <Pager bind:page size={PAGE} total={found.length} label="Pages of local patches" />
    {/if}
  </section>
{/if}

<Drawer open={!!selected} title={selected ? `${selected.id} · ${selected.file.cves.join(", ")}` : ""} subtitle="Local patch, on this install only" onclose={() => (openId = null)} footer={manage ? actions : undefined}>
  {#if selected}
    {@const p = selected}
    {@const groups = localPatchEvents(p.id, rules)}
    <div class="space-y-6" data-testid="local-patch-detail">
      <div>
        <h3 class="text-lg font-semibold leading-snug">{p.file.title}</h3>
        <div class="mt-3">{@render badge(p)}</div>
        <p class="text-sm text-muted-foreground mt-2">{explain(p)}</p>
      </div>

      <section>
        <h4 class="label">Caught in the last 7 days</h4>
        {#if groups.length}
          <ul class="text-sm divide-y border rounded-md bg-card">
            {#each groups as g (g.key)}
              <li>
                <a class="group flex items-center gap-3 px-3 py-2 hover:bg-muted/40" href="#/firewall/events?{writeQuery({ rule: Number(g.key), window: '7d' })}" onclick={() => (openId = null)}>
                  <span class="font-mono text-[13px]">{g.key}</span>
                  <span class="grow tabular-nums">{n(g.events, "event")}{#if g.blocked}, <span class="text-destructive">{g.blocked.toLocaleString()} blocked</span>{/if}</span>
                  <span class="text-[13px] text-muted-foreground whitespace-nowrap">last {timeAgo(g.last)}</span>
                  <ChevronRight class="size-4 text-muted-foreground/60 group-hover:text-foreground" aria-hidden="true" />
                </a>
              </li>
            {/each}
          </ul>
        {:else}
          <p class="text-sm text-muted-foreground">Nothing.</p>
        {/if}
      </section>

      <section>
        <h4 class="label">Affected software</h4>
        <p class="text-sm">{p.file.software}</p>
        <dl class="mt-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13px]">
          <dt class="text-muted-foreground">Versions</dt><dd>{p.file.versions.join("; ")}</dd>
          {#if p.file.fixed?.length}<dt class="text-muted-foreground">Fixed in</dt><dd>{p.file.fixed.join(", ")}</dd>{/if}
        </dl>
        <p class="text-[13px] text-muted-foreground mt-2">A patch buys time. Updating the software is the fix.</p>
      </section>

      {#if p.test}
        <section>
          <h4 class="label">Tested when added</h4>
          <dl class="grid grid-cols-3 border rounded-md bg-card divide-x text-center">
            {@render tested("Exploits caught", p.test.caught)}
            {@render tested("Look-alikes passed", p.test.pass)}
            {@render tested("Ordinary traffic passed", p.test.corpus)}
          </dl>
        </section>
      {/if}

      <section>
        <h4 class="label">Sources</h4>
        <ul class="space-y-2.5 text-[13px]">
          {#each p.file.sources as s}
            <li>
              <a class="text-link hover:underline inline-flex items-center gap-1" href={s.url} target="_blank" rel="noreferrer">{kinds[s.kind] ?? s.kind} · {host(s.url)}<ExternalLink class="size-3" aria-hidden="true" /></a>
              {#if s.licence}<span class="text-muted-foreground"> ({s.licence})</span>{/if}
              {#if s.note}<span class="block text-muted-foreground break-words">{s.note}</span>{/if}
            </li>
          {/each}
        </ul>
      </section>

      <section>
        <h4 class="label">Rules</h4>
        <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
        <pre class="terminal rounded-md px-4 py-3 text-[12px] leading-relaxed whitespace-pre-wrap break-words" tabindex="0" aria-label="The patch's rules">{p.file.rules.trim()}</pre>
      </section>

      <p class="text-[13px] text-muted-foreground">Added by {p.added_by}, <span title={p.added_at}>{timeAgo(p.added_at)}</span></p>
    </div>
  {/if}
</Drawer>

{#snippet actions()}
  {#if selected}
    {@const p = selected}
    <div class="flex justify-between gap-2">
      <Button variant="ghost" class="text-destructive hover:text-destructive" disabled={busy} onclick={() => act(p, "remove")}><Trash2 /> Remove</Button>
      <Button variant={p.enabled ? "outline" : "default"} disabled={busy} onclick={() => act(p, p.enabled ? "off" : "on")}><Power /> {p.enabled ? "Turn off" : "Turn on"}</Button>
    </div>
  {/if}
{/snippet}

{#snippet badge(p: LocalPatch)}
  {@const l = look[localPatchState(p)]}
  <span class="inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-[12px] font-medium whitespace-nowrap {l.class}" data-testid="local-patch-state"><l.icon class="size-3.5" aria-hidden="true" />{label(p)}</span>
{/snippet}

{#snippet tested(name: string, c: { total: number; ok: number })}
  <div class="px-2 py-3 flex flex-col-reverse justify-end">
    <dt class="text-[12px] text-muted-foreground">{name}</dt>
    <dd class="font-slab font-bold text-xl tabular-nums {c.ok < c.total ? 'text-destructive' : ''}">{c.ok}/{c.total}</dd>
  </div>
{/snippet}
