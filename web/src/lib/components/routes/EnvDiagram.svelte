<script lang="ts">
  // All of an environment's routes in one drawing: who comes in, the
  // gateway with a port per route, each route with its firewall, and the
  // replicas they share. RouteDiagram draws a single route, in more detail.
  import type { LBRoute, RouteState, RoutesState } from "$lib/api";
  import { groups, layoutEnv, merge, speed, thickness, volume, type Box } from "./diagram";
  import FlowLines, { type Line } from "./FlowLines.svelte";
  import SpotIcon from "./SpotIcon.svelte";
  import { wafClass, wafIcon, wafSentence, type DiagramWaf } from "./RouteDiagram.svelte";
  import { Users, DoorOpen, Server, Waypoints, Lock, CircleCheck, CircleX, CircleAlert, CircleDashed } from "lucide-svelte";
  import { targets, isL4, count, levelClass, health, manyErrors, tlsLabel, isPrivate, privateFor } from "./util";

  let { routes, live, stateError, wafOf, serviceName }: {
    routes: LBRoute[]; live: RoutesState | null; stateError: string | null; wafOf: (r: LBRoute) => DiagramWaf | undefined;
    // What apps call its private services: prod.shop.internal
    serviceName: string;
  } = $props();

  let width = $state(0);
  let hovered = $state<string | null>(null);

  const icons = { ok: CircleCheck, warn: CircleAlert, bad: CircleX, none: CircleDashed };
  const noun = (r: LBRoute) => (isL4(r) ? (r.kind === "udp" ? "sessions" : "connections") : "requests");
  // The backends as the gateway reports them, or as the route has them
  function backends(r: LBRoute, st?: RouteState) {
    if (r.options.redirect) return [];
    if (r.enabled && st) return groups(st.backends);
    const asleep = groups(r.backends.map((b) => ({ ...b, state: "unknown", takes_traffic: null, in_flight: null, requests: null, errors_5xx: null })));
    if (!r.enabled) for (const s of asleep.flatMap((g) => g.spots)) Object.assign(s, { icon: "off", status: "off" });
    return asleep;
  }

  // Public ones first, HTTP before ports: the order the drawing needs
  let lanes = $derived([...routes].sort((a, b) => Number(isPrivate(a)) - Number(isPrivate(b)) || Number(isL4(a)) - Number(isL4(b)) || a.name.localeCompare(b.name)).map((r) => {
    const st = live?.routes.find((s) => s.id === r.id);
    const service = r.options.service;
    const names = service ? [`${serviceName}:${service.slice(service.lastIndexOf(":") + 1)}`] : targets(r);
    return {
      r, st, names, inside: isPrivate(r), waf: r.options.redirect ? undefined : wafOf(r), h: health(r, st, stateError),
      port: isL4(r) ? `${r.kind.toUpperCase()} ${r.listen_port}` : r.tls === "none" ? "HTTP 80" : "HTTPS 443",
      n: r.enabled ? volume(st?.traffic) : null, seconds: st?.traffic.seconds ?? 300, groups: backends(r, st),
    };
  }));
  let shared = $derived(merge(lanes.map((x) => x.groups)));
  let links = $derived(shared.flatMap((g, i) => g.spots.flatMap((s, j) => s.on.flatMap((on, lane) => (on ? [{ lane, g: i, s: j, on, key: s.key }] : [])))));
  let l = $derived(layoutEnv(width, lanes.map((x) => ({ private: x.inside, waf: !!x.waf })), shared.map((g) => g.spots.length), links.map((k) => [k.lane, k.g, k.s])));

  // Requests and connections don't add up, but it's only a width
  let total = $derived(lanes.reduce((a, x) => a + (x.n ?? 0), 0));
  const sum = (xs: typeof lanes) => xs.reduce((a, x) => a + (x.n ?? 0), 0);
  const lit = (i: number, spot?: string) => !hovered || hovered === `r${lanes[i].r.id}` || (hovered.startsWith("s:") && (spot ? hovered === `s:${spot}` : links.some((k) => k.lane === i && `s:${k.key}` === hovered)));
  let lines = $derived.by(() => {
    const part = (n: number) => thickness(total ? n / total : 0);
    const out: Line[] = l.sources.map((s, i) => {
      const mine = lanes.filter((x) => x.inside === s.private);
      return { key: `enter:${s.private}`, d: l.lines.enter[i], level: "none", width: part(sum(mine)), speed: speed(sum(mine), mine[0].seconds), dashed: mine.every((x) => !x.r.enabled), tunnel: s.private, dim: !mine.some((x) => lit(lanes.indexOf(x))) };
    });
    lanes.forEach((x, i) => {
      const line = { level: "none" as const, width: part(x.n ?? 0), speed: speed(x.n, x.seconds), dashed: !x.r.enabled, dim: !lit(i) };
      if (l.wafs[i]) out.push({ key: `guard:${x.r.id}`, d: l.lines.guard[i], ...line });
      out.push({ key: `inside:${x.r.id}`, d: l.lines.inside[i], ...line });
    });
    links.forEach((k, i) => {
      const x = lanes[k.lane], n = (x.n ?? 0) * (k.on.share ?? 0);
      out.push({ key: `to:${x.r.id}:${k.key}`, d: l.lines.to[i], level: k.on.level, width: part(n), speed: k.on.takes ? speed(n, x.seconds) : 0, dashed: k.on.takes === false || !x.r.enabled, backup: k.on.backup, dim: !lit(k.lane, k.key) });
    });
    return out;
  });

  const amount = (x: (typeof lanes)[number]) => (!x.r.enabled ? "off" : !x.st ? "" : !x.st.traffic.measured ? "not measured" : `${count(x.n)} /5m`);
  let traffic = $derived.by(() => {
    if (!live || stateError) return `The load balancer's state isn't known${stateError ? `: ${stateError}` : " yet"}.`;
    const by = new Map<string, number>();
    for (const x of lanes) if (x.n) by.set(noun(x.r), (by.get(noun(x.r)) ?? 0) + x.n);
    const minutes = Math.max(1, Math.round((lanes[0]?.seconds ?? 300) / 60));
    return by.size ? `${[...by].map(([k, n]) => `${count(n)} ${k}`).join(" and ")} in the last ${minutes} min.` : `No traffic in the last ${minutes} min.`;
  });
  const failing = $derived(lanes.filter((x) => manyErrors(x.st)));
  let who = $derived([...new Set(lanes.filter((x) => x.inside).map((x) => privateFor(x.r)))]);
  let whoText = $derived(who.length === 1 ? who[0] : "nodes, apps and devices");
  const say = (x: (typeof lanes)[number]) => `${x.r.name}: ${x.names.join(", ")}, ${x.inside ? "only on the WireGuard network" : "public"}, ${x.h.text}${x.n === null ? "" : `, ${count(x.n)} ${noun(x.r)} in 5 minutes`}${x.waf ? `. ${wafSentence(x.waf)}` : ""}`;

  const at = (b: Box) => `left:${b.x}px;top:${b.y}px;width:${b.w}px;height:${b.h}px`;
  const card = "absolute rounded-md border bg-background px-3 flex flex-col justify-center min-w-0 transition-opacity duration-100";
  const hover = (k: string) => ({ onpointerenter: (e: PointerEvent) => e.pointerType === "mouse" && (hovered = k), onpointerleave: () => (hovered = null) });
