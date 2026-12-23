<script lang="ts">
  // The lines of the constellation: every link at once, with an arrow at the
  // app it opens. An app under the pointer keeps its own and dims the rest.
  import type { Line } from "./constellation";
  import type { Tie } from "./orbit";

  let { lines, hot, color }: { lines: Line[]; hot: string; color: Record<Tie["level"], string> } = $props();
</script>

{#each lines as l (l.tie.key)}
  {@const on = l.tie.from === hot || l.tie.to === hot}
  <g class="{color[l.tie.level]} {on ? 'on' : hot ? 'dim' : ''}" data-line={l.tie.key}>
    <path d={l.d} class="line" stroke-width={on ? 2.5 : 1.5} stroke-linecap="round" stroke-dasharray={l.open ? undefined : "4 6"} />
    {#if l.open}<path d={l.d} class="flow" stroke-width="4.5" stroke-linecap="round" />{/if}
    <path d="M-5 -4L0 0L-5 4" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" transform="translate({l.end.x} {l.end.y}) rotate({l.turn})" />
  </g>
{/each}

<style>
  g { transition: opacity 150ms; }
  .line { stroke: currentColor; stroke-opacity: 0.6; }
  .on .line { stroke-opacity: 1; }
  .dim { opacity: 0.15; }
  .flow { stroke: currentColor; stroke-dasharray: 0.1 47.9; animation: flow 4s linear infinite; }
  @keyframes flow { from { stroke-dashoffset: 48; } to { stroke-dashoffset: 0; } }
  @media (prefers-reduced-motion: reduce) { .flow { animation: none; } }
</style>
