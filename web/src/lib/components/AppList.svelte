<script lang="ts">
  import { onMount } from "svelte";
  import { api, type AppSummary, type Container, ApiError } from "$lib/api";
  import { timeAgo, timeUntil, shortImage } from "$lib/format";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import Readouts from "./ui/Readouts.svelte";
  import DeployHistory from "./DeployHistory.svelte";
  import Gauge from "./Gauge.svelte";
  import { can, canEverywhere } from "$lib/session";
  import { updateSummary } from "$lib/updates";
  import { GitBranch, Clock, Search, ExternalLink, Rocket, ArrowUpCircle, TerminalSquare, ChevronRight } from "lucide-svelte";
  import { quarantined } from "$lib/security";
  import AppIcon from "./ui/AppIcon.svelte";

  type State = "all" | "failed" | "deploying" | "live" | "idle" | "previews";
  type Grouping = "app" | "server";

  let items = $state<AppSummary[]>([]);
  let loaded = $state(false);
  let error = $state<string | null>(null);
  let filter = $state("");
  let shown = $state<State>("all");
  let grouping = $state<Grouping>("app");
  // Containers per node, keyed "node/app/env"; a node that can't be read is
  // left out rather than failing the page
  let containers = $state<Map<string, Container[]>>(new Map());
  let containersLoaded = $state(false);
  // Environments shown with their containers
  let expanded = $state(new Set<number>());
  function toggle(id: number) {
    const s = new Set(expanded);
    if (!s.delete(id)) s.add(id);
    expanded = s;
  }


  const name = (i: AppSummary) => `${i.environment.app}/${i.environment.name}`;
  const status = (i: AppSummary) => i.latest_deployment?.status ?? "none";

  const inQuarantine = (i: AppSummary) => quarantined(i.environment.quarantine);

  // Each environment lands in exactly one of these, worst first
  function stateOf(i: AppSummary): Exclude<State, "all" | "previews"> {
    if (inQuarantine(i)) return "idle";
    const s = status(i);
    if (s === "failed") return "failed";
    if (s === "running" || s === "pending") return "deploying";
    return i.current_deployment ? "live" : "idle";
  }

  let counts = $derived.by(() => {
    const c = { all: items.length, failed: 0, deploying: 0, live: 0, idle: 0, previews: 0 };
    for (const i of items) {
      c[stateOf(i)]++;
      if (i.environment.is_preview) c.previews++;
    }
    return c;
  });
  let servers = $derived([...new Set(items.map((i) => i.environment.server))].sort());
  let appCount = $derived(new Set(items.map((i) => i.environment.app)).size);
  let deploying = $derived(items.filter((i) => stateOf(i) === "deploying"));

  // The state of the harbour in one sentence, worst news first
  let headline = $derived.by(() => {
    const n = items.length;
    const failed = items.filter((i) => stateOf(i) === "failed");
    const held = items.filter(inQuarantine);
    const idle = items.filter((i) => stateOf(i) === "idle" && !inQuarantine(i));
    const live = n - failed.length - deploying.length - idle.length - held.length;
    const list = (xs: AppSummary[]) => (xs.length <= 2 ? xs.map(name).join(" and ") : `${xs.length} environments`);
    const parts: string[] = [];
    if (held.length) parts.push(`${list(held)} ${held.length === 1 ? "is" : "are"} in quarantine.`);
    if (failed.length) parts.push(`${list(failed)} ${failed.length === 1 ? "failed its" : "failed their"} last deploy.`);
    if (deploying.length) parts.push(`${list(deploying)} ${deploying.length === 1 ? "is" : "are"} deploying.`);
    if (idle.length) parts.push(`${list(idle)} ${idle.length === 1 ? "isn't" : "aren't"} running.`);
    // Deployed fine, but a container has since crashed or turned unhealthy
    const hurt = items.filter((i) => stateOf(i) === "live" && containersOf(i).some((c) => health(c) === "failed"));
    if (hurt.length) parts.push(`${list(hurt)} ${hurt.length === 1 ? "has a container down" : "have containers down"}.`);
    if (!parts.length) return n === 1 ? `${name(items[0])} is running.` : `All ${n} environments are running.`;
    const rest = live - hurt.length;
    if (rest > 0) parts.push(rest === 1 ? "The other one is running." : `The other ${rest} are running.`);
    return parts.join(" ");
  });

  let query = $derived(filter.trim().toLowerCase());
  let visible = $derived(
    items.filter((i) => {
      if (shown === "previews" ? !i.environment.is_preview : shown !== "all" && stateOf(i) !== shown) return false;
      if (!query) return true;
      const host = i.current_deployment?.spec?.hostnames?.join(" ") ?? "";
      return [name(i), i.environment.server, host, i.latest_deployment?.image ?? ""].some((s) => s.toLowerCase().includes(query));
    })
  );

  // Long-lived environments first, then previews; prod last among them reads
  // oddly, so the usual ladder goes dev, staging, prod
  const ladder = ["dev", "development", "test", "qa", "staging", "stage", "prod", "production"];
  const rank = (n: string) => (ladder.includes(n) ? ladder.indexOf(n) : ladder.length);
  function byEnv(a: AppSummary, b: AppSummary) {
    return (
      Number(a.environment.is_preview) - Number(b.environment.is_preview) ||
      rank(a.environment.name) - rank(b.environment.name) ||
      a.environment.name.localeCompare(b.environment.name)
    );
  }

  let groups = $derived.by(() => {
    const by = grouping;
    const key = (i: AppSummary) => (by === "app" ? i.environment.app : i.environment.server);
    const map = new Map<string, AppSummary[]>();
    for (const i of visible) map.set(key(i), [...(map.get(key(i)) ?? []), i]);
    return [...map.entries()]
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([title, envs]) => ({
        title,
        envs: envs.sort((a, b) =>
          by === "app" ? byEnv(a, b) : a.environment.app.localeCompare(b.environment.app) || byEnv(a, b)
        ),
      }));
  });

  onMount(() => {
    load();
    // Poll quickly while something deploys, slowly otherwise
    let timer: ReturnType<typeof setTimeout>;
    const tick = () => {
      timer = setTimeout(
        async () => {
          if (!document.hidden) await load();
          tick();
        },
        deploying.length ? 2000 : 15000
      );
    };
    tick();
    return () => clearTimeout(timer);
  });

  // Containers change less often than deploys, and reading them inspects
  // every one, so they refresh on their own slower clock
  let containersAt = 0;
  async function loadContainers() {
    containersAt = Date.now();
    const nodes = [...new Set(items.map((i) => i.environment.server))];
    const results = await Promise.allSettled(nodes.map((n) => api.containers.list(n)));
    const map = new Map<string, Container[]>();
    results.forEach((r, i) => {
      if (r.status !== "fulfilled") return;
      for (const c of r.value ?? []) {
        if (!c.app || !c.env) continue;
        const k = `${nodes[i]}/${c.app}/${c.env}`;
        map.set(k, [...(map.get(k) ?? []), c]);
      }
    });
    containers = map;
    containersLoaded = true;
  }

  async function load() {
    try {
      items = await api.apps.list();
      error = null;
      loaded = true;
      if (Date.now() - containersAt > (deploying.length ? 5000 : 30000)) loadContainers().catch(() => {});
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load apps";
    }
  }

  const containersOf = (i: AppSummary): Container[] =>
    (containers.get(`${i.environment.server}/${i.environment.app}/${i.environment.name}`) ?? []).slice().sort((a, b) =>
      label(a).localeCompare(label(b))
    );
  // The service a container is, the same in every environment: its compose
  // service, or for an image app, the app itself
  const label = (c: Container) => c.labels?.["com.docker.compose.service"] || c.app || c.name.replace(/^\//, "");
  function health(c: Container): "live" | "deploying" | "failed" | "off" {
    const h = c.state.Health?.Status;
    if (c.state.Status === "restarting" || h === "unhealthy" || (c.state.Status === "exited" && c.state.ExitCode !== 0)) return "failed";
    if (h === "starting" || c.state.Status === "created") return "deploying";
    return c.state.Running ? "live" : "off";
  }
  function containerNote(c: Container) {
    if (c.state.Running) {
      const up = `up ${timeAgo(c.state.StartedAt).replace(" ago", "")}`;
      const h = c.state.Health?.Status;
      return [up, h && h !== "healthy" ? h : "", c.restarts ? `${c.restarts} ${c.restarts === 1 ? "restart" : "restarts"}` : ""].filter(Boolean).join(", ");
    }
    if (c.state.Status === "exited") return `exited ${c.state.ExitCode}${c.state.OOMKilled ? ", out of memory" : ""}`;
    return c.state.Status;
  }
  let totals = $derived.by(() => {
    let all = 0, running = 0;
    for (const cs of containers.values()) for (const c of cs) (all++, c.state.Running && running++);
    return { all, running };
  });

  // How far back an environment's recent deploys go, e.g. "5d"
  function spanOf(h: AppSummary["history"]) {
    const ms = Date.now() - new Date(h[0].created_at).getTime();
    const m = ms / 60_000;
    return m < 60 ? `${Math.max(1, Math.round(m))}m` : m < 1440 ? `${Math.round(m / 60)}h` : `${Math.round(m / 1440)}d`;
  }

  const href = (i: AppSummary) =>
    `#/apps/${encodeURIComponent(i.environment.app)}/${encodeURIComponent(i.environment.name)}`;
</script>

<!-- What the latest deploy did, in a few words -->
{#snippet release(item: AppSummary)}
  {@const latest = item.latest_deployment}
  {@const current = item.current_deployment}
  {#if inQuarantine(item)}
    <span class="text-warning font-medium">{item.environment.quarantine === "deploying" ? "Quarantine, being lifted" : "In quarantine"}</span>
  {:else if latest?.status === "failed"}
    <span class="text-destructive font-medium">#{latest.id} failed</span>{#if current}<span class="text-muted-foreground">, #{current.id} serving</span>{/if}
  {:else if latest?.status === "running"}
    <span class="text-warning font-medium">#{latest.id} deploying</span>
  {:else if latest?.status === "pending"}
    <span class="text-warning font-medium">#{latest.id} queued</span>
  {:else if current}
    <span class="text-muted-foreground">#{current.id}</span>
    <span class="font-mono text-[12px]" title={current.image}>{current.image.includes(",") ? `${current.image.split(",").length} images` : shortImage(current.image).replace(`${item.environment.app}:`, ":")}</span>
    {@render updateMark(item)}
  {:else}
    <span class="text-muted-foreground">Nothing running</span>
  {/if}
{/snippet}

<!-- A quiet mark when a newer version is out -->
{#snippet updateMark(item: AppSummary)}
  {#if item.update?.status === "available"}
    <span class="inline-flex items-center gap-1 ml-1 text-[12px] text-brass font-medium" title="{updateSummary(item.update)}. Open the environment to update.">
      <ArrowUpCircle class="w-3.5 h-3.5" /> update
    </span>
  {/if}
{/snippet}

<!-- An environment: one quiet line, its containers a click away -->
{#snippet row(item: AppSummary)}
  {@const env = item.environment}
  {@const latest = item.latest_deployment}
  {@const hosts = item.current_deployment?.spec?.hostnames ?? latest?.spec?.hostnames ?? []}
  {@const cs = containersOf(item)}
  {@const bad = inQuarantine(item) ? [] : cs.filter((c) => health(c) === "failed")}
  {@const running = cs.filter((c) => c.state.Running).length}
  {@const open = expanded.has(env.id)}
  {@const st = stateOf(item)}
  <li class="border-b border-border/70 last:border-0">
    <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
    <div
      class="grid grid-cols-[auto_minmax(0,1fr)_auto] md:grid-cols-[auto_minmax(0,13rem)_minmax(0,1fr)_5.5rem_4.5rem_auto] lg:grid-cols-[auto_minmax(0,13rem)_minmax(0,1fr)_auto_5.5rem_4.5rem_auto] items-center gap-x-4 px-3 sm:px-4 py-2.5 cursor-pointer hover:bg-plate/50 {open ? 'bg-plate/40' : ''}"
      onclick={(e) => (e.target as HTMLElement).closest("a") || toggle(env.id)}
    >
      <Gauge status={st === "idle" ? "none" : st === "live" && bad.length ? "degraded" : status(item)} size={30} sweep class="shrink-0 -my-1" />
      <div class="min-w-0">
        <a href={href(item)} class="hover:text-brass">{@render envName(item, grouping === "server")}</a>
        <p class="md:hidden text-[12px] text-muted-foreground truncate">{@render release(item)}</p>
      </div>
      <div class="hidden md:flex items-baseline gap-x-3 min-w-0 text-[13px]">
        <span class="shrink-0">{@render release(item)}</span>
        {#if bad.length}
          <span class="text-destructive truncate">{bad.map((c) => `${label(c)} ${containerNote(c)}`).join(", ")}</span>
        {:else if hosts.length}
          <a href="https://{hosts[0]}" target="_blank" rel="noreferrer" class="text-link hover:underline truncate" title={hosts.join("\n")}>{hosts[0]}</a>
          {#if hosts.length > 1}<span class="text-[12px] text-muted-foreground shrink-0">+{hosts.length - 1}</span>{/if}
        {:else if env.expires_at}
          <span class="text-[12px] text-muted-foreground inline-flex items-center gap-1 shrink-0"><Clock class="w-3 h-3" />{timeUntil(env.expires_at)} left</span>
        {/if}
      </div>
      <span class="hidden lg:flex items-center gap-2.5">
        <DeployHistory history={item.history} />
        {@render historyNote(item.history)}
      </span>
      <span class="hidden md:inline-flex items-center gap-2 text-[12px] tabular-nums text-muted-foreground" title="{running} of {cs.length} containers running">
        {#if cs.length}
          <span class="inline-flex gap-[3px]">{#each cs.slice(0, 5) as c}<span class="light light-{health(c)} !w-1.5 !h-1.5 !animate-none"></span>{/each}</span>
          <span class={bad.length ? "text-destructive" : ""}>{running}/{cs.length}</span>
        {/if}
      </span>
      <span class="hidden md:block text-right text-[12px] text-muted-foreground whitespace-nowrap" title={latest ? new Date(latest.created_at).toLocaleString() : ""}>
        {latest ? timeAgo(latest.created_at) : ""}
      </span>
      <button
        class="h-7 w-7 inline-flex items-center justify-center rounded text-muted-foreground hover:text-foreground hover:bg-muted"
        aria-expanded={open} aria-label="{open ? 'Hide' : 'Show'} the containers of {name(item)}"
        onclick={(e) => (e.stopPropagation(), toggle(env.id))}
      >
        <ChevronRight class="w-4 h-4 transition-transform {open ? 'rotate-90' : ''}" />
      </button>
    </div>

    {#if open}
      <div class="pl-[3.625rem] sm:pl-[3.875rem] pr-3 sm:pr-4 pb-3 pt-0.5 bg-plate/40">
        {#if cs.length}
          <ul class="divide-y divide-border/60 border-y border-border/60">
            {#each cs as c (c.id)}
              {@const h = health(c)}
              <li class="grid grid-cols-[auto_minmax(0,9rem)_minmax(0,1fr)_auto] sm:grid-cols-[auto_minmax(0,10rem)_minmax(0,1fr)_auto_auto] items-center gap-x-3 py-1.5 text-[13px]">
                <span class="light light-{h} !w-2 !h-2 {h === 'live' ? '!animate-none' : ''}"></span>
                <span class="flex items-center gap-2 min-w-0 font-medium" title={c.name.replace(/^\//, "")}><AppIcon image={c.image} service={label(c)} class="size-3.5 text-muted-foreground" /><span class="truncate">{label(c)}</span></span>
                <span class="font-mono text-[12px] text-muted-foreground truncate" title={c.image}>{shortImage(c.image)}</span>
                <span class="hidden sm:block text-[12px] whitespace-nowrap {h === 'failed' ? 'text-destructive' : 'text-muted-foreground'}">{containerNote(c)}</span>
                {#if c.state.Running && $can("containers.shell", { server: env.server, app: env.app, env: env.name })}
                  <a
                    href="#/shell/{encodeURIComponent(env.server)}/{encodeURIComponent(c.id)}"
                    class="h-6 w-6 inline-flex items-center justify-center rounded text-muted-foreground hover:text-foreground hover:bg-muted"
                    title="Shell in {label(c)}" aria-label="Shell in {label(c)}"
                  ><TerminalSquare class="w-3.5 h-3.5" /></a>
                {:else}<span class="w-6"></span>{/if}
              </li>
            {/each}
          </ul>
        {:else}
          <p class="text-[13px] text-muted-foreground py-1.5">{containersLoaded ? `No containers on ${env.server}.` : "Reading containers…"}</p>
        {/if}
        <p class="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-[12px] text-muted-foreground">
          <span>on {env.server}</span>
          {#if latest?.created_by}<span>deployed by {latest.created_by}</span>{/if}
          {#each hosts as h}
            <a href="https://{h}" target="_blank" rel="noreferrer" class="text-link hover:underline inline-flex items-center gap-1">{h}<ExternalLink class="w-3 h-3 opacity-60" /></a>
          {/each}
          <a href={href(item)} class="ml-auto font-medium text-link hover:underline">Deployments and logs →</a>
        </p>
      </div>
    {/if}
  </li>
{/snippet}

<!-- What the strip shows, in words: how many, how many failed, over how long -->
{#snippet historyNote(h: AppSummary["history"])}
  {@const failed = h.filter((d) => d.status === "failed").length}
  <span class="w-[6.5rem] text-[12px] leading-tight text-muted-foreground tabular-nums">
    {#if h.length}
      <span class="block">{h.length} {h.length === 1 ? "deploy" : "deploys"}{#if h.length > 1}<span class="opacity-75"> / {spanOf(h)}</span>{/if}</span>
      <span class="block {failed ? 'text-destructive' : ''}">{failed ? `${failed} failed` : "none failed"}</span>
    {:else}
      <span class="block">no deploys</span>
    {/if}
  </span>
{/snippet}

{#snippet envName(item: AppSummary, withApp: boolean)}
  {@const env = item.environment}
  <span class="flex items-center gap-1.5 min-w-0">
    {#if withApp}<AppIcon app="{env.app}/{env.name}" class="size-4 text-brass" /><span class="engraved text-muted-foreground truncate">{env.app}/</span>{/if}
    <span class="engraved text-[16px] truncate">{env.name}</span>
    {#if env.is_preview}
      <GitBranch class="w-3.5 h-3.5 shrink-0 text-muted-foreground" aria-label="Preview of {env.branch}" />
    {/if}
  </span>
{/snippet}


{#if error}
  <Alert class="mb-6">{error}</Alert>
{/if}

{#if !loaded}
  {#if !error}<Loading label="Reading the gauges" />{/if}
{:else if items.length === 0}
  <h1 class="page-title text-[2.25rem]">Nothing is deployed yet.</h1>
  <div class="mt-8 grid grid-cols-1 md:grid-cols-2 gap-5 max-w-4xl">
    {#if $can("apps.deploy")}
      <section class="riveted px-6 py-6">
        <h2 class="section-title">Launch from here</h2>
        <p class="text-sm text-muted-foreground mt-1.5">
          Run a container image, or a compose stack from a Git repository, like Sentry or Plausible. Nothing to
          set up first.
        </p>
        <a href="#/launch" class="brass-fill font-semibold inline-flex items-center gap-2 h-10 px-4 rounded-md text-sm mt-5">
          <Rocket class="w-4 h-4" /> Launch an app
        </a>
      </section>
    {/if}
    <section class="riveted px-6 py-6 text-muted-foreground">
      <h2 class="section-title text-foreground">Deploy your own code</h2>
      <p class="text-sm mt-1.5">From a repository, with the CLI:</p>
      <pre class="terminal rounded-md px-5 py-4 text-[13px] mt-3 overflow-x-auto">docktrine init        <span class="opacity-60"># writes docktrine.yaml</span>
docktrine deploy dev</pre>
      <p class="text-sm mt-3">It shows up here as soon as the first deploy starts.</p>
    </section>
    {#if $canEverywhere("import.run")}
      <section class="riveted px-6 py-6 md:col-span-2">
        <h2 class="section-title">Moving from Portainer?</h2>
        <p class="text-sm text-muted-foreground mt-1.5">
          Take over its stacks and containers as they run, volumes and all, without restarting them.
        </p>
        <a href="#/import" class="text-sm font-medium text-link hover:underline underline-offset-2 inline-block mt-3">Import from Portainer</a>
      </section>
    {/if}
  </div>
{:else}
  <header class="mb-6 flex flex-wrap items-start justify-between gap-x-6 gap-y-4">
    <div class="min-w-0">
      <h1 class="font-slab font-bold text-[1.6rem] sm:text-[1.85rem] leading-[1.2] max-w-4xl text-balance break-words">{headline}</h1>
      <p class="text-muted-foreground mt-1.5">
        {appCount} {appCount === 1 ? "app" : "apps"} in {items.length}
        {items.length === 1 ? "environment" : "environments"}, on {servers.length}
        {servers.length === 1 ? "node" : "nodes"}{#if totals.all}, running
          <span class={totals.running < totals.all ? "text-warning" : ""}>{totals.running} of {totals.all} containers</span>{/if}.
      </p>
    </div>
    <div class="flex items-center gap-4 shrink-0">
      {#if $canEverywhere("import.run")}
        <a href="#/import" class="text-sm font-medium text-muted-foreground hover:text-foreground">Import from Portainer</a>
      {/if}
      {#if $can("apps.deploy")}
        <a href="#/launch" class="brass-fill font-semibold inline-flex items-center gap-2 h-9 px-3.5 rounded-md text-sm shrink-0">
          <Rocket class="w-4 h-4" /> Launch an app
        </a>
      {/if}
    </div>
  </header>

  <Readouts
    bind:selected={shown}
    items={[
      { id: "all", label: "Environments", count: counts.all },
      { id: "live", label: "Live", count: counts.live, light: "light-live" },
      { id: "deploying", label: "Deploying", count: counts.deploying, light: "light-deploying" },
      { id: "failed", label: "Failed", count: counts.failed, light: "light-failed" },
      { id: "idle", label: "Not running", count: counts.idle, light: "light-off" },
      { id: "previews", label: "Previews", count: counts.previews },
    ]}
  />

  <div class="mt-5 mb-4 flex flex-wrap items-center gap-2">
    <div class="relative flex-1 min-w-48 sm:max-w-72">
      <Search class="w-4 h-4 absolute left-3 top-3 text-muted-foreground pointer-events-none" />
      <input bind:value={filter} type="search" placeholder="App, host, node or image" aria-label="Filter environments" class="input pl-9" />
    </div>
    <label class="flex items-center gap-2 text-sm text-muted-foreground ">
      <span class="hidden sm:inline">Group by</span>
      <select bind:value={grouping} class="input w-auto h-10" aria-label="Group by">
        <option value="app">app</option>
        <option value="server">node</option>
      </select>
    </label>
  </div>

  {#if groups.length === 0}
    <p class="text-muted-foreground py-6">
      Nothing {shown === "all" ? "" : `${shown === "idle" ? "stopped" : shown} `}matches{query ? ` “${filter}”` : ""}.
    </p>
  {:else}
    <div class="riveted py-1.5">
      {#each groups as group (group.title)}
        <section aria-label={group.title}>
          <h2 class="flex items-baseline gap-2 px-4 sm:px-5 pt-3 pb-1.5 border-b-2 border-border">
            {#if grouping === "app"}<AppIcon app={group.title} class="size-4 self-center text-brass" />{/if}
            <span class="engraved text-[1.1rem]">{group.title}</span>
            <span class="text-[12px] text-muted-foreground">{group.envs.length}</span>
          </h2>
          <ul>
            {#each group.envs as item (item.environment.id)}
              {@render row(item)}
            {/each}
          </ul>
        </section>
      {/each}
    </div>
  {/if}
{/if}