</script>

<section class="mt-8" aria-labelledby="env-diagram-title" data-testid="env-diagram">
  <div class="flex items-baseline justify-between gap-3 mb-3">
    <h2 class="section-title" id="env-diagram-title">Where requests go</h2>
    <span class="text-[13px] text-muted-foreground">{lanes.length} routes</span>
  </div>
  <div class="riveted px-3 sm:px-6 py-5">
    <div bind:clientWidth={width} class="min-w-0">
      {#if width}
        <div class="relative text-[13px] leading-tight" style="height:{l.height}px">
          <FlowLines {lines} height={l.height} />
          {#each l.sources as s (s.private)}
            <div class="{card} !px-1.5 items-center text-center" style={at(s.box)} data-testid="diagram-source" data-private={s.private}>
              {#if s.private}
                <span class="flex items-center gap-1.5 font-medium"><Waypoints class="size-4 text-brass" aria-hidden="true" /> WireGuard</span>
                <span class="text-[11.5px] leading-[1.15] text-muted-foreground mt-0.5">{whoText}</span>
              {:else}
                <span class="flex items-center gap-1.5 font-medium"><Users class="size-4 text-muted-foreground" aria-hidden="true" /> Visitors</span>
                <span class="text-[11.5px] text-muted-foreground mt-0.5">the internet</span>
              {/if}
            </div>
          {/each}
          <div class="absolute rounded-md border bg-background px-3 {l.narrow ? 'flex items-center' : 'pt-3'}" style={at(l.gateway)}>
            <span class="flex items-center gap-2 font-semibold"><DoorOpen class="size-4 shrink-0 text-brass" aria-hidden="true" /> Gateway</span>
          </div>
          {#each lanes as x, i (x.r.id)}
            {@const I = icons[x.h.level]}
            {@const W = x.waf ? wafIcon[x.waf.mode] : null}
            {#if l.ports[i]}
              <div class="absolute rounded border bg-card px-2.5 flex flex-col justify-center min-w-0 transition-opacity duration-100" class:opacity-30={!lit(i)} style={at(l.ports[i])} data-testid="diagram-port">
                <span class="flex items-center gap-1.5 text-[12.5px] font-medium">{#if x.inside}<Lock class="size-3 shrink-0 text-brass" aria-hidden="true" />{/if}<span class="truncate">{x.port}</span></span>
                <span class="text-[11.5px] text-muted-foreground truncate mt-0.5" title={tlsLabel(x.r)}>{x.inside && isL4(x.r) ? "WireGuard only" : tlsLabel(x.r)}</span>
              </div>
            {/if}
            {#if l.wafs[i] && x.waf && W}
              <svelte:element this={x.waf.href ? "a" : "div"} href={x.waf.href} class="{card} {x.waf.mode === 'off' ? 'border-dashed' : ''} {x.waf.href ? 'hover:border-brass focus-visible:border-brass' : ''}" class:opacity-30={!lit(i)} style={at(l.wafs[i]!)} title="{wafSentence(x.waf)}. {x.waf.from}" data-testid="diagram-waf" data-mode={x.waf.mode}>
                <span class="flex items-center gap-2 font-semibold"><W class="size-4 shrink-0 {wafClass[x.waf.mode]}" aria-hidden="true" /> Firewall</span>
                <span class="text-[12px] mt-1 truncate tabular-nums {x.waf.stopped && x.waf.mode === 'block' ? 'text-destructive' : wafClass[x.waf.mode]}">{x.waf.mode === "off" ? "off" : x.waf.stopped ? `${count(x.waf.stopped)} ${x.waf.mode === "block" ? "blocked" : "would block"}` : x.waf.mode === "block" ? "blocking" : "detecting"}</span>
              </svelte:element>
            {/if}
            <a href="#/routes/{x.r.id}" class="{card} hover:border-brass focus-visible:border-brass" class:opacity-30={!lit(i)} style={at(l.routes[i])} aria-label={say(x)} title={say(x)} data-testid="diagram-lane" data-private={x.inside} onfocus={() => (hovered = `r${x.r.id}`)} onblur={() => (hovered = null)} {...hover(`r${x.r.id}`)}>
              <span class="flex items-center gap-2 min-w-0"><I class="size-4 shrink-0 {levelClass[x.h.level]}" aria-hidden="true" /><span class="truncate font-semibold grow">{x.names[0] ?? x.r.name}{#if x.names.length > 1}<span class="font-normal text-muted-foreground"> +{x.names.length - 1}</span>{/if}</span></span>
              <span class="flex items-center gap-1 min-w-0 text-[12px] text-muted-foreground mt-1 pl-6">{#if l.narrow && x.inside}<Lock class="size-3 shrink-0 text-brass" aria-hidden="true" />{/if}<span class="truncate">{#if l.narrow}{x.port}{" · "}{/if}{#if l.narrow && x.waf && x.waf.mode !== "off"}firewall {x.waf.mode === "block" ? "blocking" : "detecting"}{" · "}{/if}<span class={x.h.level === "bad" || x.h.level === "warn" ? levelClass[x.h.level] : ""}>{x.r.options.redirect ? `redirects to ${x.r.options.redirect.to}` : x.h.text}</span></span><span class="ml-auto pl-2 shrink-0 tabular-nums">{amount(x)}</span></span>
            </a>
          {/each}
          {#each shared as g, i (g.key)}
            <div class="absolute rounded-md border border-dashed bg-muted/40" style={at(l.groups[i])}></div>
            <div class="absolute flex items-center gap-1.5 px-3 text-[12px] text-muted-foreground h-[26px] min-w-0" style="left:{l.groups[i].x}px;top:{l.groups[i].y}px;width:{l.groups[i].w}px">
              <Server class="size-3.5 shrink-0" aria-hidden="true" /><span class="truncate" title={g.node}>{g.node || (g.backup ? "Backups" : "Backends")}</span>{#if g.node && g.backup}<span class="shrink-0">· backup</span>{/if}{#if g.note}<span class="shrink-0">· node {g.note}</span>{/if}
            </div>
            {#each g.spots as s, j (s.key)}
              <div class="absolute rounded border bg-card px-2.5 flex items-center gap-2.5 min-w-0 transition-opacity duration-100 {s.backup ? 'border-dashed border-muted-foreground/60' : ''}" class:opacity-30={!links.some((k) => k.key === s.key && lit(k.lane, s.key))} role="group" aria-label="{s.label} {s.sub}: {s.status}" style={at(l.spots[i][j])} data-testid="spot" data-key={s.key} data-status={s.status} {...hover(`s:${s.key}`)}>
                <SpotIcon icon={s.icon} level={s.level} />
                <div class="min-w-0 grow">
                  <p class="truncate font-medium" title="{s.label} {s.sub}">{s.label}{#if s.sub}<span class="ml-1.5 font-mono font-normal text-[12px] text-muted-foreground">{s.sub}</span>{/if}</p>
                  <p class="truncate text-[12px]" title="{s.status} {s.ports.join(' ')}"><span class={levelClass[s.level]}>{s.status}</span>{#if s.ports.length}<span class="ml-1.5 font-mono text-[11.5px] text-muted-foreground">{s.ports.join(" ")}</span>{/if}</p>
                </div>
              </div>
            {/each}
          {/each}
        </div>
      {/if}
    </div>
    <p class="mt-4 text-[13px]" data-testid="diagram-traffic">
      {traffic}{#each failing as x (x.r.id)}<span class="text-destructive"> {count(x.st!.traffic.errors_5xx)} on {x.names[0]} were 5xx errors.</span>{/each}
      {#if who.length}<span class="text-muted-foreground">{" "}<Lock class="inline size-3 -mt-0.5 text-brass" aria-hidden="true" /> is closed to the internet: only {whoText} on WireGuard get in.</span>{/if}
    </p>
  </div>
</section>
