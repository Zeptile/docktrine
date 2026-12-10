<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type AppSummary, type Dashboard, type DashboardServer, type RegistryOverview, type Attention } from "$lib/api";
  import { timeAgo, bytes, shortImage } from "$lib/format";
  import { shortCommit, shortDigest, newImages } from "$lib/updates";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import Spark from "./dashboard/Spark.svelte";
  import TimeChart from "./dashboard/TimeChart.svelte";
  import SelfUpdate from "./dashboard/SelfUpdate.svelte";
  import { canEverywhere } from "$lib/session";
  import {
    RefreshCw, ArrowRight, ArrowUpCircle, ExternalLink, Eraser, Archive, ScrollText, Server, KeyRound,
  } from "lucide-svelte";

  let dash = $state<Dashboard | null>(null);
  let apps = $state<AppSummary[]>([]);
  let registry = $state<RegistryOverview | null>(null);
  let error = $state<string | null>(null);
  let loading = $state(false);

  async function load() {
    loading = true;
    try {
      const [d, a, r] = await Promise.all([api.dashboard(), api.apps.list(), api.registry.get().catch(() => null)]);
      dash = d;
      apps = a;
      registry = r;
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the dashboard";
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    load();
    // Samples come every 5 minutes; a minute keeps deploys fresh enough
    const t = setInterval(load, 60_000);
    return () => clearInterval(t);
  });

  const DAY = 86_400_000;
  const now = () => (dash ? new Date(dash.at).getTime() : Date.now());

  // Environments, as the Apps page counts them
  function stateOf(i: AppSummary) {
    const s = i.latest_deployment?.status;
    if (s === "failed") return "failed";
    if (s === "running" || s === "pending") return "deploying";
    return i.current_deployment ? "live" : "idle";
  }
  let counts = $derived.by(() => {
    const c = { failed: 0, deploying: 0, live: 0, idle: 0 };
    for (const a of apps) c[stateOf(a)]++;
    return c;
  });
  let updates = $derived(apps.filter((a) => a.update?.status === "available"));
  let online = $derived(dash?.servers.filter((s) => s.usage && !s.error).length ?? 0);

  // One sentence on what's wrong, from the two worst things
  function phrase(a: Attention) {
    switch (a.kind) {
      case "deploy": return `${a.subject} failed its last deploy`;
      case "server": return `${a.subject} can't be reached`;
      case "disk": return a.severity === "failed" ? `${a.subject} is nearly out of disk` : `${a.subject} is filling its disk`;
      case "memory": return `${a.subject} is short on memory`;
      case "backup": return `${a.subject} has no recent backup`;
      default: return `${a.title} from ${a.subject}`;
    }
  }
  let headline = $derived.by(() => {
    const top = dash?.attention.slice(0, 2) ?? [];
    if (!top.length) return "Everything is running.";
    // Names stay as they're spelled, even first
    return top.map(phrase).join(", and ") + ".";
  });
  let subline = $derived.by(() => {
    if (!dash) return "";
    const parts = [`${apps.length} ${apps.length === 1 ? "environment" : "environments"} on ${dash.servers.length} ${dash.servers.length === 1 ? "server" : "servers"}.`];
    const more = dash.attention.length - 2;
    if (more > 0) parts.push(`${more === 1 ? "One more thing needs" : `${more} more things need`} a look`);
    if (updates.length) parts.push(`${more > 0 ? "and" : ""} ${updates.length} ${updates.length === 1 ? "update is" : "updates are"} out`.trim());
    return parts.join(" ") + (parts.length > 1 ? "." : "");
  });

  const pct = (n: number) => `${Math.round(n)}%`;
  const tone = (v: number, warn: number, bad: number) => (v >= bad ? "text-destructive" : v >= warn ? "text-amber" : "text-muted-foreground");
  const valueTone = (cls: string) => (cls === "text-destructive" ? "font-semibold text-destructive" : cls === "text-amber" ? "font-semibold text-warning" : "font-medium");
  function cells(s: DashboardServer) {
    const u = s.usage!;
    const mem = (u.memory_used_bytes * 100) / (u.memory_bytes || 1);
    const disk = (u.disk_used_bytes * 100) / (u.disk_bytes || 1);
    const fillsSoon = s.disk_fills_at && new Date(s.disk_fills_at).getTime() - now() < 14 * DAY;
    return [
      { label: "CPU", value: u.cpu_percent, detail: `load ${u.load1.toFixed(1)}`, points: s.cpu, cls: tone(u.cpu_percent, 80, 95) },
      { label: "Memory", value: mem, detail: `${bytes(u.memory_used_bytes)} of ${bytes(u.memory_bytes)}`, points: s.memory, cls: tone(mem, 80, 95) },
      {
        label: "Disk", value: disk, detail: `${bytes(u.disk_used_bytes)} of ${bytes(u.disk_bytes)}`, points: s.disk,
        cls: fillsSoon && disk < 80 ? "text-amber" : tone(disk, 80, 90),
        note: fillsSoon ? `full in ~${Math.max(1, Math.ceil((new Date(s.disk_fills_at!).getTime() - now()) / DAY))} days` : "",
      },
    ];
  }

  const day = (t: number) => new Date(t).toLocaleDateString(undefined, { month: "short", day: "numeric" });
  const start30 = () => now() - 30 * DAY;

  // The disk chart reaches a week past now when a disk fills within it
  let filling = $derived(dash?.servers.filter((s) => s.disk_fills_at && new Date(s.disk_fills_at).getTime() - now() < 14 * DAY) ?? []);
  let until = $derived.by(() => {
    const ends = filling.map((s) => new Date(s.disk_fills_at!).getTime());
    return ends.length ? Math.max(...ends) + DAY : undefined;
  });
  let diskLabel = $derived.by(() => {
    if (!dash) return "";
    const parts = dash.servers.filter((s) => s.usage).map((s) => `${s.name} at ${pct((s.usage!.disk_used_bytes * 100) / (s.usage!.disk_bytes || 1))}`);
    const fills = filling.map((s) => `${s.name} fills around ${day(new Date(s.disk_fills_at!).getTime())}`);
    return `Disk use per server over 30 days: ${parts.join(", ")}.${fills.length ? " " + fills.join("; ") + "." : ""}`;
  });

  // Deploys per local day, the last 14 days
  let deployDays = $derived.by(() => {
    const days: { label: string; n: number; failed: number }[] = [];
    const today = new Date(now());
    today.setHours(0, 0, 0, 0);
    for (let i = 13; i >= 0; i--) {
      const d = new Date(today);
      d.setDate(d.getDate() - i);
      days.push({ label: i === 0 ? "Today" : day(d.getTime()), n: 0, failed: 0 });
    }
    for (const dep of dash?.deploys ?? []) {
      const d = new Date(dep.created_at);
      d.setHours(0, 0, 0, 0);
      const i = 13 - Math.round((today.getTime() - d.getTime()) / DAY);
      if (i < 0 || i > 13) continue;
      days[i].n++;
      if (dep.status === "failed") days[i].failed++;
    }
    return days;
  });
  let deployMax = $derived(Math.max(4, ...deployDays.map((d) => d.n)));
  let deployFailed = $derived(dash?.deploys.filter((d) => d.status === "failed").length ?? 0);
  let deployers = $derived(new Set(dash?.deploys.map((d) => d.created_by).filter(Boolean)).size);
  let busiest = $derived(deployDays.reduce((a, b) => (b.n > a.n ? b : a), deployDays[0]));

  function clock(iso: string) {
    const d = new Date(iso);
    if (now() - d.getTime() < DAY && new Date(now()).getDate() === d.getDate()) {
      return d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", hour12: false });
    }
    return d.toLocaleDateString(undefined, now() - d.getTime() < 6 * DAY ? { weekday: "short" } : { month: "short", day: "numeric" });
  }

  let backupMax = $derived(Math.max(1, ...(dash?.backups.map((b) => b.size) ?? [])));
  let backupGrowth = $derived.by(() => {
    const s = dash?.backups_30d ?? [];
    return s.length > 1 ? s[s.length - 1].value - s[0].value : 0;
  });
  const stale = (iso?: string) => !iso || now() - new Date(iso).getTime() > 7 * DAY;

  let accessMax = $derived(Math.max(1, ...(dash?.access.hours.map((h) => h.actions + h.denied + h.bad_sign_ins) ?? [])));
  const hour = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", hour12: false });
  let accessLabel = $derived.by(() => {
    if (!dash) return "";
    const hs = dash.access.hours;
    const top = hs.reduce((a, b) => (b.actions > a.actions ? b : a), hs[0]);
    return `Actions per hour over the last 24 hours, ${dash.access.actions} in all, busiest at ${hour(top.at)} with ${top.actions}. ${dash.access.denied} denied, ${dash.access.bad_sign_ins} bad sign-ins.`;
  });
  let regIn = $derived.by(() => {
    const all = dash?.registry_30d ?? [], unused = dash?.registry_unused_30d ?? [];
    if (all.length !== unused.length) return [];
    return all.map((p, i) => ({ at: p.at, value: (p.value - unused[i].value) / 2 ** 30 }));
  });
  let regAll = $derived((dash?.registry_30d ?? []).map((p) => ({ at: p.at, value: p.value / 2 ** 30 })));
  let regMax = $derived(niceMax(Math.max(1, ...regAll.map((p) => p.value))));
  let backupGiB = $derived((dash?.backups_30d ?? []).map((p) => ({ at: p.at, value: p.value / 2 ** 30 })));
  let backupGiBMax = $derived(niceMax(Math.max(1, ...backupGiB.map((p) => p.value))));

  function niceMax(v: number) {
    const step = 10 ** Math.floor(Math.log10(v));
    for (const m of [1, 2, 2.5, 5, 10]) if (m * step >= v) return m * step;
    return 10 * step;
  }

  const actionIcon = { deploy: ArrowRight, server: Server, disk: Eraser, memory: Server, backup: Archive, "sign-in": ScrollText };
  const actionLabel = { deploy: "Open the log", server: "Servers", disk: "Servers", memory: "Servers", backup: "Backups", "sign-in": "Audit log" };
