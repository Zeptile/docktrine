<script lang="ts" module>
  import type { FirewallMode } from "$lib/api";
  import { ShieldCheck, ShieldAlert, ShieldOff } from "lucide-svelte";
  import { count } from "./util";
  // waf: the firewall the route runs, between the gateway and the route;
  // stopped is what it blocked (or would have) in the last 24 hours
  export interface DiagramWaf {
    mode: FirewallMode;
    paranoia: number;
    excluded: number;
    // Where the setting comes from, for the box's tooltip
    from: string;
    stopped: number | null;
    href?: string;
  }
  export const wafClass: Record<FirewallMode, string> = { block: "text-success", detect: "text-warning", off: "text-muted-foreground" };
  export const wafIcon = { block: ShieldCheck, detect: ShieldAlert, off: ShieldOff };
  export const wafSentence = (w: DiagramWaf) => (w.mode === "off" ? "The firewall is off: requests aren't inspected"
    : `The firewall ${w.mode === "block" ? "blocks" : "logs, without blocking,"} requests that match the OWASP Core Rule Set at paranoia ${w.paranoia}${w.excluded ? `, with ${w.excluded} rule${w.excluded === 1 ? "" : "s"} turned off` : ""}${w.stopped !== null ? `; ${count(w.stopped)} in the last 24 hours` : ""}`);
</script>

<script lang="ts">
  // One route's path: visitor, gateway, route, its backends by node, app.
  // What it shows comes from diagram.ts; the same facts are there as text.
  import type { LBRoute, RouteState } from "$lib/api";
  import { groups, layoutRoute, speed, thickness, volume, NARROW_ROUTE, NARROW_ROUTE_WAF, type Box, type Group, type Level } from "./diagram";
  import FlowLines, { type Line } from "./FlowLines.svelte";
  import SpotIcon from "./SpotIcon.svelte";
  import { Users, DoorOpen, Split, Server, CornerUpRight, Waypoints, Lock } from "lucide-svelte";
  import AppIcon from "../ui/AppIcon.svelte";
  import { targets, isL4, policy, balanceLabel, levelClass, health, manyErrors, isPrivate, privateFor } from "./util";

  // href: a link to the route's page, where the diagram isn't on it
  let { route, live, stateError, tlsText, waf, heading = "Where requests go", href }: {
    route: LBRoute; live?: RouteState; stateError: string | null; tlsText: string; waf?: DiagramWaf; heading?: string; href?: string;
  } = $props();

  let width = $state(0);
  let guarded = $derived(!!waf && !route.options.redirect);
  let drawn = $derived(width < (guarded ? NARROW_ROUTE_WAF : NARROW_ROUTE) ? Math.min(width, 560) : width);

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
  let l = $derived(layoutRoute(drawn, sizes, false, guarded));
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
      { key: "enter", d: l.lines.enter, level: none, width: w, speed: on, dashed: !route.enabled, tunnel: inside },
      { key: "inside", d: l.lines.inside, level: none, width: w, speed: on, dashed: !route.enabled },
    ];
    if (l.waf && waf) {
      out.push({ key: "guard", d: l.lines.guard, level: none, width: w, speed: on, dashed: !route.enabled });
      // Blocked requests leave here; in detect mode they only would have
      const n = waf.stopped ?? 0;
      if (waf.mode !== "off") out.push({ key: "stop", d: l.lines.stop, level: waf.mode === "block" ? "bad" : "warn", width: n ? 2.5 : 1.5, speed: n && route.enabled ? Math.max(1, speed(n, 24 * 3600)) : 0, dashed: waf.mode === "detect" || !n });
    }
    if (redirect) out.push({ key: "redirect", d: l.lines.to[0][0], level: none, width: w, speed: on, dashed: !route.enabled });
    gs.forEach((g, i) => g.spots.forEach((s, j) => {
      const line = { level: s.level, width: total ? thickness(s.share) : 1.5, speed: s.takes ? rate(s.share) : 0, dashed: s.takes === false || !route.enabled, backup: s.backup };
      out.push({ key: `to:${s.key}`, d: l.lines.to[i][j], ...line });
    }));
    return out;
  });
  const at = (b: Box) => `left:${b.x}px;top:${b.y}px;width:${b.w}px;height:${b.h}px`;
  const card = "absolute rounded-md border bg-background px-3 flex flex-col justify-center min-w-0";
  let wafText = $derived(waf ? wafSentence(waf) : "");
  // Only the WireGuard network gets in
  let inside = $derived(isPrivate(route));
</script>

