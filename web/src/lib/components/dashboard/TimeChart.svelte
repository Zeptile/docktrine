<script lang="ts">
  import type { Point } from "$lib/api";

  // A time chart with a y axis, filled areas, lines labelled at their right
  // end, and optionally a dashed projection past now.
  type Line = { points: Point[]; label: string; cls: string; strong?: boolean; project?: { at: string; value: number } };
  type Area = { top: Point[]; bottom?: Point[]; cls: string; opacity: number; stroke?: boolean };
  let {
    height,
    from,
    to,
    until,
    yMax,
    yTicks,
    unit = (v: number) => String(v),
    xTicks,
    lines = [],
    areas = [],
    label,
  }: {
    height: number;
    from: number;
    to: number;
    until?: number;
    yMax: number;
    yTicks: number[];
    unit?: (v: number) => string;
    xTicks: { at: number; label: string }[];
    lines?: Line[];
    areas?: Area[];
    label: string;
  } = $props();

  let W = $state(0);
  const padT = 6, padB = 18;
  let padL = $derived(Math.max(...yTicks.map((t) => unit(t).length)) * 6 + 10);
  // Room at the right for the lines' labels: enough for the longest, up to
  // a third of a narrow chart, after which they're shortened
  let padR = $derived(
    Math.round(Math.min(Math.max(64, Math.max(0, ...lines.map((l) => l.label.length)) * 6.2 + 10), Math.max(64, W / 3)))
  );
  let fit = $derived((s: string) => {
    const max = Math.floor((padR - 8) / 6.2);
    return s.length > max ? s.slice(0, Math.max(1, max - 1)) + "…" : s;
  });
  let end = $derived(until ?? to);
  let x = $derived((t: number) => padL + ((t - from) / (end - from)) * Math.max(0, W - padL - padR));
  let y = $derived((v: number) => padT + (1 - Math.min(v, yMax) / yMax) * (height - padT - padB));
  const ms = (p: Point) => new Date(p.at).getTime();
  let pathOf = $derived((ps: Point[]) => ps.map((p, i) => `${i ? "L" : "M"}${x(ms(p)).toFixed(1)},${y(p.value).toFixed(1)}`).join(""));

  // Labels at the lines' ends, pushed apart so they don't overlap
  let labels = $derived.by(() => {
    const ls = lines
      .filter((l) => l.points.length)
      .map((l) => ({ l, y: y((l.project ?? l.points[l.points.length - 1]).value) + 3.5 }))
      .sort((a, b) => a.y - b.y);
    for (let i = 1; i < ls.length; i++) ls[i].y = Math.max(ls[i].y, ls[i - 1].y + 12);
    return ls;
  });
</script>

<div bind:clientWidth={W} role="img" aria-label={label}>
  {#if W}
    <svg width={W} {height} class="block overflow-visible text-muted-foreground">
      {#each yTicks as t}
        <line x1={padL} x2={W - padR} y1={y(t)} y2={y(t)} stroke="currentColor" stroke-opacity={t ? 0.12 : 0.3} />
        <text x={padL - 6} y={y(t) + 3.5} text-anchor="end" font-size="10" fill="currentColor" class="tabular-nums">{unit(t)}</text>
      {/each}
      {#each xTicks as t}
        <text x={x(t.at)} y={height - 3} text-anchor="middle" font-size="10" fill="currentColor">{t.label}</text>
      {/each}
      {#if until}
        <line x1={x(to)} x2={x(to)} y1={padT} y2={height - padB} stroke="currentColor" stroke-opacity="0.35" stroke-dasharray="2 3" />
      {/if}
      {#each areas as a}
        {#if a.top.length > 1}
          {@const bottom = a.bottom?.length === a.top.length
            ? [...a.bottom].reverse().map((p) => `L${x(ms(p)).toFixed(1)},${y(p.value).toFixed(1)}`).join("")
            : `L${x(ms(a.top[a.top.length - 1])).toFixed(1)},${y(0)}L${x(ms(a.top[0])).toFixed(1)},${y(0)}`}
          <g class={a.cls}>
            <path d="{pathOf(a.top)}{bottom}Z" fill="currentColor" fill-opacity={a.opacity} />
            {#if a.stroke}<path d={pathOf(a.top)} fill="none" stroke="currentColor" stroke-width="1.5" />{/if}
          </g>
        {/if}
      {/each}
      {#each lines as l}
        {#if l.points.length}
          {@const last = l.points[l.points.length - 1]}
          <g class={l.cls}>
            <path d={pathOf(l.points)} fill="none" stroke="currentColor" stroke-width={l.strong ? 2 : 1.5} />
            {#if l.project}
              <path
                d="M{x(ms(last))},{y(last.value)}L{x(ms(l.project))},{y(l.project.value)}"
                fill="none"
                stroke="currentColor"
                stroke-width="1.5"
                stroke-dasharray="4 3"
              />
              <circle cx={x(ms(l.project))} cy={y(l.project.value)} r="3" fill="currentColor" />
            {/if}
          </g>
        {/if}
      {/each}
      {#each labels as { l, y: ly }}
        <text x={W - padR + 6} y={ly} font-size="11" fill="currentColor" font-weight={l.strong ? 600 : 400} class={l.cls}><title>{l.label}</title>{fit(l.label)}</text>
      {/each}
    </svg>
  {/if}
</div>
