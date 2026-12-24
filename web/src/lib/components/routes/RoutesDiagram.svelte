<script lang="ts">
  // All routes the list shows: the gateway, the broken and busy routes (the
  // rest in one box), and the nodes behind them. See diagram.ts for which
  // routes make it and where things go.
  import type { LBRoute, RouteState, RoutesState } from "$lib/api";
  import { groups, layoutAll, pick, speed, thickness, volume, NARROW_ALL, type Box, type Level } from "./diagram";
  import FlowLines, { type Line } from "./FlowLines.svelte";
  import { DoorOpen, Server, ChevronDown, Layers, CircleCheck, CircleX, CircleAlert, CircleDashed, Lock } from "lucide-svelte";
  import AppIcon from "../ui/AppIcon.svelte";
  import { health, isL4, count, levelClass, isPrivate } from "./util";

  type Row = { r: LBRoute; st?: RouteState; problems: string[] };
  let { rows, live, filter, nodeHref }: { rows: Row[]; live: RoutesState | null; filter: string; nodeHref: (node: string) => string } = $props();

  const KEY = "docktrine:routes-diagram";
  let open = $state(read());
  function read() {
    try { return localStorage.getItem(KEY) !== "folded"; } catch { return true; }
  }
  function toggle() {
    open = !open;
    try { localStorage.setItem(KEY, open ? "open" : "folded"); } catch { /* private window */ }
  }

  let width = $state(0);
  let narrow = $derived(width < NARROW_ALL);
  let hovered = $state<string | null>(null);
  let pinned = $state<string | null>(null);

  const OTHER = "Other addresses";
  const rank: Record<Level, number> = { none: 0, ok: 1, warn: 2, bad: 3 };
  const worst = (l: Level[]) => l.reduce<Level>((a, b) => (rank[b] > rank[a] ? b : a), "none");
  const icons = { ok: CircleCheck, warn: CircleAlert, bad: CircleX, none: CircleDashed };

  // backup: only the route's backups are there
  type Link = { share: number | null; takes: boolean | null; level: Level; backup: boolean };
  let all = $derived(rows.map(({ r, st, problems }) => {
    const h = health(r, st, live?.error ?? null);
    const on = new Map<string, Link>();
    const gs = r.enabled && st ? groups(st.backends) : [];
    for (const node of new Set(gs.map((g) => g.node))) {
      const spots = gs.filter((g) => g.node === node).flatMap((g) => g.spots);
      const used = spots.filter((s) => s.takes);
      on.set(node || OTHER, {
        takes: used.length > 0 || (spots.some((s) => s.takes === null) ? null : false),
        share: spots.some((s) => s.share === null) ? null : spots.reduce((a, s) => a + s.share!, 0),
        level: worst((used.length ? used : spots).map((s) => s.level)),
        backup: spots.every((s) => s.backup),
      });
    }
    return {
      id: r.id, name: r.name, r, enabled: r.enabled, problem: problems.length > 0, volume: r.enabled ? volume(st?.traffic) : null, seconds: st?.traffic.seconds ?? 300,
      unmeasured: !!st && !st.traffic.measured, text: problems.join(", ") || h.text, level: (problems.length && h.level !== "bad" ? "warn" : h.level) as Level, on,
    };
  }));

  // What was drawn last, so it stays put; forgotten when the filters change
  // and when the first traffic comes in. Plain variables: only pick reads them.
  let before = { of: "", routes: [] as number[], nodes: [] as string[] };
  let view = $derived.by(() => {
    const of = `${filter}|${!!live}|${narrow}`;
    const was = before.of === of ? before : { of, routes: [], nodes: [] };
    const shown = pick(all, narrow ? 6 : 8, was.routes);
    const rest = all.filter((x) => !shown.includes(x));

    const byNode = new Map<string, { id: string; name: string; enabled: boolean; problem: boolean; volume: number; routes: string[]; backup: number; down: number }>();
    for (const x of all) for (const [node, k] of x.on) {
      let n = byNode.get(node);
      if (!n) byNode.set(node, (n = { id: node, name: node, enabled: true, problem: false, volume: 0, routes: [], backup: 0, down: 0 }));
      n.volume += (x.volume ?? 0) * (k.share ?? 0);
      n.routes.push(x.name);
      if (k.backup) n.backup++;
      if (k.level === "bad") { n.down++; n.problem = true; }
    }
    const nodes = pick([...byNode.values()], narrow ? 4 : 7, was.nodes);
    before = { of, routes: shown.map((x) => x.id), nodes: nodes.map((n) => n.id) };
    return { shown, rest, nodes, moreNodes: [...byNode.values()].filter((n) => !nodes.includes(n)) };
  });

  // Rows of the drawing: the routes shown, then the rest as one
  let drawing = $derived.by(() => {
    const { shown, rest, nodes, moreNodes } = view;
    const sum = (xs: typeof all) => xs.reduce((a, x) => a + (x.volume ?? 0), 0);
    const total = sum(all);
    const boxes = [...shown.map((x) => ({ key: `r${x.id}`, of: [x] })), ...(rest.length ? [{ key: "rest", of: rest }] : [])];
    const ends = [...nodes.map((n) => ({ key: `n${n.id}`, names: [n.id] })), ...(moreNodes.length ? [{ key: "more", names: moreNodes.map((n) => n.id) }] : [])];
    const pairs: [number, number][] = [];
    const links: { key: string; row: string; node: string; share: number; takes: boolean; idle: boolean; backup: boolean; level: Level; speed: number }[] = [];
    boxes.forEach((b, i) => ends.forEach((e, j) => {
      const ks = b.of.flatMap((x) => e.names.flatMap((n) => { const k = x.on.get(n); return k ? [{ x, k }] : []; }));
      if (!ks.length) return;
      pairs.push([i, j]);
      const amount = ks.reduce((a, { x, k }) => a + (x.volume ?? 0) * (k.share ?? 0), 0);
      const used = ks.filter(({ k }) => k.takes);
      links.push({
        key: `${b.key}>${e.key}`, row: b.key, node: e.key, share: total ? amount / total : 0, takes: used.length > 0, idle: ks.every(({ k }) => k.takes === false), backup: ks.every(({ k }) => k.backup),
        // The box of the rest says how many are broken; its lines stay quiet
        level: b.key === "rest" ? "none" : worst((used.length ? used : ks).map(({ k }) => k.level)),
        speed: speed(amount, ks[0].x.seconds),
      });
    }));
    const l = layoutAll(width, boxes.length, ends.length, pairs);
    const lit = hovered ?? pinned;
    const rowsLit = new Set(links.filter((k) => k.node === lit).map((k) => k.row));
    const valid = lit && (boxes.some((b) => b.key === lit) || ends.some((e) => e.key === lit)) ? lit : null;
    const on = (k: { row: string; node: string }) => !valid || k.row === valid || k.node === valid;
    const lines: Line[] = [
      ...boxes.map((b, i): Line => {
        const n = sum(b.of);
        return { key: `g>${b.key}`, d: l.into[i], level: "none", width: thickness(total ? n / total : 0), speed: speed(n, b.of[0].seconds), dashed: b.of.every((x) => !x.enabled), tunnel: b.of.every((x) => isPrivate(x.r)), dim: !!valid && b.key !== valid && !rowsLit.has(b.key) };
      }),
      ...links.map((k, i): Line => ({ key: k.key, d: l.links[i], level: k.level, width: thickness(k.share), speed: k.takes ? k.speed : 0, dashed: k.idle && !!live && !live.error, backup: k.backup, dim: !on(k) })),
    ];
    const bright = new Set([...boxes.map((b) => b.key), ...ends.map((e) => e.key)].filter((k) => !valid || k === valid || rowsLit.has(k) || links.some((x) => x.row === valid && x.node === k)));
    return { l, boxes, ends, lines, bright, total };
  });

  let pinnedNode = $derived(view.nodes.find((n) => `n${n.id}` === pinned));
  let counted = $derived(rows.some((x) => isL4(x.r)) ? (rows.every((x) => isL4(x.r)) ? "connections" : "requests and connections") : "requests");
  let broken = $derived(all.filter((x) => x.problem).length);
  let restText = $derived.by(() => {
    const bad = view.rest.filter((x) => x.problem).length;
    const busy = view.rest.filter((x) => !x.problem && x.volume).length;
    const quiet = view.rest.length - bad - busy;
    return [bad ? `${bad} with problems` : "", busy ? `${busy} with less traffic` : "", quiet ? `${quiet} quiet` : ""].filter(Boolean).join(", ");
  });
  const noun = (r: LBRoute) => (isL4(r) ? (r.kind === "udp" ? "sessions" : "connections") : "requests");
  const amount = (x: (typeof all)[number]) => (!x.enabled ? "" : x.unmeasured ? "not measured" : x.volume === null ? "" : `${count(x.volume)} /5m`);
  function say(x: (typeof all)[number]) {
    const where = [...x.on].map(([n, k]) => `${n}${k.backup ? " (backup)" : ""}${k.takes === false ? " (no traffic now)" : x.volume && k.share !== null ? ` ${Math.round(k.share * 100)}%` : ""}`).join(", ");
    return `${x.name}: ${isPrivate(x.r) ? "only on the WireGuard network, " : ""}${x.text}${x.unmeasured ? ", traffic not measured" : x.volume === null ? "" : `, ${count(x.volume)} ${noun(x.r)} in 5 minutes`}${where ? `, to ${where}` : ""}`;
  }
  const at = (b: Box) => `left:${b.x}px;top:${b.y}px;width:${b.w}px;height:${b.h}px`;
  const card = "absolute rounded-md border bg-background px-3 flex min-w-0 transition-opacity duration-100";
  const hover = (k: string) => ({ onpointerenter: (e: PointerEvent) => e.pointerType === "mouse" && (hovered = k), onpointerleave: () => (hovered = null), onfocus: () => (hovered = k), onblur: () => (hovered = null) });
