<script lang="ts">
  // On the dashboard: a card beside Load balancer and Backups, with a line
  // for each database that needs someone and one for the rest
  import { DATABASES, lamp, tone, usable } from "./data";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  let bad = DATABASES.filter((d) => usable(d) && d.problems.length);
  let fine = DATABASES.filter((d) => usable(d) && !d.problems.length);
  let first = $derived((name: string) => bad.find((d) => d.name === name)!.problems[0].title);
</script>

<PageHeader title="Dashboard">Only the new card. It has a line for each database with a problem, up to four, then one for all others.</PageHeader>
<div class="max-w-md">
  <section aria-labelledby="databases-card" data-testid="dashboard-card">
    <div class="flex items-baseline justify-between gap-4 mb-3">
      <h2 id="databases-card" class="section-title">Databases</h2>
      <a href="#/databases" class="text-[13px] text-link hover:underline underline-offset-2">Databases</a>
    </div>
    <ul class="riveted px-4 sm:px-5 py-1 text-sm [&>li]:border-b [&>li:last-child]:border-0">
      {#each bad as d (d.name)}
        <li>
          <a href="#/databases/{d.name}" class="group block py-2.5">
            <span class="flex items-baseline justify-between gap-3">
              <span class="inline-flex items-center gap-2.5 font-medium group-hover:text-brass whitespace-nowrap"><span class="light {lamp[d.level]} !w-2 !h-2"></span>{d.name}</span>
              <span class="{tone[d.level]} text-right">{d.state}</span>
            </span>
            <span class="block ml-[1.125rem] mt-0.5 text-[12px] text-muted-foreground">{first(d.name)}</span>
          </a>
        </li>
      {/each}
      <li>
        <a href="#/databases" class="group flex items-baseline justify-between gap-3 py-2.5">
          <span class="inline-flex items-center gap-2.5 text-muted-foreground group-hover:text-foreground"><span class="light light-live !w-2 !h-2"></span>{fine.length} more</span>
          <span class="font-medium">Fine</span>
        </a>
      </li>
    </ul>
  </section>
</div>
