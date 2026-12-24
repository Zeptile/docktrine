<script lang="ts">
  // The times a database can be restored to, a bar for each place snapshots
  // are kept: filled where any moment works, a hole where nothing does, and
  // a tick for each snapshot
  import type { DatabaseSnapshot, SnapshotTarget } from "$lib/api";
  import { moment } from "$lib/databases";

  let { targets, snapshots }: { targets: SnapshotTarget[]; snapshots: DatabaseSnapshot[] } = $props();

  const ms = (iso: string) => new Date(iso).getTime();
  let shown = $derived(targets.filter((t) => t.from && t.to));
  // Asked for again whenever the snapshots are
  let now = $derived.by(() => { void targets; return Date.now(); });
  // An hour at least, or the first snapshot would fill the bar
  let span = $derived(Math.max(3_600_000, ...shown.map((t) => now - ms(t.from!))) * 1.02);
  const x = (at: number) => `${Math.max(0, 100 * (1 - (now - at) / span)).toFixed(2)}%`;
  const w = (from: number, to: number) => `max(3px, ${((100 * (to - from)) / span).toFixed(2)}%)`;
  // What's left of the range between its gaps
  function spans(t: SnapshotTarget): [number, number][] {
    const out: [number, number][] = [];
    let from: number | undefined = ms(t.from!);
    for (const g of t.gaps) {
      if (from !== undefined) out.push([from, ms(g.from)]);
      from = g.to ? ms(g.to) : undefined;
    }
    if (from !== undefined) out.push([from, Math.max(from, ms(t.to!))]);
    return out;
  }
  const ticks = (t: SnapshotTarget) => snapshots.filter((s) => s.status === "ok" && s.target === t.kind && s.finished_at);
  const title = (t: SnapshotTarget) => (t.kind === "node" ? "On the node" : t.kind);
  // Days, or times when it's all within two of them
  const label = (at: number) => new Date(at).toLocaleString(undefined, span > 2 * 86_400_000 ? { day: "numeric", month: "short" } : { hour: "2-digit", minute: "2-digit" });
  const says = (t: SnapshotTarget) =>
    `${title(t)}: any moment from ${moment(t.from!)} to ${moment(t.to!)}${t.gaps.length ? `, except ${t.gaps.map((g) => `${moment(g.from)} to ${g.to ? moment(g.to) : "now"}`).join(", ")}` : ""}`;
</script>

<div class="text-[13px]" data-testid="range">
  <div class="space-y-3">
    {#each shown as t (t.kind)}
      <div class="sm:flex items-center gap-4">
        <span class="block sm:w-24 shrink-0 text-muted-foreground mb-1 sm:mb-0">{title(t)}</span>
        <div class="relative h-6 grow rounded-sm bg-muted overflow-hidden" role="img" aria-label={says(t)}>
          {#each spans(t) as [a, b]}
            <span class="absolute inset-y-0 bg-success/40 rounded-sm" style="left: {x(a)}; width: {w(a, b)}"></span>
          {/each}
          {#each ticks(t) as s (s.id)}
            <span class="absolute inset-y-1 w-[2px] bg-success" style="left: {x(ms(s.finished_at!))}" title="{s.type} snapshot, {moment(s.started_at)}"></span>
          {/each}
        </div>
      </div>
    {/each}
  </div>
  <div class="sm:pl-28 mt-1.5 flex justify-between text-[12px] text-muted-foreground tabular-nums">
    <span>{label(now - span)}</span><span>{label(now - span / 2)}</span><span>now</span>
  </div>
</div>
