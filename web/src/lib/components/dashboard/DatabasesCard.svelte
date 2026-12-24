<script lang="ts">
  // A line for each database that needs someone, up to four, and one for the
  // rest
  import type { DatabaseDetails } from "$lib/api";
  import { byUrgency, summary } from "$lib/databases";
  import { lamp, tone } from "../ui/state";

  let { all }: { all: DatabaseDetails[] } = $props();

  let rows = $derived(all.map((d) => ({ d, s: summary(d) })).sort(byUrgency));
  let bad = $derived(rows.filter((r) => r.s.level === "bad" || r.s.level === "warn"));
  let shown = $derived(bad.slice(0, 4));
  let running = $derived(rows.filter((r) => r.s.level === "ok").length);
  // Stopped, destroyed, or being changed
  let other = $derived(rows.length - bad.length - running);
</script>

{#snippet rest(id: string, light: string, label: string, value: string)}
  <li>
    <a href="#/databases" class="group flex items-baseline justify-between gap-3 py-2.5" data-row={id}>
      <span class="inline-flex items-center gap-2.5 text-muted-foreground group-hover:text-foreground"><span class="light {light} !w-2 !h-2"></span>{label}</span>
      <span class="text-right font-medium group-hover:text-brass">{value}</span>
    </a>
  </li>
{/snippet}

<section aria-labelledby="databases" data-testid="databases-card">
  <div class="flex items-baseline justify-between gap-4 mb-3">
    <h2 id="databases" class="section-title">Databases</h2>
    <a href="#/databases" class="text-[13px] text-link hover:underline underline-offset-2">All databases</a>
  </div>
  <ul class="riveted px-4 sm:px-5 py-1 text-sm [&>li]:border-b [&>li:last-child]:border-0">
    {#each shown as { d, s } (d.name)}
      <li>
        <a href="#/databases/{encodeURIComponent(d.name)}" class="group block py-2.5" data-row={d.name}>
          <span class="flex items-baseline justify-between gap-3">
            <span class="inline-flex items-center gap-2.5 min-w-0 font-medium group-hover:text-brass"><span class="light {lamp[s.level]} !w-2 !h-2 shrink-0"></span><span class="truncate">{d.name}</span></span>
            <span class="{tone[s.level]} text-right">{s.text}</span>
          </span>
          {#if s.problems[0]}<span class="block ml-[1.125rem] mt-0.5 text-[12px] text-muted-foreground break-words">{s.problems[0].title}</span>{/if}
        </a>
      </li>
    {/each}
    {#if bad.length > shown.length}{@render rest("more", lamp.warn, `${bad.length - shown.length} more`, "Need attention")}{/if}
    {#if running}{@render rest("fine", lamp.ok, bad.length ? `${running} more` : `${running} ${running === 1 ? "database" : "databases"}`, "Fine")}{/if}
    {#if other}{@render rest("other", lamp.off, String(other), "Stopped or changing")}{/if}
  </ul>
</section>
