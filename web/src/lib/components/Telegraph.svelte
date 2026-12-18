<script lang="ts">
  // A thin tape in the top bar of what just happened: the latest deploy of
  // each environment, newest first. It rolls on to the next every few
  // seconds, holds still under the pointer, and opens the environment when
  // clicked. Refreshed every half minute.
  import { onMount } from "svelte";
  import { api, type AppSummary, type DeploymentStatus } from "$lib/api";

  interface Line {
    key: string;
    href: string;
    name: string;
    status: DeploymentStatus;
    at: string;
  }

  const SHOWN = 5;
  const HOLD = 4500;
  const ROW = 42;
  const said: Record<DeploymentStatus, string> = {
    running: "deploying",
    pending: "waiting to deploy",
    succeeded: "deployed",
    failed: "deploy failed",
  };

  let lines = $state<Line[]>([]);
  let at = $state(0);
  // Off for the jump from the copy of the first line back to the first
  let gliding = $state(true);
  let held = false;
  let now = $state(Date.now());

  function read(list: AppSummary[]): Line[] {
    return list
      .filter((s) => s.latest_deployment)
      .map((s) => {
        const e = s.environment;
        const d = s.latest_deployment!;
        return {
          key: `${d.id}`,
          href: `#/apps/${encodeURIComponent(e.app)}/${encodeURIComponent(e.name)}`,
          name: `${e.app}/${e.name}`,
          status: d.status,
          at: d.created_at,
        };
      })
      .sort((a, b) => b.at.localeCompare(a.at))
      .slice(0, SHOWN);
  }

  // Short, for a narrow tape: 42s, 8m, 3h, 2d
  function ago(iso: string) {
    const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
    if (s < 60) return `${s}s`;
    if (s < 3600) return `${Math.round(s / 60)}m`;
    if (s < 86400) return `${Math.round(s / 3600)}h`;
    return `${Math.round(s / 86400)}d`;
  }

  function load() {
    api.apps.list().then((list) => {
      lines = read(list);
      if (at >= lines.length) at = 0;
    }, () => {});
  }

  function step() {
    if (held || lines.length < 2 || document.hidden) return;
    gliding = true;
    at++;
  }

  // At the copy of the first line: back to the real one, unseen
  function landed() {
    if (at < lines.length) return;
    gliding = false;
    at = 0;
    requestAnimationFrame(() => requestAnimationFrame(() => (gliding = true)));
  }

  onMount(() => {
    load();
    const still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    const roll = setInterval(() => (still ? lines.length && (at = (at + 1) % lines.length) : step()), HOLD);
    const refresh = setInterval(load, 30_000);
    const tick = setInterval(() => (now = Date.now()), 1000);
    return () => {
      clearInterval(roll);
      clearInterval(refresh);
      clearInterval(tick);
    };
  });

  // The first line again at the end, so the roll can carry on round
  let rows = $derived(lines.length > 1 ? [...lines, { ...lines[0], key: lines[0].key + "-again" }] : lines);
</script>

{#if lines.length}
  <div
    class="tape well relative h-[42px] overflow-hidden rounded-lg font-mono text-[12.5px]"
    role="region"
    aria-label="Recent deploys"
    onpointerenter={() => (held = true)}
    onpointerleave={() => (held = false)}
    onfocusin={() => (held = true)}
    onfocusout={() => (held = false)}
  >
    <ul
      class="roll"
      class:gliding
      style="transform: translateY({-at * ROW}px)"
      ontransitionend={(e) => e.target === e.currentTarget && landed()}
    >
      {#each rows as line, i (line.key)}
        <li>
          <a
            href={line.href}
            tabindex={i === at % lines.length && i < lines.length ? 0 : -1}
            class="h-[42px] flex items-center gap-2.5 pl-3 pr-3 text-iron-muted hover:text-iron-foreground whitespace-nowrap"
          >
            <span class="dot {line.status}" aria-hidden="true"></span>
            <span class="text-iron-foreground font-medium truncate">{line.name}</span>
            <span class="shrink-0">{said[line.status]}</span>
            <span class="ml-auto pl-3 text-[11px] opacity-70 shrink-0">{ago(line.at)}</span>
          </a>
        </li>
      {/each}
    </ul>
  </div>
{/if}

<style>
  .well {
    background: rgb(0 0 0 / 0.28);
    box-shadow:
      inset 0 1px 3px rgb(0 0 0 / 0.5),
      0 1px 0 rgb(255 255 255 / 0.06);
  }
  .roll.gliding {
    transition: transform 650ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  /* Lines fade as they pass the edges, like tape under glass */
  .tape::after {
    content: "";
    position: absolute;
    inset: 0;
    pointer-events: none;
    border-radius: inherit;
    background: linear-gradient(180deg, rgb(var(--iron) / 0.55), transparent 28%, transparent 72%, rgb(var(--iron) / 0.55));
  }
  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
    background: rgb(var(--iron-muted));
  }
  .dot.succeeded {
    background: rgb(112 188 164);
  }
  .dot.failed {
    background: rgb(232 108 92);
  }
  .dot.running,
  .dot.pending {
    background: rgb(232 178 86);
    animation: busy 1.6s ease-in-out infinite;
  }
  @keyframes busy {
    50% {
      box-shadow: 0 0 6px 1px rgb(232 178 86 / 0.7);
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .roll.gliding,
    .dot {
      transition: none;
      animation: none;
    }
  }
</style>