</script>

<section class="riveted mb-4" aria-labelledby="routes-diagram-title" data-testid="routes-diagram">
  <h2>
    <button class="w-full flex items-center gap-3 px-4 sm:px-6 py-3 text-left text-sm" aria-expanded={open} aria-controls="routes-diagram" onclick={toggle}>
      <span class="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 min-w-0"><span class="font-semibold" id="routes-diagram-title">Where requests go</span>
      <span class="text-[13px] text-muted-foreground">{rows.length} route{rows.length === 1 ? "" : "s"}{#if live && !live.error}, {count(drawing.total)} {counted} in 5 min{/if}{#if broken}, <span class="text-destructive">{broken} with problems</span>{/if}</span></span>
      <ChevronDown class="size-4 ml-auto shrink-0 text-muted-foreground transition-transform {open ? 'rotate-180' : ''}" />
    </button>
  </h2>
  {#if open}
    <div id="routes-diagram" class="px-3 sm:px-6 pb-4 pt-1">
      {#if live?.error}<p class="text-[13px] text-warning mb-3">The load balancer can't be asked: {live.error}</p>{/if}
      <div bind:clientWidth={width} class="min-w-0">
        {#if width}
          {@const { l, boxes, ends, bright } = drawing}
          <div class="relative text-[13px] leading-tight" style="height:{l.height}px">
            <FlowLines lines={drawing.lines} height={l.height} />
            <div class="{card} {l.narrow ? 'items-center justify-between gap-3' : 'flex-col justify-center'}" style={at(l.gateway)}>
              <span class="flex items-center gap-2 font-semibold"><DoorOpen class="size-4 shrink-0 text-brass" aria-hidden="true" /> Gateway</span>
              <span class="text-[12px] text-muted-foreground {l.narrow ? '' : 'mt-1'}">{live && !live.error ? `${count(drawing.total)} /5m` : "state unknown"}</span>
            </div>
            {#each boxes as b, i (b.key)}
              {#if b.key === "rest"}
                <div class="{card} items-center gap-2.5 border-dashed" class:opacity-30={!bright.has(b.key)} style={at(l.routes[i])} data-testid="diagram-rest">
                  <Layers class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <span class="min-w-0 truncate" title={restText}><span class="font-medium">{b.of.length} more</span> <span class="text-[12px] text-muted-foreground">{restText}</span></span>
                </div>
              {:else}
                {@const x = b.of[0]}
                {@const I = icons[x.level]}
                <a href="#/routes/{x.id}" class="{card} items-center gap-2.5 hover:border-brass focus-visible:border-brass" class:opacity-30={!bright.has(b.key)} style={at(l.routes[i])} aria-label={say(x)} title={say(x)} data-testid="diagram-route" data-id={x.id} {...hover(b.key)}>
                  <I class="size-4 shrink-0 {levelClass[x.level]}" aria-hidden="true" />
                  <span class="min-w-0 grow"><span class="flex items-center gap-1.5 font-medium"><AppIcon app={x.r.app ? `${x.r.app}/${x.r.env}` : x.r.name} class="size-3.5 text-brass" /><span class="truncate">{x.name}</span>{#if isPrivate(x.r)}<Lock class="size-3 shrink-0 text-brass" aria-hidden="true" />{/if}</span><span class="block truncate text-[12px] {x.problem ? levelClass[x.level] : 'text-muted-foreground'}">{x.text}</span></span>
                  <span class="shrink-0 text-[12px] tabular-nums text-muted-foreground">{amount(x)}</span>
                </a>
              {/if}
            {/each}
            {#each ends as e, i (e.key)}
              {@const n = view.nodes.find((x) => x.id === e.names[0])}
              {#if e.key === "more" || !n}
                <div class="{card} items-center gap-2.5 border-dashed" class:opacity-30={!bright.has(e.key)} style={at(l.nodes[i])}><Server class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" /> {e.names.length} more nodes</div>
              {:else}
                <button class="{card} items-center gap-2.5 text-left hover:border-brass {pinned === e.key ? 'border-brass' : ''}" class:opacity-30={!bright.has(e.key)} style={at(l.nodes[i])} aria-pressed={pinned === e.key} title={n.name} data-testid="diagram-node" {...hover(e.key)} onclick={() => (pinned = pinned === e.key ? null : e.key)}>
                  <Server class="size-4 shrink-0 {n.down ? 'text-destructive' : 'text-muted-foreground'}" aria-hidden="true" />
                  <span class="min-w-0"><span class="block truncate font-medium">{n.name}</span><span class="block truncate text-[12px] {n.down ? 'text-destructive' : 'text-muted-foreground'}">{n.down ? `failing for ${n.down} of ${n.routes.length}` : `${n.routes.length} route${n.routes.length === 1 ? "" : "s"}${n.backup ? `, backup for ${n.backup}` : ""}`}</span></span>
                </button>
              {/if}
            {/each}
          </div>
        {/if}
      </div>
      <p class="mt-3 text-[13px] text-muted-foreground" aria-live="polite">
        {#if pinnedNode}
          <span class="text-foreground font-medium">{pinnedNode.name}</span>: {pinnedNode.routes.slice(0, 5).join(", ")}{pinnedNode.routes.length > 5 ? ` and ${pinnedNode.routes.length - 5} more` : ""}.
          {#if pinnedNode.id !== OTHER}<a href={nodeHref(pinnedNode.id)} class="text-link hover:underline">Show only its routes</a>{/if}
        {:else}Pick a route to open it, or a node to see what it serves.{#if all.some((x) => isPrivate(x.r))}{" "}<Lock class="inline size-3 -mt-0.5 text-brass" aria-hidden="true" /> is only on the WireGuard network.{/if}{/if}
      </p>
    </div>
  {/if}
</section>
