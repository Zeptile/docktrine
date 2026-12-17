<script lang="ts">
  // One route's path: visitor, gateway, route, its backends by node, app.
  // What it shows comes from diagram.ts; the same facts are there as text.
  import type { LBRoute, RouteState } from "$lib/api";
  import { groups, layoutRoute, speed, thickness, volume, NARROW_ROUTE, type Box, type Group, type Level } from "./diagram";
  import FlowLines, { type Line } from "./FlowLines.svelte";
  import SpotIcon from "./SpotIcon.svelte";
  import { Users, Shield, Split, Server, Box as AppIcon, CornerUpRight } from "lucide-svelte";
  import { targets, isL4, policy, balanceLabel, count, levelClass, health, manyErrors } from "./util";

  let { route, live, stateError, tlsText }: { route: LBRoute; live?: RouteState; stateError: string | null; tlsText: string } = $props();

  let width = $state(0);
  let drawn = $derived(width < NARROW_ROUTE ? Math.min(width, 560) : width);

  let redirect = $derived(route.options.redirect?.to);
  let gs = $derived.by((): Group[] => {
    if (redirect) return [];
    if (route.enabled && live) return groups(live.backends);
    const off = !route.enabled;
    const asleep = groups(route.backends.map((b) => ({ ...b, state: "unknown", takes_traffic: null, in_flight: null, requests: null, errors_5xx: null })));
    if (off) for (const s of asleep.flatMap((g) => g.spots)) Object.assign(s, { icon: "off", status: s.backup ? "backup, off" : "off" });
    return asleep;
  });
  let spots = $derived(gs.flatMap((g) => g.spots));
  let hasBackups = $derived(spots.some((s) => s.backup));
  let t = $derived(route.enabled ? live?.traffic : undefined);
  let total = $derived(volume(t));
  let rate = $derived((share: number | null) => (total === null || share === null ? 0 : speed(total * share, t!.seconds)));
  let app = $derived(route.source === "generated" && route.app ? `${route.app}/${route.env}` : null);
  let noun = $derived(isL4(route) ? (route.kind === "udp" ? "sessions" : "connections") : "requests");
  let minutes = $derived(Math.max(1, Math.round((t?.seconds ?? 300) / 60)));

  let sizes = $derived(redirect ? [1] : gs.map((g) => g.spots.length));
  let l = $derived(layoutRoute(drawn, sizes, !!app && !redirect));
  let h = $derived(health(route, live, stateError));
  let port = $derived(isL4(route) ? `${route.kind.toUpperCase()} port ${route.listen_port}` : route.tls === "none" ? "HTTP, port 80" : "HTTPS, port 443");
  let names = $derived(targets(route));
  let balance = $derived(redirect ? "" : policy(route) || (spots.length > 1 ? balanceLabel[route.options.balance ?? "round_robin"] : "one backend"));
  let rules = $derived([
    route.options.basic_auth?.length ? "password" : "",
    route.options.allow_ips?.length || route.options.deny_ips?.length ? "address rules" : "",
  ].filter(Boolean).join(", "));

  let traffic = $derived(
    !route.enabled ? "The route is off: nothing goes through."
    : !live ? `The load balancer's state isn't known${stateError ? `: ${stateError}` : " yet"}.`
    : !t?.measured ? `Traffic isn't measured${t?.why ? `: ${t.why}` : ""}.`
    : total === 0 ? `No ${noun} in the last ${minutes} min.`
    : `${count(total)} ${noun} in the last ${minutes} min.`
  );
  const percent = (s: number) => (s > 0 && s < 0.01 ? "<1%" : `${Math.round(s * 100)}%`);

  let lines = $derived.by(() => {
    const none: Level = "none";
    const on = rate(1);
    const w = total ? 7 : 1.5;
    const out: Line[] = [
      { key: "enter", d: l.lines.enter, level: none, width: w, speed: on, dashed: !route.enabled },
      { key: "inside", d: l.lines.inside, level: none, width: w, speed: on, dashed: !route.enabled },
    ];
    if (redirect) out.push({ key: "redirect", d: l.lines.to[0][0], level: none, width: w, speed: on, dashed: !route.enabled });
    gs.forEach((g, i) => g.spots.forEach((s, j) => {
      const line = { level: s.level, width: total ? thickness(s.share) : 1.5, speed: s.takes ? rate(s.share) : 0, dashed: s.takes === false || !route.enabled, backup: s.backup };
      out.push({ key: `to:${s.key}`, d: l.lines.to[i][j], ...line });
      // A lost replica has nothing to answer with
      if (l.app && s.icon !== "lost") out.push({ key: `on:${s.key}`, d: l.lines.on[i][j], ...line });
    }));
    return out;
  });
  const at = (b: Box) => `left:${b.x}px;top:${b.y}px;width:${b.w}px;height:${b.h}px`;
  const card = "absolute rounded-md border bg-background px-3 flex flex-col justify-center min-w-0";
</script>

