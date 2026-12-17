<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type AuditEvent, type AuditFilter, type AuditStats, type UserView } from "$lib/api";
  import { canEverywhere } from "$lib/session";
  import { verb, categories, categoryGroups, isDryRun, targetLabel, targetKind, detailText, isSensitive } from "$lib/audit";
  import Button from "../ui/Button.svelte";
  import LoadError from "./LoadError.svelte";
  import Segments from "../ui/Segments.svelte";
  import Loading from "../ui/Loading.svelte";
  import { Search, Download, ShieldCheck, ShieldX, ChevronRight, KeyRound, Bot, Monitor, X, LoaderCircle } from "lucide-svelte";

  interface Props {
    // Filters to start with, as a query string ("actor_id=3")
    initial?: string;
  }
  let { initial }: Props = $props();

  const start = new URLSearchParams(initial ?? "");

  let events = $state<AuditEvent[]>([]);
  let nextBefore = $state<number | undefined>();
  let stats = $state<AuditStats | null>(null);
  let people = $state<UserView[]>([]);
  let loaded = $state(false);
  let loadingMore = $state(false);
  let error = $state<string | null>(null);
  let expanded = $state<number | null>(null);
  let verifying = $state(false);
  let verification = $state<{ ok: boolean; checked: number; broken_at?: number; reason?: string } | null>(null);

  // Filters
  let q = $state(start.get("q") ?? "");
  let category = $state(start.get("action") ?? "");
  let outcome = $state(start.get("outcome") ?? "");
  let actorId = $state(start.get("actor_id") ?? "");
  let since = $state("");
  let until = $state("");

  let filter = $derived<AuditFilter>({
    q: q.trim() || undefined,
    action: category || undefined,
    outcome: outcome || undefined,
    actor_id: actorId ? +actorId : undefined,
    // Dates are whole local days
    since: since ? new Date(since + "T00:00:00").toISOString().replace(/\.\d+Z$/, "Z") : undefined,
    until: until ? new Date(new Date(until + "T00:00:00").getTime() + 864e5).toISOString().replace(/\.\d+Z$/, "Z") : undefined,
  });
  let filtered = $derived(!!(filter.q || filter.action || filter.outcome || filter.actor_id || filter.since || filter.until));

  let days = $derived.by(() => {
    const out: { label: string; entries: AuditEvent[] }[] = [];
    for (const e of events) {
      const label = dayLabel(new Date(e.at));
      if (out[out.length - 1]?.label !== label) out.push({ label, entries: [] });
      out[out.length - 1].entries.push(e);
    }
    return out;
  });

  let timer: ReturnType<typeof setTimeout> | undefined;
  // Re-query when filters change, after typing settles
  $effect(() => {
    void filter;
    clearTimeout(timer);
    timer = setTimeout(() => load(), loaded ? 250 : 0);
  });

  onMount(() => {
    api.audit.stats().then((s) => (stats = s), () => {});
    if ($canEverywhere("users.manage")) api.users.list().then((u) => (people = u), () => {});
    // New events appear on their own while looking at the newest page
    const poll = setInterval(() => {
      if (!document.hidden && expanded === null && !loadingMore && events.length <= 100) load(true);
    }, 15000);
    return () => {
      clearInterval(poll);
      clearTimeout(timer);
    };
  });

  async function load(quiet = false) {
    try {
      const r = await api.audit.list({ ...filter, limit: 100 });
      events = r.events;
      nextBefore = r.next_before;
      error = null;
      loaded = true;
      if (quiet) api.audit.stats().then((s) => (stats = s), () => {});
    } catch (e) {
      if (!quiet) error = e instanceof ApiError ? e.message : "Couldn't load the audit log";
    }
  }

  async function more() {
    if (!nextBefore) return;
    loadingMore = true;
    try {
      const r = await api.audit.list({ ...filter, before: nextBefore, limit: 100 });
      events = [...events, ...r.events];
      nextBefore = r.next_before;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load older events";
    } finally {
      loadingMore = false;
    }
  }

  async function verify() {
    verifying = true;
    try {
      verification = await api.audit.verify();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't verify the audit log";
    } finally {
      verifying = false;
    }
  }

  async function download(format: "csv" | "jsonl") {
    try {
      await api.audit.download(filter, format);
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't export the audit log";
    }
  }

  function clear() {
    q = "";
    category = "";
    outcome = "";
    actorId = "";
    since = "";
    until = "";
  }

  function dayLabel(date: Date) {
    const today = new Date();
    if (date.toDateString() === today.toDateString()) return "Today";
    if (date.toDateString() === new Date(Date.now() - 864e5).toDateString()) return "Yesterday";
    return date.toLocaleDateString(undefined, {
      weekday: "short",
      month: "short",
      day: "numeric",
      year: date.getFullYear() === today.getFullYear() ? undefined : "numeric",
    });
  }

  const time = (iso: string) =>
    new Date(iso).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });

  // "ana signed in ana": the target is the actor
  const isSelf = (e: AuditEvent) => e.target === `user:${e.actor}`;

  // Where a target links to, when it has a page
  function targetHref(t: string): string | undefined {
    const kind = targetKind(t);
    const v = targetLabel(t);
    if (kind === "env") return `#/apps/${v.split("/").map(encodeURIComponent).join("/")}`;
    if (kind === "user") {
      const u = people.find((p) => p.username === v);
      return u ? `#/access/people/${u.id}` : undefined;
    }
    if (kind === "server") return "#/nodes";
    if (kind === "route" || kind === "hostname") return "#/routes";
  }