<section class="mt-8" aria-labelledby="diagram-title-{route.id}" data-testid="route-diagram">
  <div class="flex items-baseline justify-between gap-3 mb-3">
    <h2 class="section-title" id="diagram-title-{route.id}">{heading}</h2>
    {#if href}<a {href} class="text-[13px] text-link hover:underline">Open the route</a>{/if}
  </div>
  <div class="riveted px-3 sm:px-6 py-5">
    <div bind:clientWidth={width} class="min-w-0">
      {#if width}
        <div class="relative mx-auto text-[13px] leading-tight" style="width:{drawn}px;height:{l.height}px" aria-hidden="true">
          <FlowLines {lines} height={l.height} />
          {#if inside}
            <div class="{card} !px-1 items-center text-center" style={at(l.visitor)} data-testid="diagram-private"><span class="flex items-center gap-1.5 font-medium"><Waypoints class="size-4 text-brass" /> WireGuard</span><span class="text-[11.5px] leading-[1.15] text-muted-foreground">{privateFor(route)}</span></div>
          {:else}<div class="{card} items-center" style={at(l.visitor)}><span class="flex items-center gap-2 font-medium {l.narrow ? '' : 'flex-col !gap-1'}"><Users class="size-4 text-muted-foreground" /> Visitors</span></div>{/if}
          <div class={card} style={at(l.gateway)}>
            <span class="flex items-center gap-2 font-semibold"><DoorOpen class="size-4 shrink-0 text-brass" /> Gateway</span>
            <span class="text-[12px] mt-1 truncate flex items-center gap-1">{#if inside}<Lock class="size-3 shrink-0 text-brass" />{/if}{port}</span>
            <span class="text-[12px] text-muted-foreground truncate" title={tlsText}>{tlsText}</span>
          </div>
          {#if l.waf && waf}
            {@const W = wafIcon[waf.mode]}
            <svelte:element this={waf.href ? "a" : "div"} href={waf.href} class="{card} {waf.mode === 'off' ? 'border-dashed' : ''} {waf.href ? 'hover:border-brass focus-visible:border-brass' : ''}" style={at(l.waf)} title="{wafText}. {waf.from}" data-testid="diagram-waf" data-mode={waf.mode}>
              <span class="flex items-center gap-2 font-semibold"><W class="size-4 shrink-0 {wafClass[waf.mode]}" /> Firewall</span>
              <span class="text-[12px] mt-1 truncate {wafClass[waf.mode]}">{waf.mode === "block" ? "Blocking" : waf.mode === "detect" ? "Detecting" : "Off"}</span>
              <span class="text-[12px] text-muted-foreground truncate">{waf.mode === "off" ? "not inspected" : `paranoia ${waf.paranoia}${waf.excluded ? ` · ${waf.excluded} off` : ""}`}</span>
            </svelte:element>
            {#if l.stopped && waf.mode !== "off" && waf.stopped !== null}
              <svelte:element this={waf.href ? "a" : "div"} href={waf.href} class="absolute rounded-full border bg-background px-2.5 flex items-center justify-center gap-1.5 text-[12px] tabular-nums whitespace-nowrap {waf.stopped ? (waf.mode === 'block' ? 'border-destructive/50 text-destructive' : 'border-warning/50 text-warning') : 'text-muted-foreground'} {waf.href ? 'hover:border-brass' : ''}" style={at(l.stopped)} data-testid="diagram-stopped">
                <span class="font-semibold">{count(waf.stopped)}</span> {waf.mode === "block" ? "blocked" : "would block"}
              </svelte:element>
            {/if}
          {/if}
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
                    <p class="flex items-center gap-1.5 min-w-0 text-[12px]">
                      <span class="truncate {levelClass[s.level]}" title={s.status}>{s.status}</span>
                      {#if app && s.icon !== "lost"}<span class="flex items-center gap-1 min-w-0 text-muted-foreground" title="Runs {app}" data-testid="spot-app"><span aria-hidden="true">·</span><AppIcon {app} class="size-3 text-brass" /><span class="truncate">{route.app}</span></span>{/if}
                    </p>
                  </div>
                  {#if total && s.share !== null}<span class="shrink-0 tabular-nums {s.takes ? 'font-semibold' : 'text-muted-foreground'}">{percent(s.share)}</span>{/if}
                </div>
              {/each}
            {/each}
          {/if}
        </div>
      {/if}
    </div>
    <p class="mt-4 text-[13px]" data-testid="diagram-traffic">
      {#if inside}<span class="text-muted-foreground">Closed to the internet: only {privateFor(route)} on WireGuard get in.</span>{" "}{/if}{traffic}{#if t?.requests && manyErrors(live)}<span class="text-destructive"> {count(t.errors_5xx)} were 5xx errors.</span>{/if}
      {#if total && spots.length > 1}<span class="text-muted-foreground"> Thicker lines get more of it; dashed ones get nothing now.</span>{/if}
      {#if hasBackups && live?.on_backups !== true}<span class="text-muted-foreground"> Backups, in dashed boxes, are for when every main backend is down.</span>{/if}
      {#if route.enabled && live?.on_backups}<span class="text-warning"> Every main backend is down: the backups take the traffic.</span>{/if}
      {#if route.enabled && live && !redirect && !spots.some((s) => s.takes !== false || s.icon === "unknown")}<span class="text-destructive"> No backend takes traffic.</span>{/if}
    </p>
    <div class="sr-only" data-testid="diagram-text">
      <p>{inside ? `Only the WireGuard network (${privateFor(route)}) reaches` : "Visitors reach"} the gateway on {port}. TLS: {tlsText}.{#if guarded} {wafText}.{/if} Route {route.name} matches {names.join(", ")}.</p>
      {#if redirect}<p>It redirects to {redirect}.</p>{:else}
        <p>{balance}. It sends to{app ? ` app ${app} on` : ""}:</p>
        <ul>
          {#each spots as s (s.key)}<li>{s.label}{s.node ? ` on node ${s.node}` : ""}: {s.status}{s.takes ? (total && s.share !== null ? `, gets ${percent(s.share)} of the traffic` : ", takes traffic") : s.takes === null ? (s.icon === "unknown" || s.icon === "off" ? "" : ", not known whether it gets traffic") : s.icon === "unknown" && !s.backup ? "" : ", gets no traffic"}</li>{/each}
        </ul>
      {/if}
    </div>
  </div>
</section>
