<script lang="ts">
  import { onMount, untrack } from "svelte";
  import { api, ApiError, type AppSummary, type Dashboard, type DashboardServer, type RegistryOverview, type Attention, type AlertRow, type DatabaseDetails } from "$lib/api";
  import { timeAgo, bytes, shortImage } from "$lib/format";
  import { shortCommit, shortDigest, newImages } from "$lib/updates";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import Spark from "./dashboard/Spark.svelte";
  import TimeChart from "./dashboard/TimeChart.svelte";
  import SelfUpdate from "./dashboard/SelfUpdate.svelte";
  import ChangeLog from "./dashboard/ChangeLog.svelte";
  import TrafficCard from "./dashboard/TrafficCard.svelte";
  import DatabasesCard from "./dashboard/DatabasesCard.svelte";
  import BalancerCard from "./dashboard/BalancerCard.svelte";
  import { canEverywhere } from "$lib/session";
  import {
    RefreshCw, ArrowRight, ArrowUpCircle, ExternalLink, Eraser, Archive, ScrollText, Server, KeyRound, RotateCcw, Waypoints, ShieldHalf,
  } from "lucide-svelte";
  import AppIcon from "./ui/AppIcon.svelte";

  let dash = $state<Dashboard | null>(null);
  let apps = $state<AppSummary[]>([]);
  let registry = $state<RegistryOverview | null>(null);
  let alerts = $state<AlertRow[]>([]);
  let databases = $state<DatabaseDetails[]>([]);
  let error = $state<string | null>(null);
  let loading = $state(false);
  let changelogOpen = $state(false);

  async function load() {
    loading = true;
    // Asks their nodes, and one that doesn't answer mustn't hold up the rest
    api.databases.details().then((list) => (databases = list), () => {});
    try {
      const [d, a, r, al] = await Promise.all([
        api.dashboard(), api.apps.list(), api.registry.get().catch(() => null), api.alerts().catch(() => [] as AlertRow[]),
      ]);
      dash = d;
      apps = a;
      registry = r;
      // The firewall's alerts are items of "Needs attention", with a link to their events
      alerts = al.filter((x) => !x.kind.startsWith("waf-"));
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
      case "backend": return a.severity === "failed" ? `${a.subject} has no healthy backend` : `${a.subject} has a failing backend`;
      case "on-backups": return `${a.subject} is running on its backups`;
      case "backup-backend": return `${a.subject} has a backup backend down`;
      case "errors": return `${a.subject} is answering with errors`;
      case "blocks": return `${a.subject} is blocking many more requests than usual`;
      case "waf-client": return `${a.subject} is setting off the firewall on many routes`;
      default: return `${a.title} from ${a.subject}`;
    }
  }
  let headline = $derived.by(() => {
    const top = dash?.attention.slice(0, 2) ?? [];
    if (!top.length) {
      // What an alert says isn't repeated as an item, but it isn't nothing
      if (alerts.length) return alerts.length === 1 ? "One alert is open." : `${alerts.length} alerts are open.`;
      return "Everything is running.";
    }
    // Names stay as they're spelled, even first
    return top.map(phrase).join(", and ") + ".";
  });
  let subline = $derived.by(() => {
    if (!dash) return "";
    const parts = [`${apps.length} ${apps.length === 1 ? "environment" : "environments"} on ${dash.servers.length} ${dash.servers.length === 1 ? "node" : "nodes"}.`];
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
    return `Disk use per node over 30 days: ${parts.join(", ")}.${fills.length ? " " + fills.join("; ") + "." : ""}`;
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

  // The sections sit on a three-column grid, each card at a column, a row
  // and a width, with gravity: cards float up into empty space. Moving a
  // card puts it where the pointer is and pushes whatever is there down;
  // resizing keeps the card exactly where it is and pushes its neighbours
  // down instead. Every layout is computed from where the cards stood when
  // the gesture began, so it's the same for the same pointer position and
  // never flickers. Kept per browser.
  type BlockId = "attention" | "nodes" | "deploys" | "updates" | "backups" | "access" | "registry" | "traffic" | "balancer" | "databases";
  type Tile = { id: BlockId; x: number; y: number; w: number };
  type Box = Tile & { h: number };
  const COLS = 3;
  const ROW = 4;
  const GAP = 32;
  const TITLES: Record<BlockId, string> = {
    attention: "Needs attention", nodes: "Nodes", deploys: "Deploys", updates: "Updates out",
    backups: "Backups", access: "Access", registry: "Registry", traffic: "Traffic", balancer: "Load balancer", databases: "Databases",
  };
  // Rows grow as content is measured; the starting y only sets the order
  const DEFAULT: Tile[] = [
    { id: "attention", x: 0, y: 0, w: 2 }, { id: "updates", x: 2, y: 0, w: 1 },
    { id: "traffic", x: 0, y: 1, w: 2 }, { id: "balancer", x: 2, y: 1, w: 1 },
    { id: "nodes", x: 0, y: 2, w: 2 }, { id: "databases", x: 2, y: 2, w: 1 }, { id: "backups", x: 2, y: 3, w: 1 },
    { id: "deploys", x: 0, y: 3, w: 2 }, { id: "access", x: 2, y: 4, w: 1 }, { id: "registry", x: 2, y: 5, w: 1 },
  ];
  const KEY = "docktrine.dashboard.layout.v3";

  function restore(): Tile[] {
    try {
      const saved = JSON.parse(localStorage.getItem(KEY) ?? "null") as Tile[] | null;
      if (!Array.isArray(saved)) return structuredClone(DEFAULT);
      const known = new Set(DEFAULT.map((t) => t.id));
      const seen = new Set<BlockId>();
      const tiles = saved
        .filter((t) => known.has(t?.id) && !seen.has(t.id) && !!seen.add(t.id))
        .map((t) => {
          const w = Math.min(COLS, Math.max(1, Math.round(t.w) || 1));
          return { id: t.id, w, x: Math.min(COLS - w, Math.max(0, Math.round(t.x) || 0)), y: Math.max(0, Math.round(t.y) || 0) };
        });
      // Sections added since the layout was saved go at the bottom
      for (const t of DEFAULT) if (!seen.has(t.id)) tiles.push({ ...t, y: 100_000 });
      return tiles;
    } catch {
      return structuredClone(DEFAULT);
    }
  }

  const overlaps = (a: Box, b: Box) =>
    a.id !== b.id && a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

  // Settle cards top to bottom: each is pushed below anything it overlaps,
  // then floats up as far as it can. A pinned card stays where it is.
  // On the same row, the card being moved goes first.
  function settle(boxes: Box[], pinned?: BlockId, first?: BlockId): Box[] {
    const placed: Box[] = [];
    const pin = boxes.find((b) => b.id === pinned);
    if (pin) placed.push(pin);
    const rest = boxes.filter((b) => b.id !== pinned).sort((a, b) => a.y - b.y || Number(b.id === first) - Number(a.id === first) || a.x - b.x);
    for (const b of rest) {
      const c = { ...b };
      for (let hit = placed.find((p) => overlaps(c, p)); hit; hit = placed.find((p) => overlaps(c, p))) c.y = hit.y + hit.h;
      // Up to the lowest card above it in its columns
      c.y = Math.max(0, ...placed.filter((p) => c.x < p.x + p.w && p.x < c.x + c.w && p.y + p.h <= c.y).map((p) => p.y + p.h));
      placed.push(c);
    }
    return placed;
  }

  let tiles = $state<Tile[]>(restore());
  let heights = $state<Record<string, number>>({});
  let width = $state(0);
  let wide = $state(true);
  let grid = $state<HTMLElement>();
  const rowsOf = (id: BlockId) => Math.ceil(((heights[id] ?? 160) + GAP) / ROW);
  // Cards of something that's off are hidden
  const shown = (id: BlockId) =>
    id === "registry" ? !!registry?.enabled : id === "traffic" || id === "balancer" ? !!dash?.load_balancer : id === "databases" ? databases.length > 0 : true;
  const boxesOf = (ts: Tile[]): Box[] =>
    ts.filter((t) => shown(t.id)).map((t) => ({ ...t, h: rowsOf(t.id) }));

  // While a gesture runs, the layout comes from it; otherwise from the tiles
  let gesture = $state<Box[] | null>(null);
  let layout = $derived(gesture ?? settle(boxesOf(tiles)));
  let byId = $derived(new Map(layout.map((b) => [b.id, b])));
  let order = $derived([...layout].sort((a, b) => a.y - b.y || a.x - b.x));
  let custom = $state(!!localStorage.getItem(KEY));
  let isDefault = $derived(!custom);
  let colW = $derived(Math.max(0, (width - GAP * (COLS - 1)) / COLS));
  const px = (b: Box) => ({ left: b.x * (colW + GAP), top: b.y * ROW, width: b.w * colW + (b.w - 1) * GAP });
  let gridHeight = $derived(Math.max(0, ...layout.map((b) => (b.y + b.h) * ROW)) - GAP);

  function commit(boxes: Box[]) {
    const before = tiles;
    tiles = settle(boxes).map(({ id, x, y, w }) => ({ id, x, y, w }));
    // Hidden cards keep the place they were given, if they ever were: the
    // default layout's y is only an order, so those go at the bottom
    for (const t of DEFAULT) {
      if (tiles.some((x) => x.id === t.id)) continue;
      tiles.push((custom && before.find((x) => x.id === t.id)) || { ...t, y: 100_000 });
    }
    localStorage.setItem(KEY, JSON.stringify(tiles));
    custom = true;
  }
  function reset() {
    tiles = structuredClone(DEFAULT);
    localStorage.removeItem(KEY);
    custom = false;
  }

  // Each card's height, so it takes the right number of 4px rows
  function measure(el: HTMLElement, id: BlockId) {
    const ro = new ResizeObserver(() => (heights[id] = el.offsetHeight));
    ro.observe(el);
    return { destroy: () => ro.disconnect() };
  }

  onMount(() => {
    const mq = matchMedia("(min-width: 1024px)");
    const set = () => (wide = mq.matches);
    set();
    mq.addEventListener("change", set);
    return () => mq.removeEventListener("change", set);
  });

  // Moving
  let drag = $state<{ id: BlockId; x: number; y: number; dx: number; dy: number; w: number; start: Box[] } | null>(null);
  let pending: { id: BlockId; x: number; y: number } | null = null;
  let dragged = false;

  function down(e: PointerEvent, id: BlockId) {
    if (!wide || e.button !== 0) return;
    if ((e.target as HTMLElement).closest("a, button, input, select, textarea, [data-no-drag]")) return;
    pending = { id, x: e.clientX, y: e.clientY };
  }
  function move(e: PointerEvent) {
    if (resizing) return resize(e);
    if (!pending) return;
    if (!drag) {
      if (Math.hypot(e.clientX - pending.x, e.clientY - pending.y) < 6) return;
      const g = grid!.getBoundingClientRect();
      const b = byId.get(pending.id)!;
      const p = px(b);
      drag = { id: pending.id, x: e.clientX, y: e.clientY, dx: pending.x - g.left - p.left, dy: pending.y - g.top - p.top, w: p.width, start: layout.map((b) => ({ ...b })) };
      dragged = true;
      document.body.classList.add("select-none");
      getSelection()?.removeAllRanges();
    }
    drag.x = e.clientX;
    drag.y = e.clientY;
    place();
  }

  // Where the carried card would land, and in what shape. Over an empty spot
  // narrower than the card (a one-column gap, say), it narrows to fill it;
  // anywhere else it keeps its own width, so dragging back out restores it.
  function place() {
    if (!drag || !grid) return;
    const g = grid.getBoundingClientRect();
    const b = drag.start.find((b) => b.id === drag!.id)!;
    const step = colW + GAP;
    const others = drag.start.filter((o) => o.id !== drag!.id);
    let y = Math.max(0, Math.round((drag.y - drag.dy - g.top) / ROW));
    let w = b.w;
    let x = Math.min(COLS - w, Math.max(0, Math.round((drag.x - drag.dx - g.left) / step)));

    // The empty columns in the row under the pointer
    const col = Math.min(COLS - 1, Math.max(0, Math.floor((drag.x - g.left + GAP / 2) / step)));
    const band = { y: Math.max(0, Math.floor((drag.y - g.top) / ROW) - 2), h: 4 };
    const free = (c: number) => !others.some((o) => o.x <= c && c < o.x + o.w && o.y < band.y + band.h && band.y < o.y + o.h);
    if (free(col)) {
      let lo = col, hi = col;
      while (lo > 0 && free(lo - 1)) lo--;
      while (hi < COLS - 1 && free(hi + 1)) hi++;
      const run = hi - lo + 1;
      if (run < w) {
        w = run;
        x = lo;
      } else x = Math.min(hi - w + 1, Math.max(lo, x));
    }

    // Over the upper half of a card in the same columns: take its place
    for (const o of others) {
      if (o.x >= x + w || x >= o.x + o.w) continue;
      if (y > o.y && y < o.y + o.h / 2) y = Math.min(y, o.y);
    }
    // A narrower card is taller; once it has reflowed, use its real height
    const h = w === b.w ? b.h : w === byId.get(b.id)?.w ? rowsOf(b.id) : b.h;
    const key = `${x},${y},${w},${h}`;
    if (key === lastSpot) return;
    lastSpot = key;
    gesture = settle(drag.start.map((o) => (o.id === drag!.id ? { ...o, x, y, w, h } : o)), undefined, drag.id);
  }
  // Re-place when the carried card's height changes as it reflows
  $effect(() => {
    if (!drag) return;
    void heights[drag.id];
    untrack(place);
  });
  let lastSpot = "";

  function up() {
    if ((drag || resizing) && gesture) commit(gesture);
    gesture = null;
    drag = null;
    resizing = null;
    pending = null;
    lastSpot = "";
    document.body.classList.remove("select-none");
    if (dragged) setTimeout(() => (dragged = false));
  }
  // The click that ends a drag isn't a click on whatever is under it
  function swallowClick(e: MouseEvent) {
    if (!dragged) return;
    e.preventDefault();
    e.stopPropagation();
    dragged = false;
  }

  // Resizing from either side, in whole columns; the card stays put
  let resizing = $state<{ id: BlockId; side: "left" | "right"; x0: number; cx: number; cy: number; start: Box[] } | null>(null);
  function startResize(e: PointerEvent, id: BlockId, side: "left" | "right") {
    e.stopPropagation();
    e.preventDefault();
    resizing = { id, side, x0: e.clientX, cx: e.clientX, cy: e.clientY, start: layout.map((b) => ({ ...b })) };
    gesture = resizing.start;
    document.body.classList.add("select-none");
  }
  function resize(e: PointerEvent) {
    if (!resizing) return;
    resizing.cx = e.clientX;
    resizing.cy = e.clientY;
    const steps = Math.round((e.clientX - resizing.x0) / (colW + GAP));
    const s = resizing.start.find((b) => b.id === resizing!.id)!;
    let { x, w } = s;
    if (resizing.side === "right") w = Math.min(COLS - s.x, Math.max(1, s.w + steps));
    else {
      x = Math.min(s.x + s.w - 1, Math.max(0, s.x + steps));
      w = s.x + s.w - x;
    }
    const key = `${x},${w}`;
    if (key === lastSpot) return;
    lastSpot = key;
    // Its height changes as its content reflows; use the latest measure
    gesture = settle(resizing.start.map((o) => (o.id === s.id ? { ...o, x, w, h: rowsOf(o.id) } : o)), s.id);
  }
  // The resized card's height follows its content as it reflows
  $effect(() => {
    if (!resizing || !gesture) return;
    const id = resizing.id;
    const h = rowsOf(id);
    const cur = gesture.find((b) => b.id === id);
    if (cur && cur.h !== h) gesture = settle(gesture.map((o) => (o.id === id ? { ...o, h } : o)), id);
  });

  // Keyboard: left and right move a focused card a column, up and down
  // past the card above or below it
  function key(e: KeyboardEvent, id: BlockId) {
    const b = byId.get(id)!;
    let next: Box | null = null;
    if (e.key === "ArrowLeft" || e.key === "ArrowRight") next = { ...b, x: Math.min(COLS - b.w, Math.max(0, b.x + (e.key === "ArrowRight" ? 1 : -1))) };
    else if (e.key === "ArrowUp" || e.key === "ArrowDown") {
      const side = layout.filter((o) => o.id !== id && o.x < b.x + b.w && b.x < o.x + o.w);
      const above = side.filter((o) => o.y < b.y).sort((a, c) => c.y - a.y)[0];
      const below = side.filter((o) => o.y > b.y).sort((a, c) => a.y - c.y)[0];
      if (e.key === "ArrowUp" && above) next = { ...b, y: above.y };
      if (e.key === "ArrowDown" && below) next = { ...b, y: below.y + 1 };
    }
    if (!next) return;
    e.preventDefault();
    const moved = next;
    commit(layout.map((o) => (o.id === id ? moved : o.y >= moved.y && o.id !== id && e.key === "ArrowUp" ? { ...o, y: o.y + 1 } : o)));
  }

  // Typed by kind, so that a new kind without its button fails svelte-check
  const actionIcon: Record<Attention["kind"], typeof ArrowRight> = { deploy: ArrowRight, server: Server, disk: Eraser, memory: Server, backup: Archive, "sign-in": ScrollText, backend: Waypoints, errors: Waypoints, "on-backups": Waypoints, "backup-backend": Waypoints, blocks: ShieldHalf, "waf-client": ShieldHalf };
  const actionLabel: Record<Attention["kind"], string> = { deploy: "Open the log", server: "Nodes", disk: "Nodes", memory: "Nodes", backup: "Backups", "sign-in": "Audit log", backend: "Open the route", errors: "Open the route", "on-backups": "Open the route", "backup-backend": "Open the route", blocks: "Its events", "waf-client": "Its events" };
</script>

<ChangeLog open={changelogOpen} onclose={() => (changelogOpen = false)} />

<svelte:window onpointermove={move} onpointerup={up} onpointercancel={up} onclickcapture={swallowClick} />

{#if error && !dash}
  <Alert kind="error">{error}</Alert>
{:else if !dash}
  <Loading label="Reading every node" />
{:else}
  <header class="mb-6 flex flex-wrap items-start justify-between gap-x-6 gap-y-4">
    <div class="min-w-0">
      <h1 class="font-slab font-bold text-[1.6rem] sm:text-[1.85rem] leading-[1.2] max-w-4xl text-balance break-words">{headline}</h1>
      <p class="text-muted-foreground mt-1.5">{subline}</p>
    </div>
    <div class="flex items-center gap-2 shrink-0 text-[13px] text-muted-foreground">
      <button
        class="inline-flex items-center gap-1.5 h-9 px-3 rounded-md text-[13px] font-medium text-foreground border border-input bg-card hover:bg-muted hover:border-foreground/30"
        onclick={() => (changelogOpen = true)}
      >
        <ScrollText class="w-4 h-4" /> Change log
      </button>
      <span class="ml-1">Checked {timeAgo(dash.at)}</span>
      <button
        class="inline-flex items-center justify-center h-10 w-10 rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
        title="Refresh" aria-label="Refresh" onclick={load} disabled={loading}
      >
        <RefreshCw class="w-4 h-4 {loading ? 'animate-spin' : ''}" />
      </button>
    </div>
  </header>

  {#if error}<div class="mb-4"><Alert kind="error">{error}</Alert></div>{/if}

  {#if $canEverywhere("docktrine.update")}<SelfUpdate onnotes={() => (changelogOpen = true)} />{/if}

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
    <a href="#/nodes" class="group relative flex-1 min-w-0 px-3 sm:px-5 pt-2.5 pb-3">
      <span class="flex items-center gap-2 text-[11px] uppercase tracking-[0.12em] font-medium whitespace-nowrap text-muted-foreground group-hover:text-foreground">
        <span class="light {online === dash.servers.length ? 'light-live' : 'light-failed'} !w-2 !h-2"></span>Nodes online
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

  {#if alerts.length}
    <section aria-labelledby="alerts" class="mt-8" data-testid="alerts">
      <div class="flex items-baseline justify-between gap-4 mb-3">
        <h2 id="alerts" class="section-title">Alerts</h2>
        <span class="text-[13px] text-muted-foreground">{alerts.length} open, worst first; they resolve by themselves</span>
      </div>
      <ol class="riveted px-4 sm:px-6 py-1.5">
        {#each alerts as al (al.id)}
          <li class="border-b last:border-0 grid grid-cols-[auto_minmax(0,1fr)] sm:grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-x-3.5 gap-y-1 py-3">
            <span class="flex h-6 items-center"><span class="light {al.severity === 'critical' ? 'light-failed' : 'light-deploying !animate-none'}"></span></span>
            <div class="min-w-0">
              <p>
                <span class="font-mono text-[14px] break-all">{al.subject}</span>
                <span class="{al.severity === 'critical' ? 'text-destructive' : 'text-warning'} font-medium ml-1">{al.kind}</span>
              </p>
              <p class="text-[13px] text-muted-foreground mt-0.5 break-words">{al.message}</p>
            </div>
            <span class="col-start-2 sm:col-start-auto text-[12px] text-muted-foreground whitespace-nowrap" title="Last seen {new Date(al.last_seen).toLocaleString()}">since {timeAgo(al.first_seen)}
              {#if al.kind.startsWith("cert-") || al.kind.startsWith("lb-")} · <a href="#/routes" class="text-link hover:underline">Routes</a>{/if}{#if al.kind.startsWith("network-")} · <a href="#/network" class="text-link hover:underline">Network</a>{/if}{#if al.kind.startsWith("database-")} · <a href="#/databases/{encodeURIComponent(al.subject)}" class="text-link hover:underline">Database</a>{/if}{#if al.kind.startsWith("key-")} · <a href="#/account" class="text-link hover:underline">API keys</a>{/if}{#if (al.kind === "alert-channel" || al.kind === "heartbeat") && $canEverywhere("alerts.manage")} · <a href="#/alerts" class="text-link hover:underline">{al.kind === "heartbeat" ? "Heartbeat" : "Channels"}</a>{/if}</span>
          </li>
        {/each}
      </ol>
    </section>
  {/if}

  {#if wide}
    <div bind:this={grid} bind:clientWidth={width} class="relative mt-8" style="height: {gridHeight}px">
      {#if drag && byId.get(drag.id)}
        {@const target = byId.get(drag.id)!}
        {@const tp = px(target)}
        <!-- The shape and place the carried card will take -->
        <div
          data-drop-preview
          class="absolute top-0 left-0 z-10 pointer-events-none rounded-lg bg-brass/[0.07] ring-2 ring-inset ring-brass/40 transition-[transform,width,height] duration-150 ease-out"
          style="transform: translate({tp.left}px, {tp.top}px); width: {tp.width}px; height: {target.h * ROW - GAP}px"
        ></div>
      {/if}
      {#each order as b (b.id)}
        {@const p = px(b)}
        {@const lifted = drag?.id === b.id}
        <!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
        <div
          data-tile={b.id}
          role="group"
          aria-label="{TITLES[b.id]}. Arrow keys move it."
          tabindex="0"
          class="group/tile absolute top-0 left-0 rounded-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring
            {drag ? 'cursor-grabbing' : 'cursor-grab'} {gesture ? 'transition-[transform,width] duration-200 ease-out' : ''}"
          style="transform: translate({p.left}px, {p.top}px); width: {p.width}px"
          onpointerdown={(e) => down(e, b.id)}
          onkeydown={(e) => key(e, b.id)}
        >
          <div use:measure={b.id} class={lifted ? "invisible" : ""}>
            {@render block(b.id, dash)}
          </div>
          {#if !drag && (!resizing || resizing.id === b.id)}
            <!-- A resize edge on each side, each in its own half of the gap -->
            {#each ["left", "right"] as const as side}
              <div
                class="absolute top-0 w-[14px] cursor-col-resize touch-none group/edge {side === 'left' ? '-left-[15px]' : '-right-[15px]'}"
                style="height: {heights[b.id] ?? 0}px"
                role="separator"
                aria-orientation="vertical"
                aria-label="Resize {TITLES[b.id]} from the {side}"
                data-no-drag
                onpointerdown={(e) => startResize(e, b.id, side)}
              >
                <span
                  class="absolute top-6 left-1/2 -translate-x-1/2 h-10 w-1.5 rounded-full bg-foreground/40 transition-opacity
                    {resizing?.id === b.id && resizing.side === side ? 'opacity-100' : 'opacity-0 group-hover/edge:opacity-100'}"
                ></span>
              </div>
            {/each}
          {/if}
        </div>
      {/each}
    </div>
  {:else}
    <!-- Narrow screens: one column, in the same order -->
    <div class="mt-8 space-y-8">
      {#each order as b (b.id)}<div>{@render block(b.id, dash)}</div>{/each}
    </div>
  {/if}

  {#if drag}
    <!-- The card being carried -->
    <div
      class="fixed z-50 pointer-events-none p-3 rounded-lg bg-background shadow-2xl ring-1 ring-foreground/10"
      style="left: {drag.x - drag.dx - 12}px; top: {drag.y - drag.dy - 12}px; width: {drag.w + 24}px"
    >
      {@render block(drag.id, dash)}
    </div>
  {/if}

  {#if resizing}
    <div
      class="fixed z-50 pointer-events-none px-2 py-1 rounded bg-iron text-iron-foreground text-[12px] font-medium shadow-lg whitespace-nowrap"
      style="left: {resizing.cx > innerWidth - 160 ? resizing.cx - 130 : resizing.cx + 14}px; top: {resizing.cy + 14}px"
    >
      {byId.get(resizing.id)?.w} of {COLS} columns
    </div>
  {/if}

  {#if !isDefault}
    <p class="mt-2 text-right">
      <button class="text-[13px] text-link hover:underline underline-offset-2 inline-flex items-center gap-1.5" onclick={reset}>
        <RotateCcw class="w-3.5 h-3.5" /> Reset the layout
      </button>
    </p>
  {:else if wide}
    <p class="mt-2 text-right text-[12px] text-muted-foreground">Drag a card to move it; drag either edge to resize it.</p>
  {/if}
{/if}

{#snippet block(id: BlockId, dash: Dashboard)}
  {#if id === "attention"}{@render attentionBlock(dash)}
  {:else if id === "nodes"}{@render nodesBlock(dash)}
  {:else if id === "deploys"}{@render deploysBlock(dash)}
  {:else if id === "updates"}{@render updatesBlock()}
  {:else if id === "backups"}{@render backupsBlock(dash)}
  {:else if id === "access"}{@render accessBlock(dash)}
  {:else if id === "registry" && registry}{@render registryBlock(registry)}
  {:else if id === "traffic" && dash.load_balancer}<TrafficCard lb={dash.load_balancer} />
  {:else if id === "databases"}<DatabasesCard all={databases} />
  {:else if id === "balancer" && dash.load_balancer}<BalancerCard lb={dash.load_balancer} at={dash.at} />
  {/if}
{/snippet}

{#snippet attentionBlock(dash: Dashboard)}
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
                    <a href={a.link} class="engraved text-[17px] hover:text-brass [overflow-wrap:anywhere]">{a.subject}</a>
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
      <p class="riveted px-4 sm:px-6 py-4 text-sm text-muted-foreground">No failed deploys, full disks, failing backends, stale backups, spikes of blocked requests or suspicious sign-ins.</p>
    {/if}
  </section>
{/snippet}

{#snippet nodesBlock(dash: Dashboard)}
  <section aria-labelledby="servers">
    <div class="flex items-baseline justify-between gap-4 mb-3">
      <h2 id="servers" class="section-title">Nodes</h2>
      <a href="#/nodes" class="text-[13px] text-link hover:underline underline-offset-2">All nodes</a>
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
              <a href="#/nodes" class="engraved text-[17px] leading-none hover:text-brass truncate">{s.name}</a>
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
{/snippet}

{#snippet deploysBlock(dash: Dashboard)}
  <section aria-labelledby="deploys">
    <div class="flex items-baseline justify-between gap-4 mb-3">
      <h2 id="deploys" class="section-title">Deploys</h2>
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
                <AppIcon app="{dep.app}/{dep.environment}" class="inline size-4 -mt-1 mr-1 text-brass" /><span class="engraved text-[16px] group-hover:text-brass">{dep.app}/{dep.environment}</span>
                {#if dep.status === "failed"}<span class="text-sm text-destructive">failed</span>
                {:else if dep.status !== "succeeded"}<span class="text-sm text-warning">deploying</span>{/if}
                {#if dep.created_by}<span class="hidden sm:inline text-sm text-muted-foreground">by {dep.created_by}</span>{/if}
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
{/snippet}

{#snippet updatesBlock()}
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
              <a href="#/apps/{a.environment.app}/{a.environment.name}" class="engraved text-[16px] hover:text-brass truncate"><AppIcon app="{a.environment.app}/{a.environment.name}" class="inline size-4 -mt-1 mr-1.5 text-brass" />{a.environment.app}/{a.environment.name}</a>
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
{/snippet}

{#snippet backupsBlock(dash: Dashboard)}
  <section aria-labelledby="backups">
    <div class="flex items-baseline justify-between gap-4 mb-3">
      <h2 id="backups" class="section-title">Backups</h2>
      <span class="text-[13px] text-muted-foreground">{bytes(dash.backup_bytes)} kept</span>
    </div>
    <div class="riveted px-4 sm:px-5 py-2">
      {#if dash.backups.length}
        <table class="w-full text-sm table-fixed">
          <thead>
            <tr class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
              <th class="font-medium py-2 pr-3">Environment</th>
              <th class="font-medium py-2 text-right w-[4.5rem] 2xl:w-[7.5rem]">Size</th>
            </tr>
          </thead>
          <tbody class="[&>tr>td]:border-t [&>tr>td]:py-2.5">
            {#each dash.backups as b}
              <tr>
                <td class="pr-3">
                  <span class="flex items-center gap-2.5 min-w-0">
                    <span class="light {stale(b.last_good) ? 'light-failed' : 'light-live'} !w-2 !h-2"></span>
                    <a href="#/apps/{b.app}/{b.environment}/backups" class="engraved text-[15px] truncate hover:text-brass" title="{b.app}/{b.environment}"><AppIcon app="{b.app}/{b.environment}" class="inline size-4 -mt-1 mr-1.5 text-brass" />{b.app}/{b.environment}</a>
                  </span>
                  <span class="block ml-[1.125rem] text-[12px] {stale(b.last_good) ? 'text-destructive font-medium' : 'text-muted-foreground'}">
                    {b.last_good ? `last good ${timeAgo(b.last_good)}` : "never backed up"}
                  </span>
                </td>
                <td class="text-right tabular-nums text-muted-foreground whitespace-nowrap">
                  <span class="inline-flex items-center gap-2 justify-end">
                    {bytes(b.size)}
                    <span class="hidden 2xl:block w-12 h-1.5 rounded-full bg-foreground/10">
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
{/snippet}

{#snippet accessBlock(dash: Dashboard)}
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
        <a href="#/account" class="text-link hover:underline underline-offset-2">Review API keys</a>
      </p>
    </div>
  </section>
{/snippet}

{#snippet registryBlock(registry: RegistryOverview)}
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
              <li class="flex flex-col sm:flex-row sm:items-baseline sm:justify-between gap-x-3 gap-y-0.5 py-2 border-b last:border-0">
                <span class="font-mono text-[12px] truncate min-w-0">{p.repo}:{p.tag}</span>
                <span class="text-muted-foreground truncate sm:shrink-0 sm:max-w-[50%]">{p.pushed_by} · {timeAgo(p.pushed_at)}</span>
              </li>
            {/each}
          </ul>
        {/if}
      </div>
    </section>
  {/if}
{/snippet}