<section class="mt-8" aria-labelledby="diagram-title" data-testid="route-diagram">
  <h2 class="section-title mb-3" id="diagram-title">Where requests go</h2>
  <div class="riveted px-3 sm:px-6 py-5">
    <div bind:clientWidth={width} class="min-w-0">
      {#if width}
        <div class="relative mx-auto text-[13px] leading-tight" style="width:{drawn}px;height:{l.height}px" aria-hidden="true">
          <FlowLines {lines} height={l.height} />
          <div class="{card} items-center" style={at(l.visitor)}><span class="flex items-center gap-2 font-medium {l.narrow ? '' : 'flex-col !gap-1'}"><Users class="size-4 text-muted-foreground" /> Visitors</span></div>
          <div class={card} style={at(l.gateway)}>
            <span class="flex items-center gap-2 font-semibold"><Shield class="size-4 shrink-0 text-brass" /> Gateway</span>
            <span class="text-[12px] mt-1 truncate">{port}</span>
            <span class="text-[12px] text-muted-foreground truncate" title={tlsText}>{tlsText}</span>
          </div>
          <div class={card} style={at(l.route)}>
            <span class="flex items-center gap-2 font-semibold min-w-0"><Split class="size-4 shrink-0 {levelClass[h.level]}" /> <span class="truncate" title={route.name}>{route.name}</span></span>
            <span class="text-[12px] mt-1 truncate" title={names.join("\n")}>{names[0] ?? "-"}{names.length > 1 ? ` +${names.length - 1}` : ""}</span>
            <span class="text-[12px] text-muted-foreground {l.narrow ? 'truncate' : 'line-clamp-2'}" title={balance}>{[balance, rules].filter(Boolean).join(" · ")}</span>
          </div>
          {#if redirect}
            <div class={card} style={at(l.groups[0])}><span class="flex items-center gap-2 font-medium"><CornerUpRight class="size-4 shrink-0 text-muted-foreground" /> Redirect</span><span class="text-[12px] font-mono truncate mt-1" title={redirect}>{redirect}</span></div>
          {:else}
            {#each gs as g, i (g.key)}
              <div class="absolute rounded-md border border-dashed bg-muted/40" style={at(l.groups[i])}></div>
              <div class="absolute flex items-center gap-1.5 px-3 text-[12px] text-muted-foreground h-[26px] min-w-0" style="left:{l.groups[i].x}px;top:{l.groups[i].y}px;width:{l.groups[i].w}px">
                <Server class="size-3.5 shrink-0" /><span class="truncate" title={g.node}>{g.node || (g.backup ? "Backups" : spots.filter((s) => !s.backup).length > 1 ? "Backends" : "Backend")}</span>{#if g.node && g.backup}<span class="shrink-0">· backup</span>{/if}{#if g.note}<span class="shrink-0">· node {g.note}</span>{/if}
              </div>
              {#each g.spots as s, j (s.key)}
                <div class="absolute rounded border bg-card px-2.5 flex items-center gap-2.5 min-w-0 {s.backup ? 'border-dashed border-muted-foreground/60' : ''}" style={at(l.spots[i][j])} data-testid="spot" data-key={s.key} data-status={s.status}>
                  <SpotIcon icon={s.icon} level={s.level} />
                  <div class="min-w-0 grow">
                    <p class="truncate font-medium" title={[s.label, s.sub].filter(Boolean).join(" ")}>{s.label}{#if s.sub}<span class="ml-1.5 font-mono font-normal text-[12px] text-muted-foreground">{s.sub}</span>{/if}</p>
                    <p class="truncate text-[12px] {levelClass[s.level]}" title={s.status}>{s.status}</p>
                  </div>
                  {#if total && s.share !== null}<span class="shrink-0 tabular-nums {s.takes ? 'font-semibold' : 'text-muted-foreground'}">{percent(s.share)}</span>{/if}
                </div>
              {/each}
            {/each}
          {/if}
          {#if l.app && app}
            <div class={card} style={at(l.app)}><span class="flex items-center gap-2 font-semibold min-w-0"><AppIcon class="size-4 shrink-0 text-brass" /> <span class="truncate" title={app}>{route.app}</span></span><span class="text-[12px] text-muted-foreground truncate mt-0.5">{route.env}</span></div>
          {/if}
        </div>
      {/if}
    </div>
    <p class="mt-4 text-[13px]" data-testid="diagram-traffic">
      {traffic}{#if t?.requests && manyErrors(live)}<span class="text-destructive"> {count(t.errors_5xx)} were 5xx errors.</span>{/if}
      {#if total && spots.length > 1}<span class="text-muted-foreground"> Thicker lines get more of it; dashed ones get nothing now.</span>{/if}
      {#if hasBackups && live?.on_backups !== true}<span class="text-muted-foreground"> Backups, in dashed boxes, are for when every main backend is down.</span>{/if}
      {#if route.enabled && live?.on_backups}<span class="text-warning"> Every main backend is down: the backups take the traffic.</span>{/if}
      {#if route.enabled && live && !redirect && !spots.some((s) => s.takes !== false || s.icon === "unknown")}<span class="text-destructive"> No backend takes traffic.</span>{/if}
    </p>
    <div class="sr-only" data-testid="diagram-text">
      <p>Visitors reach the gateway on {port}. TLS: {tlsText}. Route {route.name} matches {names.join(", ")}.</p>
      {#if redirect}<p>It redirects to {redirect}.</p>{:else}
        <p>{balance}. It sends to{app ? ` app ${app} on` : ""}:</p>
        <ul>
          {#each spots as s (s.key)}<li>{s.label}{s.node ? ` on node ${s.node}` : ""}: {s.status}{s.takes ? (total && s.share !== null ? `, gets ${percent(s.share)} of the traffic` : ", takes traffic") : s.takes === null ? (s.icon === "unknown" || s.icon === "off" ? "" : ", not known whether it gets traffic") : s.icon === "unknown" && !s.backup ? "" : ", gets no traffic"}</li>{/each}
        </ul>
      {/if}
    </div>
  </div>
</section>
