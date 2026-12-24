<script lang="ts">
  // One route (#/routes/<id>): where it listens, its backends and their
  // health, its traffic over time, TLS, load balancing, its firewall and
  // other settings.
  import { api, ApiError, type LBRoute, type LBStatus, type LBCertificates, type LBSettings, type RouteState } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import StatusBadge from "../ui/StatusBadge.svelte";
  import { Pencil, Trash2, Power, ArrowLeft } from "lucide-svelte";
  import AppIcon from "../ui/AppIcon.svelte";
  import RouteDiagram from "./RouteDiagram.svelte";
  import TrafficChart from "./TrafficChart.svelte";
  import BalancingSection from "./BalancingSection.svelte";
  import RouteFirewall from "../firewall/RouteFirewall.svelte";
  import { stoppedLastDay } from "../firewall/stopped";
  import { diagramWaf, effective, inspectable } from "../firewall/util";
  import RouteForm from "./RouteForm.svelte";
  import { sourceLabel, targets, isL4, portState, portLabel, health, levelClass, count, ms, daysLeft, expiring, manyErrors, errorRate, inNetwork, tlsLabel, isPrivate } from "./util";

  let { route, routes, settings: lbSettings, status, certs, manage, closed, live, stateError, onchange }: {
    route: LBRoute;
    routes: LBRoute[];
    settings: LBSettings | null;
    status: LBStatus | null;
    certs: LBCertificates | null;
    manage: boolean;
    // The private network's CIDR, when this person may not route to it
    closed: string;
    live?: RouteState;
    stateError: string | null;
    onchange: () => void;
  } = $props();

  let editing = $state(false);
  let editable = $derived(manage && (route.source === "custom" || route.source === "imported"));
  // It goes where they may not route: any save would be refused
  let refused = $derived(editable ? inNetwork(route.backends, closed) : "");
  let h = $derived(health(route, live, stateError));
  let ps = $derived(portState(route, status));
  let t = $derived(live?.traffic);
  const light: Record<string, string> = { ok: "succeeded", warn: "pending", bad: "failed", none: "exited" };
  const backendLevel: Record<string, string> = { healthy: "ok", unhealthy: "bad", draining: "warn", not_checked: "none", unknown: "none" };

  async function remove() {
    let warning = "";
    try {
      warning = (await api.routes.remove(route.id, true)).warning ?? "";
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't delete the route", "error");
      return;
    }
    const ok = await confirmAction({
      title: `Delete route ${route.name}?`,
      message: `${targets(route).join(", ")}${warning ? `: ${warning}` : ""}.`,
      confirmLabel: "Delete route",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.routes.remove(route.id);
      toast(`Deleted route ${route.name}`);
      location.hash = "#/routes";
      onchange();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't delete the route", "error");
    }
  }

  // Turn it on or off, sending the rest back as it is
  async function toggle() {
    try {
      const p = await api.routes.save({ ...route, enabled: !route.enabled });
      toast(route.enabled ? `Route ${route.name} is off` : p.loaded ? `Route ${route.name} is live` : `Route ${route.name} is on; the load balancer will load it when it can`);
      onchange();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't change the route", "error");
    }
  }

  // The settings that aren't balancing, as label and value
  let settings = $derived.by(() => {
    const o = route.options;
    const out: [string, string][] = [];
    if (route.match?.path_prefixes?.length) out.push(["Paths", route.match.path_prefixes.join(", ")]);
    if (o.redirect) out.push(["Redirects to", `${o.redirect.to}${o.redirect.keep_path ? " (keeps the path)" : ""}`]);
    if (!isL4(route)) {
      out.push(["WebSockets", o.websockets === false ? "off" : "on"]);
      out.push(["HSTS", o.hsts === false ? "off" : "on"]);
      if (o.basic_auth?.length) out.push(["Basic auth", o.basic_auth.map((u) => u.username).join(", ")]);
      if (o.max_body_size) out.push(["Largest request body", `${o.max_body_size} bytes`]);
      if (o.response_timeout) out.push(["Response timeout", o.response_timeout]);
    } else {
      out.push(["Visitor's address", o.proxy_protocol && o.proxy_protocol !== "off" ? `PROXY protocol ${o.proxy_protocol}` : "not sent"]);
      if (o.idle_timeout) out.push(["Session idle timeout", o.idle_timeout]);
      if (o.starttls) out.push(["STARTTLS", o.starttls]);
    }
    out.push(["Only from", o.allow_ips?.length ? o.allow_ips.join(", ") : "anywhere"]);
    if (o.deny_ips?.length) out.push(["Never from", o.deny_ips.join(", ")]);
    out.push(["Priority", String(route.priority)]);
    out.push(["Changed", timeAgo(route.updated_at)]);
    return out;
  });

  let tlsText = $derived(tlsLabel(route, certs));
  // The firewall in the diagram, with what it stopped in the last day
  let stopped = $state<number | null>(null);
  let fw = $derived(lbSettings && inspectable(route) ? effective(route, lbSettings.firewall ?? {}) : null);
  $effect(() => {
    if (fw) stoppedLastDay(route.id, fw.mode).then((n) => (stopped = n));
  });
  let waf = $derived(fw ? diagramWaf(route, fw, stopped) : undefined);
  let served = $derived(certs ? (route.hostnames ?? []).map((host) => ({ host, c: certs!.served.find((s) => s.hostname === host) })) : []);
</script>

{#snippet backupTag()}<span class="ml-2 inline-block rounded border border-dashed border-muted-foreground/60 px-1.5 text-[11px] text-muted-foreground" title="Used only when every main backend is down">backup</span>{/snippet}

<a href="#/routes" class="inline-flex items-center gap-1.5 text-sm text-muted-foreground hover:text-foreground"><ArrowLeft class="size-4" /> Routes</a>

<header class="mt-3 mb-6 flex flex-wrap items-start justify-between gap-4">
  <div class="min-w-0">
    <h1 class="page-title flex items-center gap-3 min-w-0">
      <span title={h.title} class="shrink-0"><StatusBadge status={light[h.level]} label={false} /></span>
      <span class="truncate" title={route.name}>{route.name}</span>
    </h1>
    <p class="text-muted-foreground mt-1.5 text-sm">
      {#if route.source === "generated" && route.app}
        The route of app <a href="#/apps/{encodeURIComponent(route.app)}/{encodeURIComponent(route.env ?? '')}" class="text-link hover:underline"><AppIcon app="{route.app}/{route.env}" class="inline size-4 -mt-0.5 mr-1" />{route.app}/{route.env}</a>, from its deploys.
      {:else if route.source === "system"}Docktrine's own route.
      {:else}A {sourceLabel[route.source]} route.{/if}
      {route.kind.toUpperCase()}, {route.enabled ? "on" : "off"}.
    </p>
  </div>
  {#if editable}
    <div class="flex flex-wrap gap-2">
      <Button variant="outline" onclick={toggle} disabled={!!refused}><Power /> {route.enabled ? "Turn off" : "Turn on"}</Button>
      <Button variant="outline" onclick={() => (editing = true)}><Pencil /> Edit</Button>
      <Button variant="outline" class="hover:text-destructive" onclick={remove}><Trash2 /> Delete</Button>
    </div>
  {/if}
</header>

{#if refused}
  <Alert kind="warning" class="mb-4"><span data-testid="network-note"><span class="font-mono">{refused}</span> is on the WireGuard network: keeping this route there needs the <code>network.route</code> permission, which you don't have. You can point it elsewhere or delete it.</span></Alert>
{/if}

<!-- Now: health, traffic over the last 5 minutes, where it listens -->
<div class="riveted px-4 sm:px-6 py-4 grid gap-x-8 gap-y-4 grid-cols-2 lg:grid-cols-4 text-sm" data-testid="route-summary">
  <div class="col-span-2 lg:col-span-1 min-w-0">
    <p class="text-[11px] uppercase tracking-[0.12em] text-muted-foreground">Listens on</p>
    {#each targets(route) as x}<p class="font-mono text-[13px] break-all">{x}</p>{/each}
    {#if isPrivate(route)}<p class="text-[12.5px] text-muted-foreground" data-testid="route-private">Private: only on the WireGuard network</p>{/if}
    {#if ps}<p class="text-[12.5px] {ps.state === 'open' ? 'text-muted-foreground' : ps.state === 'not loaded' || ps.state === 'unmanaged' ? 'text-warning' : 'text-destructive'}" title={[ps.held_by ? `held by ${ps.held_by}` : "", ps.message ?? ""].filter(Boolean).join(": ")}>{portLabel[ps.state] ?? ps.state}{ps.message ? `: ${ps.message}` : ""}</p>{/if}
  </div>
  <div>
    <p class="text-[11px] uppercase tracking-[0.12em] text-muted-foreground">Health</p>
    <p class="font-semibold {levelClass[h.level]}" data-testid="route-health">{h.text}</p>
  </div>
  <div>
    <p class="text-[11px] uppercase tracking-[0.12em] text-muted-foreground">Last 5 minutes</p>
    {#if !route.enabled}<p class="text-muted-foreground">off</p>
    {:else if !t}<p class="text-muted-foreground">unknown</p>
    {:else if !t.measured}<p class="text-muted-foreground" title={t.why}>not measured</p>
    {:else if isL4(route)}
      <p><strong class="tabular-nums">{count(t.connections)}</strong> {route.kind === "udp" ? "sessions" : "connections"}</p>
      <p class="text-[12px] text-muted-foreground">Errors and latency aren't measured for {route.kind.toUpperCase()}</p>
    {:else}
      <p><strong class="tabular-nums">{count(t.requests)}</strong> requests{#if t.requests}, <span class={manyErrors(live) ? "text-destructive" : "text-muted-foreground"}>{count(t.errors_5xx)} 5xx{#if manyErrors(live)} ({Math.round(errorRate(live) * 100)}%){/if}</span>{/if}</p>
      <p class="text-[12px] text-muted-foreground">p50 {ms(t.p50_ms)} · p95 {ms(t.p95_ms)}</p>
    {/if}
  </div>
  <div class="min-w-0">
    <p class="text-[11px] uppercase tracking-[0.12em] text-muted-foreground">TLS</p>
    <p class="text-[13px]">{tlsText}</p>
    {#each served as { host, c }}
      <p class="text-[12.5px] truncate" title={c ? `${c.issuer}, ${c.names?.join(", ")}, checked ${timeAgo(c.checked_at)}` : ""} data-testid="cert-cell">
        {#if served.length > 1}<span class="font-mono text-muted-foreground">{host}: </span>{/if}
        {#if !c}<span class="text-muted-foreground">not checked</span>
        {:else if c.missing}<span class="text-destructive">none yet{c.error ? `: ${c.error}` : ""}</span>
        {:else}<span class={expiring(c) ? "text-destructive" : "text-muted-foreground"}>{c.certificate_id ? "uploaded" : c.issuer}, {daysLeft(c)}d left</span>{/if}
      </p>
    {/each}
  </div>
</div>

{#if route.enabled && live?.on_backups}
  <Alert kind="warning" class="mt-4"><span data-testid="on-backups"><strong>Running on its backups.</strong> Every main backend is down. New {isL4(route) ? "connections" : "requests"} go back to a main one once it's healthy again.</span></Alert>
{/if}
{#if live?.backups_unused}
  <Alert kind="warning" class="mt-4"><span data-testid="backups-unused"><strong>Its backups aren't used:</strong> {live.backups_unused}.</span></Alert>
{/if}

<RouteDiagram {route} {live} {stateError} {tlsText} {waf} />

<section class="mt-8" aria-labelledby="backends-title">
  <h2 class="section-title mb-3" id="backends-title">Backends</h2>
  {#if route.options.redirect}
    <p class="text-sm text-muted-foreground">A redirect: nothing behind it.</p>
  {:else}
    {#if stateError && route.enabled}<p class="text-[13px] text-warning mb-2">The load balancer can't be asked: {stateError}</p>{/if}
    <div class="riveted overflow-x-auto relative">
      <table class="w-full text-[13px]" data-testid="backends">
        <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
          <tr class="border-b">
            <th class="font-medium px-4 py-2.5">Backend</th>
            <th class="font-medium px-3 py-2.5">State</th>
            <th class="font-medium px-3 py-2.5">Takes traffic</th>
            <th class="font-medium px-3 py-2.5 text-right">In flight</th>
            <th class="font-medium px-3 py-2.5 text-right">{isL4(route) ? "Connections" : "Requests"} /5m</th>
            {#if !isL4(route)}<th class="font-medium px-3 py-2.5 text-right">5xx</th>{/if}
          </tr>
        </thead>
        <tbody>
          {#if live && route.enabled}
            {#each live.backends as b, i (b.address ?? `r${b.replica?.ordinal}-${i}`)}
              <tr class="border-b last:border-0" data-testid="backend-row">
                <td class="px-4 py-2">
                  <span class="font-mono whitespace-nowrap">{b.address ?? "-"}</span>{#if (b.weight ?? 1) > 1}<span class="text-muted-foreground"> ×{b.weight}</span>{/if}{#if b.backup}{@render backupTag()}{/if}
                  {#if b.replica || b.node}<span class="block text-[12px] text-muted-foreground">{#if b.replica}replica {b.replica.ordinal}{#if b.replica.extra} (extra){/if}{/if}{#if b.node}{" "}on {b.node}{/if}{#if b.replica && b.replica.state !== "running"}, {b.replica.lost ? "lost" : b.replica.node_status === "asleep" ? "asleep" : b.replica.state}{/if}</span>{/if}
                </td>
                <td class="px-3 py-2 whitespace-nowrap">
                  <span class="inline-flex items-center gap-2 {levelClass[backendLevel[b.state]]}"><StatusBadge status={light[backendLevel[b.state]]} label={false} /> {b.state.replace("_", " ")}</span>
                  {#if b.error}<span class="block text-[12px] text-muted-foreground max-w-xs whitespace-normal">{b.error}</span>{/if}
                </td>
                <td class="px-3 py-2">{b.takes_traffic === null ? "unknown" : b.takes_traffic ? "yes" : "no"}</td>
                <td class="px-3 py-2 text-right tabular-nums">{b.in_flight ?? "-"}</td>
                <td class="px-3 py-2 text-right tabular-nums">{count(b.requests)}</td>
                {#if !isL4(route)}<td class="px-3 py-2 text-right tabular-nums {b.errors_5xx ? 'text-destructive' : ''}">{count(b.errors_5xx)}</td>{/if}
              </tr>
            {/each}
          {:else}
            {#each route.backends as b}
              <tr class="border-b last:border-0" data-testid="backend-row">
                <td class="px-4 py-2 whitespace-nowrap"><span class="font-mono">{b.address}</span>{#if (b.weight ?? 1) > 1}<span class="text-muted-foreground"> ×{b.weight}</span>{/if}{#if b.backup}{@render backupTag()}{/if}</td>
                <td class="px-3 py-2 text-muted-foreground" colspan={isL4(route) ? 4 : 5}>{route.enabled ? "unknown" : "off"}</td>
              </tr>
            {/each}
          {/if}
        </tbody>
      </table>
    </div>
  {/if}
</section>

{#if route.enabled}<TrafficChart {route} />{/if}

<BalancingSection {route} {manage} refused={!!refused} {onchange} />

{#if inspectable(route)}<RouteFirewall {route} {routes} settings={lbSettings} {manage} {onchange} />{/if}

<section class="mt-8" aria-labelledby="settings-title">
  <div class="flex items-baseline justify-between gap-3 mb-3">
    <h2 class="section-title" id="settings-title">Settings</h2>
    {#if editable}<Button size="sm" variant="ghost" onclick={() => (editing = true)}><Pencil /> Edit</Button>{/if}
  </div>
  <dl class="riveted px-4 sm:px-6 py-4 grid gap-x-8 gap-y-2 sm:grid-cols-2 text-sm" data-testid="route-settings">
    {#each settings as [k, v]}
      <div class="flex gap-3 min-w-0"><dt class="text-muted-foreground shrink-0 w-40">{k}</dt><dd class="min-w-0 break-words">{v}</dd></div>
    {/each}
  </dl>
  {#if route.source === "generated"}<p class="text-[13px] text-muted-foreground mt-2">These come from the app's <code>docktrine.yaml</code> and change with a deploy.</p>{/if}
</section>

{#if editable}
  <RouteForm open={editing} {route} {certs} {closed} onclose={() => (editing = false)} onsaved={() => { editing = false; onchange(); }} />
{/if}