</script>

{#if error && !dash}
  <Alert kind="error">{error}</Alert>
{:else if !dash}
  <Loading label="Reading every server" />
{:else}
  <header class="mb-6 flex flex-wrap items-start justify-between gap-x-6 gap-y-4">
    <div class="min-w-0">
      <h1 class="font-slab font-bold text-[1.6rem] sm:text-[1.85rem] leading-[1.2] max-w-4xl text-balance">{headline}</h1>
      <p class="text-muted-foreground mt-1.5">{subline}</p>
    </div>
    <div class="flex items-center gap-2 shrink-0 text-[13px] text-muted-foreground">
      <span>Checked {timeAgo(dash.at)}</span>
      <button
        class="inline-flex items-center justify-center h-10 w-10 rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
        title="Refresh" aria-label="Refresh" onclick={load} disabled={loading}
      >
        <RefreshCw class="w-4 h-4 {loading ? 'animate-spin' : ''}" />
      </button>
    </div>
  </header>

  {#if error}<div class="mb-4"><Alert kind="error">{error}</Alert></div>{/if}

  {#if $canEverywhere("docktrine.update")}<SelfUpdate />{/if}

  <div class="riveted px-3 sm:px-4 py-2 grid grid-cols-2 sm:grid-cols-4 lg:flex lg:divide-x">
    {#each [
      { href: "#/apps", label: "Environments", n: apps.length, light: "" },
      { href: "#/apps", label: "Live", n: counts.live, light: "light-live" },
      { href: "#/apps", label: "Deploying", n: counts.deploying, light: "light-deploying" },
      { href: "#/apps", label: "Failed", n: counts.failed, light: "light-failed", bad: counts.failed > 0 },
      { href: "#/apps", label: "Not running", n: counts.idle, light: "light-off" },
    ] as r}
      <a href={r.href} class="group relative flex-1 min-w-0 px-3 sm:px-5 pt-2.5 pb-3">
        <span class="flex items-center gap-2 text-[11px] uppercase tracking-[0.12em] font-medium whitespace-nowrap text-muted-foreground group-hover:text-foreground">
          {#if r.light}<span class="light {r.n ? r.light : 'light-off'} !w-2 !h-2"></span>{/if}{r.label}
        </span>
        <span class="block font-slab font-bold text-[1.6rem] leading-tight tabular-nums {r.bad ? 'text-destructive' : ''}">{r.n}</span>
      </a>
    {/each}
    <a href="#/servers" class="group relative flex-1 min-w-0 px-3 sm:px-5 pt-2.5 pb-3">
      <span class="flex items-center gap-2 text-[11px] uppercase tracking-[0.12em] font-medium whitespace-nowrap text-muted-foreground group-hover:text-foreground">
        <span class="light {online === dash.servers.length ? 'light-live' : 'light-failed'} !w-2 !h-2"></span>Servers online
      </span>
      <span class="block font-slab font-bold text-[1.6rem] leading-tight tabular-nums">{online}<span class="text-muted-foreground text-[1.1rem] font-semibold"> of {dash.servers.length}</span></span>
    </a>
    <a href="#updates" class="group relative flex-1 min-w-0 px-3 sm:px-5 pt-2.5 pb-3">
      <span class="flex items-center gap-2 text-[11px] uppercase tracking-[0.12em] font-medium whitespace-nowrap text-muted-foreground group-hover:text-foreground">
        <ArrowUpCircle class="w-3 h-3 text-brass" />Updates
      </span>
      <span class="block font-slab font-bold text-[1.6rem] leading-tight tabular-nums">{updates.length}</span>
    </a>
  </div>

  <div class="mt-8 grid lg:grid-cols-[minmax(0,1.65fr)_minmax(0,1fr)] gap-x-8 gap-y-8 items-start">
    <div class="space-y-8 min-w-0">
      <section aria-labelledby="attention">
        <div class="flex items-baseline justify-between gap-4 mb-3">
          <h2 id="attention" class="section-title">Needs attention</h2>
          <span class="text-[13px] text-muted-foreground">
            {dash.attention.length ? `${dash.attention.length} ${dash.attention.length === 1 ? "item" : "items"}, worst first` : "nothing"}
          </span>
        </div>
        {#if dash.attention.length}
          <ol class="riveted px-4 sm:px-6 py-1.5">
            {#each dash.attention as a}
              {@const Icon = actionIcon[a.kind]}
              <li class="border-b last:border-0">
                <div class="grid grid-cols-[auto_minmax(0,1fr)] sm:grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-x-3.5 gap-y-2 py-3.5">
                  <span class="flex h-6 items-center"><span class="light {a.severity === 'failed' ? 'light-failed' : 'light-deploying !animate-none'}"></span></span>
                  <div class="min-w-0">
                    <p>
                      {#if a.kind === "sign-in"}
                        <span class="font-medium">{a.title}</span>
                      {:else}
                        <a href={a.link} class="engraved text-[17px] hover:text-brass">{a.subject}</a>
                        <span class="{a.severity === 'failed' ? 'text-destructive' : 'text-warning'} font-medium ml-1">{a.title}</span>
                      {/if}
                    </p>
                    {#if a.detail}<p class="text-[13px] text-muted-foreground mt-1 break-words">{a.detail}</p>{/if}
                  </div>
                  <a href={a.link} class="col-start-2 sm:col-start-auto justify-self-start inline-flex items-center gap-1.5 h-8 px-2.5 rounded-md text-[13px] font-medium border border-input bg-card hover:bg-muted hover:border-foreground/30">
                    <Icon class="w-3.5 h-3.5" /> {actionLabel[a.kind]}
                  </a>
                </div>
              </li>
            {/each}
          </ol>
        {:else}
          <p class="riveted px-4 sm:px-6 py-4 text-sm text-muted-foreground">No failed deploys, full disks, stale backups or suspicious sign-ins.</p>
        {/if}
      </section>

      <section aria-labelledby="servers">
        <div class="flex items-baseline justify-between gap-4 mb-3">
          <h2 id="servers" class="section-title">Servers</h2>
          <a href="#/servers" class="text-[13px] text-link hover:underline underline-offset-2">All servers</a>
        </div>
        <div class="riveted px-4 sm:px-6 py-2">
          <div class="hidden md:grid grid-cols-[minmax(0,11rem)_repeat(3,minmax(0,1fr))] gap-x-6 pt-2 pb-1 text-[11px] uppercase tracking-[0.12em] font-medium text-muted-foreground">
            <span>Node</span><span>CPU, 24h</span><span>Memory, 24h</span><span>Disk, 24h</span>
          </div>
          {#each dash.servers as s}
            <div class="grid grid-cols-3 md:grid-cols-[minmax(0,11rem)_repeat(3,minmax(0,1fr))] gap-x-6 gap-y-3 py-3.5 border-b last:border-0">
              <div class="col-span-3 md:col-span-1 min-w-0">
                <div class="flex items-center gap-2.5">
                  <span class="light {s.usage && !s.error ? 'light-live' : s.error ? 'light-failed' : 'light-off'}"></span>
                  <a href="#/servers" class="engraved text-[17px] leading-none hover:text-brass truncate">{s.name}</a>
                  {#if s.is_default}<span class="text-xs px-1.5 h-5 inline-flex items-center rounded-sm border text-muted-foreground">default</span>{/if}
                </div>
                {#if s.usage}
                  <p class="text-[12px] text-muted-foreground mt-1.5 ml-5">
                    {s.usage.cpus} CPUs ·
                    <span class={s.usage.containers_running < s.usage.containers ? "text-warning" : ""}>{s.usage.containers_running} of {s.usage.containers} running</span>
                  </p>
                {/if}
              </div>
              {#if s.usage}
                {#each cells(s) as c}
                  <div class="min-w-0">
                    <div class="flex items-baseline justify-between gap-2 text-[12px]">
                      <span class="text-muted-foreground md:hidden">{c.label}</span>
                      <span class="tabular-nums md:order-first {valueTone(c.cls)}">{pct(c.value)}</span>
                      <span class="text-muted-foreground tabular-nums hidden md:inline truncate">{c.detail}</span>
                    </div>
                    <div class="mt-1 {c.cls}" title="{c.label}, last 24 hours">
                      <Spark points={c.points} title="{s.name} {c.label}, last 24 hours" />
                    </div>
                    {#if c.note}<p class="text-[12px] {c.cls === 'text-destructive' ? 'text-destructive' : 'text-warning'} mt-0.5">{c.note}</p>{/if}
                  </div>
                {/each}
              {:else}
                <p class="col-span-3 text-[13px] {s.error ? 'text-destructive' : 'text-muted-foreground'} self-center break-words">
                  {s.error || "Not measured yet; the first reading comes within five minutes of starting."}
                </p>
              {/if}
            </div>
          {/each}
        </div>

        <div class="riveted px-4 sm:px-6 pt-4 pb-3 mt-4">
          <div class="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-1">
            <p class="text-sm"><span class="font-semibold">Disk, last 30 days</span> <span class="text-muted-foreground">and where it's heading</span></p>
            {#each filling as s}
              <p class="text-[12px] font-medium {new Date(s.disk_fills_at!).getTime() - now() < 7 * DAY ? 'text-destructive' : 'text-warning'}">{s.name} fills around {day(new Date(s.disk_fills_at!).getTime())}</p>
            {/each}
          </div>
          <div class="mt-3">
            <TimeChart
              height={150} from={start30()} to={now()} {until} yMax={100} yTicks={[0, 50, 100]} unit={(v) => `${v}%`}
              xTicks={[
                { at: start30(), label: day(start30()) },
                { at: now() - 15 * DAY, label: day(now() - 15 * DAY) },
                { at: now(), label: "Today" },
                ...(until ? [{ at: until - DAY, label: day(until - DAY) }] : []),
              ]}
              lines={dash.servers.map((s) => {
                const soon = filling.includes(s);
                return {
                  points: s.disk_30d, label: s.name, strong: soon,
                  cls: soon ? "text-destructive" : "text-muted-foreground",
                  project: soon ? { at: s.disk_fills_at!, value: 100 } : undefined,
                };
              })}
              label={diskLabel}
            />
          </div>
          <p class="text-[12px] text-muted-foreground mt-1">
            From 5-minute samples, six-hourly averages.{#if filling.length}{" "}The dashed line extends the last 7 days of growth.{/if}
          </p>
        </div>
      </section>

      <section aria-labelledby="deploys">
        <div class="flex items-baseline justify-between gap-4 mb-3">
          <h2 id="deploys" class="section-title">Deploys</h2>
          <a href="#/activity" class="text-[13px] text-link hover:underline underline-offset-2">All activity</a>
        </div>
        <div class="riveted px-4 sm:px-6 pt-5 pb-2">
          <div class="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-2">
            <p class="text-sm">
              <span class="font-semibold">{dash.deploys.length} {dash.deploys.length === 1 ? "deploy" : "deploys"}</span> in the last 14 days{#if deployFailed},
                <span class="text-destructive font-medium">{deployFailed} failed</span>{/if}{#if deployers}<span class="text-muted-foreground">, by {deployers} {deployers === 1 ? "person or key" : "people and keys"}</span>{/if}
            </p>
            <div class="flex items-center gap-4 text-[12px] text-muted-foreground">
              <span class="inline-flex items-center gap-1.5"><span class="w-2.5 h-2.5 rounded-[2px] bg-success"></span>went live</span>
              <span class="inline-flex items-center gap-1.5"><span class="w-2.5 h-2.5 rounded-[2px] bg-destructive"></span>failed</span>
            </div>
          </div>
          <div
            class="mt-6" role="img"
            aria-label="Deploys per day over the last 14 days: {dash.deploys.length} in all, {deployFailed} failed.{busiest?.n ? ` The busiest day was ${busiest.label} with ${busiest.n}.` : ''}"
          >
            <div class="relative h-[72px] flex items-end gap-1 border-b border-foreground/20">
              {#each deployDays as d}
                {@const ok = d.n - d.failed}
                <div class="group relative flex-1 h-full flex flex-col-reverse items-center" title="{d.label} · {d.n} {d.n === 1 ? 'deploy' : 'deploys'}{d.failed ? `, ${d.failed} failed` : ''}">
                  {#if ok}<div class="w-full max-w-[22px] bg-success {d.failed ? '' : 'rounded-t-[3px]'}" style="height:{(ok / deployMax) * 72}px"></div>{/if}
                  {#if ok && d.failed}<div class="h-0.5"></div>{/if}
                  {#if d.failed}<div class="w-full max-w-[22px] bg-destructive rounded-t-[3px]" style="height:{(d.failed / deployMax) * 72 - (ok ? 2 : 0)}px"></div>{/if}
                  {#if !d.n}<div class="w-full max-w-[22px] h-px bg-foreground/25"></div>{/if}
                </div>
              {/each}
            </div>
            <div class="flex gap-1 text-[11px] text-muted-foreground tabular-nums mt-1.5">
              {#each deployDays as d, i}
                <span class="flex-1 text-center whitespace-nowrap">{[0, 6, 13].includes(i) ? d.label : ""}</span>
              {/each}
            </div>
          </div>
          <ol class="mt-4 border-t">
            {#each dash.deploys.slice(0, 6) as dep}
              <li class="border-b last:border-0">
                <a href="#/apps/{dep.app}/{dep.environment}" class="group grid grid-cols-[3.25rem_auto_minmax(0,1fr)_auto] items-baseline gap-x-3 py-2.5 hover:bg-plate/60 -mx-1 px-1">
                  <span class="text-[13px] text-muted-foreground tabular-nums">{clock(dep.created_at)}</span>
                  <span class="self-center flex">
                    <span class="light {dep.status === 'failed' ? 'light-failed' : dep.status === 'succeeded' ? 'light-live' : 'light-deploying'}"></span>
                  </span>
                  <span class="min-w-0 truncate">
                    <span class="engraved text-[16px] group-hover:text-brass">{dep.app}/{dep.environment}</span>
                    {#if dep.status === "failed"}<span class="text-sm text-destructive">failed</span>
                    {:else if dep.status !== "succeeded"}<span class="text-sm text-warning">deploying</span>{/if}
                    {#if dep.created_by}<span class="text-sm text-muted-foreground">by {dep.created_by}</span>{/if}
                  </span>
                  <span class="font-mono text-[12px] truncate"><span class="nixie text-[12px] mr-1.5">{dep.id}</span><span class="hidden sm:inline">{shortImage(dep.image)}</span></span>
                </a>
              </li>
            {:else}
              <li class="py-3 text-sm text-muted-foreground">No deploys in the last 14 days.</li>
            {/each}
          </ol>
        </div>
      </section>
    </div>

    <div class="space-y-8 min-w-0">
      <section id="updates" aria-labelledby="updates-title">
        <div class="flex items-baseline justify-between gap-4 mb-3">
          <h2 id="updates-title" class="section-title">Updates out</h2>
        </div>
        {#if updates.length}
          <ul class="riveted px-4 sm:px-5 py-1.5 border-l-[3px] border-l-brass">
            {#each updates as a}
              {@const u = a.update!}
              {@const imgs = newImages(u)}
              <li class="border-b last:border-0 py-3">
                <div class="flex items-baseline justify-between gap-3">
                  <a href="#/apps/{a.environment.app}/{a.environment.name}" class="engraved text-[16px] hover:text-brass truncate">{a.environment.app}/{a.environment.name}</a>
                  <span class="text-[12px] text-muted-foreground whitespace-nowrap">
                    {#if u.git?.update}{u.git.ref_kind === "tag" ? "tag" : "branch"}{#if u.git.behind}, {u.git.behind} {u.git.behind === 1 ? "commit" : "commits"}{/if}{:else}{imgs.length === 1 ? "image" : `${imgs.length} images`}{/if}
                  </span>
                </div>
                <p class="mt-1 flex flex-wrap items-center gap-x-2 text-[13px]">
                  {#if u.git?.update}
                    <code class="font-mono text-[12px]">{shortCommit(u.git.current)}</code><ArrowRight class="w-3 h-3 text-muted-foreground" /><code class="font-mono text-[12px] font-semibold">{shortCommit(u.git.latest)}</code>
                    {#if u.git.compare_url}<a href={u.git.compare_url} target="_blank" rel="noreferrer" class="text-link hover:underline underline-offset-2 inline-flex items-center gap-1">changes <ExternalLink class="w-3 h-3" /></a>{/if}
                  {:else if imgs[0]}
                    <span class="font-mono text-[12px] truncate">{shortImage(imgs[0].image)}</span>
                    <code class="font-mono text-[12px] text-muted-foreground">{shortDigest(imgs[0].current)}</code><ArrowRight class="w-3 h-3 text-muted-foreground" /><code class="font-mono text-[12px] font-semibold">{shortDigest(imgs[0].latest)}</code>
                  {/if}
                  {#if u.setup}<span class="text-muted-foreground">runs {u.setup} again</span>{/if}
                </p>
              </li>
            {/each}
          </ul>
        {:else}
          <p class="riveted px-4 sm:px-5 py-4 text-sm text-muted-foreground">Everything runs the newest version it was checked against.</p>
        {/if}
      </section>

      <section aria-labelledby="backups">
        <div class="flex items-baseline justify-between gap-4 mb-3">
          <h2 id="backups" class="section-title">Backups</h2>
          <span class="text-[13px] text-muted-foreground">{bytes(dash.backup_bytes)} kept</span>
        </div>
        <div class="riveted px-4 sm:px-5 py-2">
          {#if dash.backups.length}
            <table class="w-full text-sm">
              <thead>
                <tr class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
                  <th class="font-medium py-2 pr-3">Environment</th>
                  <th class="font-medium py-2 pr-3 text-right">Last good</th>
                  <th class="font-medium py-2 text-right">Size</th>
                </tr>
              </thead>
              <tbody class="[&>tr>td]:border-t [&>tr>td]:py-2.5">
                {#each dash.backups as b}
                  <tr>
                    <td class="pr-3">
                      <span class="flex items-center gap-2.5 min-w-0">
                        <span class="light {stale(b.last_good) ? 'light-failed' : 'light-live'} !w-2 !h-2"></span>
                        <a href="#/apps/{b.app}/{b.environment}/backups" class="engraved text-[15px] truncate hover:text-brass">{b.app}/{b.environment}</a>
                      </span>
                    </td>
                    <td class="pr-3 text-right whitespace-nowrap {stale(b.last_good) ? 'text-destructive font-medium' : 'text-muted-foreground'}">
                      {b.last_good ? timeAgo(b.last_good) : "never"}
                    </td>
                    <td class="text-right tabular-nums text-muted-foreground whitespace-nowrap">
                      <span class="inline-flex items-center gap-2 justify-end">
                        {bytes(b.size)}
                        <span class="hidden sm:block w-16 h-1.5 rounded-full bg-foreground/10">
                          <span class="block h-full rounded-full bg-muted-foreground/70" style="width:{Math.max(3, (b.size / backupMax) * 100)}%"></span>
                        </span>
                      </span>
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          {:else}
            <p class="py-2 text-sm text-muted-foreground">No environment has been backed up yet.</p>
          {/if}
          {#if backupGiB.length > 1}
            <div class="border-t pt-3">
              <div class="flex items-baseline justify-between gap-3 text-[12px]">
                <span class="font-medium">Kept, last 30 days</span>
                <span class="text-muted-foreground">{backupGrowth >= 0 ? "+" : "−"}{bytes(Math.abs(backupGrowth))}</span>
              </div>
              <div class="mt-2">
                <TimeChart
                  height={72} from={start30()} to={now()} yMax={backupGiBMax} yTicks={[0, backupGiBMax]} unit={(v) => (v ? `${v} GiB` : "0")}
                  xTicks={[{ at: start30(), label: day(start30()) }, { at: now(), label: "Today" }]}
                  areas={[{ top: backupGiB, cls: "text-muted-foreground", opacity: 0.18, stroke: true }]}
                  lines={[{ points: backupGiB.slice(-1), label: bytes(dash.backup_bytes), cls: "text-foreground" }]}
                  label="Backup storage kept over 30 days, now {bytes(dash.backup_bytes)}."
                />
              </div>
            </div>
          {/if}
          <p class="text-[12px] text-muted-foreground border-t mt-2 pt-2.5 pb-1.5">Older than a week is flagged.</p>
        </div>
      </section>

      <section aria-labelledby="access">
        <div class="flex items-baseline justify-between gap-4 mb-3">
          <h2 id="access" class="section-title">Access, last 24 hours</h2>
          <a href="#/access/audit" class="text-[13px] text-link hover:underline underline-offset-2">Audit log</a>
        </div>
        <div class="riveted px-4 sm:px-5 py-2">
          <dl class="grid grid-cols-3 divide-x">
            <div class="px-2 first:pl-0 py-2">
              <dt class="text-[11px] uppercase tracking-[0.12em] font-medium text-muted-foreground">Actions</dt>
              <dd class="font-slab font-bold text-[1.4rem] leading-tight tabular-nums">{dash.access.actions}</dd>
              <dd class="text-[12px] text-muted-foreground">by {dash.access.actors} {dash.access.actors === 1 ? "person or key" : "people and keys"}</dd>
            </div>
            <div class="px-4 py-2">
              <dt class="text-[11px] uppercase tracking-[0.12em] font-medium text-muted-foreground">Denied</dt>
              <dd class="font-slab font-bold text-[1.4rem] leading-tight tabular-nums">{dash.access.denied}</dd>
              {#if dash.access.denied_by.length}<dd class="text-[12px] text-muted-foreground truncate">{dash.access.denied_by.join(", ")}</dd>{/if}
            </div>
            <div class="px-4 py-2">
              <dt class="text-[11px] uppercase tracking-[0.12em] font-medium text-muted-foreground whitespace-nowrap">Bad sign-ins</dt>
              <dd class="font-slab font-bold text-[1.4rem] leading-tight tabular-nums {dash.access.bad_sign_ins ? 'text-warning' : ''}">{dash.access.bad_sign_ins}</dd>
              {#if dash.access.bad_sign_ins}
                <dd class="text-[12px] text-muted-foreground">from {dash.access.bad_sign_in_sources.length} {dash.access.bad_sign_in_sources.length === 1 ? "address" : "addresses"}</dd>
              {/if}
            </div>
          </dl>
          <div class="border-t pt-3 pb-1">
            <div class="flex items-end gap-0.5 h-[50px]" role="img" aria-label={accessLabel}>
              {#each dash.access.hours as h}
                {@const flagged = h.denied + h.bad_sign_ins}
                <div
                  class="flex-1 h-full flex flex-col-reverse"
                  title="{hour(h.at)} · {h.actions} actions{h.denied ? `, ${h.denied} denied` : ''}{h.bad_sign_ins ? `, ${h.bad_sign_ins} bad sign-ins` : ''}"
                >
                  <div class="w-full rounded-[1.5px] bg-muted-foreground/60" style="height:{Math.max(1, (h.actions / accessMax) * 50)}px"></div>
                  {#if flagged}<div class="w-full rounded-[1.5px] bg-warning mb-px" style="height:{(flagged / accessMax) * 50}px"></div>{/if}
                </div>
              {/each}
            </div>
            <div class="flex justify-between text-[10px] text-muted-foreground mt-1 tabular-nums">
              <span>{hour(dash.access.hours[0].at)}</span><span>{hour(dash.access.hours[12].at)}</span><span>now</span>
            </div>
            <div class="flex items-center gap-4 text-[12px] text-muted-foreground mt-1">
              <span class="inline-flex items-center gap-1.5"><span class="w-2.5 h-2.5 rounded-[2px] bg-muted-foreground/60"></span>actions</span>
              <span class="inline-flex items-center gap-1.5"><span class="w-2.5 h-2.5 rounded-[2px] bg-warning"></span>denied or bad sign-in</span>
            </div>
          </div>
          <p class="border-t mt-2 py-2.5 text-[13px] flex items-center gap-2.5">
            <KeyRound class="w-3.5 h-3.5 text-muted-foreground shrink-0" />
            <a href="#/access/keys" class="text-link hover:underline underline-offset-2">Review API keys</a>
          </p>
        </div>
      </section>

      {#if registry?.enabled}
        <section aria-labelledby="registry">
          <div class="flex items-baseline justify-between gap-4 mb-3">
            <h2 id="registry" class="section-title">Registry</h2>
            <a href="#/registry" class="text-[13px] text-link hover:underline underline-offset-2">Repositories</a>
          </div>
          <div class="riveted px-4 sm:px-5 py-3">
            <div class="flex items-baseline justify-between gap-3 text-sm">
              <span>
                <span class="font-semibold">{bytes(registry.usage?.bytes)}</span>
                <span class="text-muted-foreground">in {registry.repositories ?? 0} {registry.repositories === 1 ? "repository" : "repositories"}</span>
              </span>
              {#if registry.usage?.unused}<span class="text-[12px] text-muted-foreground">{bytes(registry.usage.unused)} unreferenced</span>{/if}
            </div>
            {#if regAll.length > 1}
              <div class="mt-3">
                <TimeChart
                  height={96} from={start30()} to={now()} yMax={regMax} yTicks={[0, regMax / 2, regMax]} unit={(v) => (v ? `${v} GiB` : "0")}
                  xTicks={[{ at: start30(), label: day(start30()) }, { at: now(), label: "Today" }]}
                  areas={[
                    { top: regAll, bottom: regIn, cls: "text-brass", opacity: 0.35 },
                    { top: regIn, cls: "text-brass", opacity: 0.85 },
                  ]}
                  lines={[{ points: regAll, label: bytes(registry.usage?.bytes), cls: "text-foreground", strong: true }]}
                  label="Registry storage over 30 days, now {bytes(registry.usage?.bytes)}, of which {bytes(registry.usage?.unused)} is unreferenced."
                />
              </div>
              <div class="flex items-center gap-4 text-[12px] text-muted-foreground mt-1">
                <span class="inline-flex items-center gap-1.5"><span class="w-2.5 h-2.5 rounded-[2px] bg-brass"></span>in use</span>
                <span class="inline-flex items-center gap-1.5"><span class="w-2.5 h-2.5 rounded-[2px] bg-brass/35"></span>unreferenced</span>
                <span class="ml-auto">30 days</span>
              </div>
            {/if}
            {#if registry.recent_pushes?.length}
              <ul class="mt-3 border-t text-[13px]">
                {#each registry.recent_pushes.slice(0, 3) as p}
                  <li class="flex items-baseline justify-between gap-3 py-2 border-b last:border-0">
                    <span class="font-mono text-[12px] truncate">{p.repo}:{p.tag}</span>
                    <span class="text-muted-foreground whitespace-nowrap">{p.pushed_by} · {timeAgo(p.pushed_at)}</span>
                  </li>
                {/each}
              </ul>
            {/if}
          </div>
        </section>
      {/if}
    </div>
  </div>
{/if}