</script>

{#if error}<LoadError {error} retry={loaded ? undefined : () => load()} />{/if}

<!-- The last day, at a glance -->
{#if stats}
  <div class="grid grid-cols-2 lg:grid-cols-[repeat(4,1fr)_auto] gap-3 mb-6">
    {#each [
      { label: "Events, 24h", n: stats.stats.events_24h, act: () => clear() },
      { label: "People and keys, 24h", n: stats.stats.actors_24h },
      { label: "Refused, 24h", n: stats.stats.denied_24h, warn: stats.stats.denied_24h > 0, act: () => { clear(); outcome = "denied"; } },
      { label: "Failed sign-ins, 24h", n: stats.stats.failed_signins_24h, warn: stats.stats.failed_signins_24h > 0, act: () => { clear(); category = "auth.login_failed"; } },
    ] as tile}
      <button
        class="riveted px-4 py-3 text-left disabled:cursor-default {tile.act ? 'hover:border-brass/60' : ''}"
        disabled={!tile.act}
        onclick={tile.act}
      >
        <div class="text-[12px] uppercase tracking-wider text-muted-foreground">{tile.label}</div>
        <div class="font-slab text-2xl font-bold tabular-nums {tile.warn ? 'text-destructive' : ''}">{tile.n}</div>
      </button>
    {/each}
    <div class="col-span-2 lg:col-span-1 riveted px-4 py-3 flex flex-col justify-between gap-2 min-w-56">
      <div class="text-[12px] text-muted-foreground">
        {stats.stats.total.toLocaleString()} events, kept {stats.retention_days ? `${stats.retention_days} days` : "forever"}
      </div>
      {#if verification}
        <div class="flex items-center gap-1.5 text-[13px] font-medium {verification.ok ? 'text-success' : 'text-destructive'}">
          {#if verification.ok}<ShieldCheck class="w-4 h-4" /> Intact: {verification.checked.toLocaleString()} checked
          {:else}<ShieldX class="w-4 h-4" /> Tampered at #{verification.broken_at}{/if}
        </div>
        {#if !verification.ok}<p class="text-[12px] text-destructive">{verification.reason}</p>{/if}
      {:else}
        <Button size="sm" variant="outline" onclick={verify} disabled={verifying}>
          {#if verifying}<LoaderCircle class="animate-spin" />{:else}<ShieldCheck />{/if} Verify integrity
        </Button>
      {/if}
    </div>
  </div>
{/if}

<!-- Filters -->
<div class="flex flex-wrap items-center gap-2 mb-2">
  <div class="relative flex-1 min-w-56 max-w-sm">
    <Search class="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground pointer-events-none" />
    <input bind:value={q} class="input pl-9 h-9" placeholder="Search people, targets, IPs, keys" aria-label="Search the audit log" />
  </div>
  <select bind:value={category} class="input h-9 w-auto text-[13px]" aria-label="Kind of event">
    <option value="">Everything</option>
    {#each categoryGroups as g}
      <optgroup label={g.label}>
        {#each g.items as c}<option value={c.id}>{c.label}</option>{/each}
      </optgroup>
    {/each}
    {#if category && !categories.some((c) => c.id === category)}<option value={category}>{category}</option>{/if}
  </select>
  {#if people.length}
    <select bind:value={actorId} class="input h-9 w-auto max-w-full sm:max-w-56 truncate text-[13px]" aria-label="Person">
      <option value="">Anyone</option>
      {#each people as p}<option value={String(p.id)}>{p.display_name || p.username}</option>{/each}
    </select>
  {/if}
  <Segments
    label="Outcome"
    bind:value={outcome}
    options={[{ id: "", label: "All" }, { id: "ok", label: "Done" }, { id: "denied", label: "Refused" }, { id: "failed", label: "Failed" }]}
  />
</div>
<div class="flex flex-wrap items-center gap-2 mb-6 text-[13px]">
  <label class="flex items-center gap-1.5 text-muted-foreground">From <input type="date" bind:value={since} class="input h-8 w-auto text-[13px]" /></label>
  <label class="flex items-center gap-1.5 text-muted-foreground">to <input type="date" bind:value={until} class="input h-8 w-auto text-[13px]" /></label>
  {#if filtered}
    <Button size="sm" variant="ghost" onclick={clear}><X /> Clear filters</Button>
  {/if}
  <div class="ml-auto flex items-center gap-1">
    <span class="text-muted-foreground mr-1">Export {filtered ? "matching" : "all"}</span>
    <Button size="sm" variant="outline" onclick={() => download("csv")}><Download /> CSV</Button>
    <Button size="sm" variant="outline" onclick={() => download("jsonl")}><Download /> JSON lines</Button>
  </div>
</div>

{#if !loaded}
  {#if !error}<Loading label="Loading the audit log" />{/if}
{:else if !events.length}
  <p class="text-muted-foreground py-10 text-center">{filtered ? "Nothing matches these filters." : "Nothing recorded yet."}</p>
{:else}
  <div class="space-y-8">
    {#each days as day (day.label)}
      <section>
        <h3 class="engraved text-sm text-muted-foreground mb-2 sticky top-[var(--header)] bg-background py-1 z-[1]">{day.label}</h3>
        <ol class="riveted divide-y">
          {#each day.entries as e (e.id)}
            {@const href = targetHref(e.target)}
            {@const details = detailText(e)}
            <li class={isSensitive(e) ? "border-l-[3px] " + (e.outcome === "ok" ? "border-l-brass" : "border-l-destructive") : "border-l-[3px] border-l-transparent"}>
              <button
                class="w-full text-left px-4 py-2.5 flex items-start gap-3 hover:bg-muted/40"
                onclick={() => (expanded = expanded === e.id ? null : e.id)}
                aria-expanded={expanded === e.id}
              >
                <span class="font-mono text-[12px] text-muted-foreground tabular-nums pt-0.5 w-[4.5rem] shrink-0 whitespace-nowrap">{time(e.at)}</span>
                <span class="light mt-1.5 {e.outcome === 'ok' ? 'light-live' : 'light-failed'}" title={e.outcome} aria-hidden="true"></span>
                <span class="flex-1 min-w-0">
                  <span class="text-sm">
                    <strong class="font-semibold">{e.actor || "someone"}</strong>
                    {#if e.outcome !== "ok" && !e.action.startsWith("auth.")}
                      <span class="inline-block align-[1px] px-1.5 rounded text-[10.5px] font-semibold uppercase tracking-wider bg-destructive/15 text-destructive">{e.outcome === "denied" ? "refused" : "failed"}</span>
                    {/if}
                    {#if isDryRun(e)}
                      <span class="inline-block align-[1px] px-1.5 rounded text-[10.5px] font-semibold uppercase tracking-wider bg-muted text-muted-foreground">dry run</span>
                    {/if}
                    {verb(e.action)}
                    {#if e.target && !isSelf(e)}
                      {#if href}<a {href} class="font-mono text-[13px] text-link hover:underline" onclick={(ev) => ev.stopPropagation()}>{targetLabel(e.target)}</a>
                      {:else}<span class="font-mono text-[13px]">{targetLabel(e.target)}</span>{/if}
                    {/if}
                  </span>
                  {#if details.length}
                    <span class="block text-[12.5px] text-muted-foreground truncate">{details.join(" · ")}</span>
                  {/if}
                </span>
                <span class="hidden sm:flex items-center gap-1.5 text-[12px] text-muted-foreground shrink-0 pt-0.5">
                  {#if e.via === "mcp"}<Bot class="w-3.5 h-3.5" /> MCP{#if e.key_name}, {e.key_name}{/if}
                  {:else if e.via === "key"}<KeyRound class="w-3.5 h-3.5" /> {e.key_name}
                  {:else if e.via === "session"}<Monitor class="w-3.5 h-3.5" />{/if}
                  <span class="font-mono">{e.ip}</span>
                </span>
                <ChevronRight class="w-4 h-4 text-muted-foreground shrink-0 mt-0.5 transition-transform {expanded === e.id ? 'rotate-90' : ''}" />
              </button>
              {#if expanded === e.id}
                <dl class="px-4 pb-3 pl-[5.75rem] grid sm:grid-cols-[8rem_1fr] gap-x-4 gap-y-1 text-[12.5px]">
                  <dt class="text-muted-foreground">When</dt><dd>{new Date(e.at).toLocaleString()}</dd>
                  <dt class="text-muted-foreground">Action</dt><dd><code>{e.action}</code> → {e.outcome} ({e.status || "—"})</dd>
                  {#if e.target}<dt class="text-muted-foreground">Target</dt><dd><code>{e.target}</code></dd>{/if}
                  <dt class="text-muted-foreground">Who</dt>
                  <dd>
                    {e.actor || "unknown"}{#if e.actor_id}<span class="text-muted-foreground"> (user #{e.actor_id})</span>{/if},
                    via {e.via}{#if e.key_name} key <code>{e.key_name}</code>{/if}
                  </dd>
                  <dt class="text-muted-foreground">From</dt><dd class="font-mono break-all">{e.ip}{#if e.user_agent} · {e.user_agent}{/if}</dd>
                  {#if e.detail}
                    <dt class="text-muted-foreground">Detail</dt>
                    <dd><pre class="font-mono text-[12px] whitespace-pre-wrap break-all bg-muted rounded p-2">{JSON.stringify(e.detail, null, 2)}</pre></dd>
                  {/if}
                  <dt class="text-muted-foreground">Event</dt><dd class="text-muted-foreground">#{e.id}</dd>
                  {#if $canEverywhere("audit.view") && e.actor_id}
                    <dt></dt>
                    <dd><button class="text-link hover:underline" onclick={() => { clear(); actorId = String(e.actor_id); }}>Everything by {e.actor}</button></dd>
                  {/if}
                </dl>
              {/if}
            </li>
          {/each}
        </ol>
      </section>
    {/each}
  </div>
  {#if nextBefore}
    <div class="mt-6 text-center">
      <Button variant="outline" onclick={more} disabled={loadingMore}>
        {#if loadingMore}<LoaderCircle class="animate-spin" />{/if} Older events
      </Button>
    </div>
  {/if}
{/if}
