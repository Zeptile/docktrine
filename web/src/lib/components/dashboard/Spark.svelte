<script lang="ts">
  import type { Point } from "$lib/api";

  // A sparkline of percentages over a window ending now, in the text colour
  let { points, hours = 24, title = "" }: { points: Point[]; hours?: number; title?: string } = $props();

  const W = 160, H = 24;
  let path = $derived.by(() => {
    const end = Date.now(), start = end - hours * 3600_000;
    const xy = points.map((p) => [
      ((new Date(p.at).getTime() - start) / (end - start)) * W,
      H - (Math.min(100, Math.max(0, p.value)) / 100) * H,
    ]);
    if (xy.length < 2) return null;
    const line = xy.map(([x, y], i) => `${i ? "L" : "M"}${x.toFixed(1)},${y.toFixed(1)}`).join("");
    return { line, area: `${line}L${xy[xy.length - 1][0].toFixed(1)},${H}L${xy[0][0].toFixed(1)},${H}Z` };
  });
</script>

<svg viewBox="0 0 {W} {H}" preserveAspectRatio="none" class="block w-full h-6 overflow-visible" role="img" aria-label={title}>
  {#if path}
    <path d={path.area} fill="currentColor" fill-opacity="0.12" />
    <path d={path.line} fill="none" stroke="currentColor" stroke-width="1.25" vector-effect="non-scaling-stroke" />
  {:else}
    <line x1="0" x2={W} y1={H - 0.5} y2={H - 0.5} stroke="currentColor" stroke-opacity="0.25" stroke-dasharray="2 3" vector-effect="non-scaling-stroke" />
  {/if}
</svg>
