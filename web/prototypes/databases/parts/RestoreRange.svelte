<script lang="ts">
  // The times a database can be restored to, a bar for each place snapshots
  // are kept: filled where any moment works, a hole where nothing does, and
  // a tick for each snapshot. Pick one with the field in the drawer: a bar
  // this wide is 40 minutes a pixel.
  import { ago, at, DAY, type Db, type Target } from "../data";
  let { db, moment }: { db: Db; moment?: string } = $props();

  let shown = $derived(db.targets.filter((t) => t.from !== undefined));
  let days = $derived(Math.max(1, ...shown.map((t) => t.from!)) * 1.02);
  const x = (d: number) => `${(100 * (1 - d / days)).toFixed(2)}%`;
  const w = (from: number, to: number) => `max(3px, ${((100 * (from - to)) / days).toFixed(2)}%)`;
  // What's left of the range between its gaps
  const spans = (t: Target): [number, number][] => {
    const out: [number, number][] = [];
    let from = t.from!;
    for (const [a, b] of t.gaps ?? []) { out.push([from, a]); from = b; }
    return [...out, [from, t.to!]];
  };
  const daysAgo = (iso: string) => (Date.now() - new Date(iso).getTime()) / 86_400_000;
  let ticks = $derived((t: Target) => db.snapshots.filter((s) => s.level === "ok" && s.in.includes(t.id === "s3" ? "S3" : "node") && daysAgo(s.at) <= t.from!));
  const day = (d: number) => new Date(ago(d * DAY)).toLocaleDateString("en-GB", { day: "numeric", month: "short" });
</script>

<div class="text-[13px]" data-testid="range">
  <div class="space-y-3">
    {#each shown as t (t.id)}
      <div class="sm:flex items-center gap-4">
        <span class="block sm:w-24 shrink-0 text-muted-foreground mb-1 sm:mb-0">{t.title}</span>
        <div class="relative h-6 grow rounded-sm bg-muted" role="img"
          aria-label="{t.title}: any moment from {at(ago(t.from! * DAY))} to {t.to! < 0.005 ? 'a minute ago' : at(ago(t.to! * DAY))}{t.gaps?.length ? `, except ${t.gaps.map(([a, b]) => `${at(ago(a * DAY))} to ${at(ago(b * DAY))}`).join(', ')}` : ''}">
          {#each spans(t) as [a, b]}
            <span class="absolute inset-y-0 bg-success/40 rounded-sm" style="left: {x(a)}; width: {w(a, b)}"></span>
          {/each}
          {#each ticks(t) as s (s.label)}
            <span class="absolute inset-y-1 w-[2px] bg-success" style="left: {x(daysAgo(s.at))}" title="{s.type} snapshot, {at(s.at)}"></span>
          {/each}
          {#if moment}<span class="absolute -inset-y-1 w-[3px] rounded-full bg-brass" style="left: {x(daysAgo(moment))}"></span>{/if}
        </div>
      </div>
    {/each}
  </div>
  <div class="sm:pl-28 mt-1.5 flex justify-between text-[12px] text-muted-foreground tabular-nums">
    <span>{day(days)}</span><span>{day(days / 2)}</span><span>now</span>
  </div>
</div>
