<script lang="ts" module>
  import type { Level } from "./diagram";
  export interface Line {
    key: string;
    d: string;
    level: Level;
    width: number;
    // Nothing new goes there now
    dashed?: boolean;
    // To backups: shorter dashes, apart from a standby's
    backup?: boolean;
    // 0 stands still; see speed() in diagram.ts
    speed: number;
    dim?: boolean;
    // Through the WireGuard network: drawn inside a pipe
    tunnel?: boolean;
  }
</script>

<script lang="ts">
  // The lines of a traffic diagram, with dots that move as fast as the
  // measured traffic. The boxes are HTML on top, at the same coordinates.
  import { levelClass } from "./util";
  let { lines, height }: { lines: Line[]; height: number } = $props();
</script>

<svg class="absolute inset-0 w-full pointer-events-none" {height} aria-hidden="true" fill="none">
  {#each lines as l (l.key)}
    <g class="{levelClass[l.level]} line" class:dim={l.dim} data-line={l.key} data-speed={l.speed}>
      {#if l.tunnel}
        <path d={l.d} stroke="rgb(var(--brass))" stroke-width="15" stroke-opacity="0.55" />
        <path d={l.d} stroke="rgb(var(--card))" stroke-width="12.5" />
        <path d={l.d} stroke="rgb(var(--brass))" stroke-width="12.5" stroke-opacity="0.1" />
      {/if}
      <path d={l.d} stroke="currentColor" stroke-width={l.width} stroke-opacity={l.dashed ? 0.75 : 0.4} stroke-dasharray={l.dashed ? (l.backup ? "2 5" : "5 5") : undefined} />
      {#if l.speed > 0}
        <path d={l.d} class="flow speed-{l.speed}" stroke="currentColor" stroke-width={Math.max(3, Math.min(5, l.width))} stroke-linecap="round" stroke-dasharray="0.1 23.9" />
      {/if}
    </g>
  {/each}
</svg>

<style>
  .line { transition: opacity 120ms; }
  .dim { opacity: 0.15; }
  path { transition: stroke-width 400ms; }
  .flow { animation: flow 2.4s linear infinite; }
  .speed-2 { animation-duration: 1.4s; }
  .speed-3 { animation-duration: 0.8s; }
  .speed-4 { animation-duration: 0.45s; }
  @keyframes flow { from { stroke-dashoffset: 24; } to { stroke-dashoffset: 0; } }
  @media (prefers-reduced-motion: reduce) {
    .flow { animation: none; }
  }
</style>
