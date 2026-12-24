<script lang="ts">
  // The rules a route has turned off. There can be dozens, so they're
  // grouped, by rule or by path, in a box that scrolls.
  import type { FirewallExclusion } from "$lib/api";
  import Segments from "../ui/Segments.svelte";
  import SearchBox from "../ui/SearchBox.svelte";
  import { X } from "lucide-svelte";
  import { groupExclusions, matches } from "./util";

  let { list, routeId, onremove }: { list: FirewallExclusion[]; routeId: number; onremove?: (x: FirewallExclusion) => void } = $props();

  const MANY = 8;
  let by = $state<"rule" | "path">("rule");
  let q = $state("");
  let found = $derived(list.filter((x) => matches(q, String(x.rule), x.path ?? "whole route")));
  let groups = $derived(groupExclusions(found, by));
  const events = (rule: number | string) => `#/firewall/events?route=${routeId}&rule=${rule}`;
</script>

<div class="mb-4" data-testid="exclusions">
  <div class="flex flex-wrap items-center gap-x-4 gap-y-2 mb-2">
    <h3 class="text-sm font-medium mr-auto">Rules turned off <span class="text-muted-foreground font-normal tabular-nums">{q.trim() ? `${found.length} of ${list.length}` : list.length}</span></h3>
    {#if list.length > MANY}
      <SearchBox bind:value={q} label="Search the rules turned off" placeholder="Rule or path" class="!basis-40 !grow-0" />
      <Segments bind:value={by} label="Group by" class="w-44" options={[{ id: "rule", label: "By rule" }, { id: "path", label: "By path" }]} />
    {/if}
  </div>
  <div class="riveted">
    <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
    <div class="max-h-72 overflow-y-auto overscroll-contain" tabindex={list.length > MANY ? 0 : undefined} role="region" aria-label="Rules turned off">
      {#each groups as g (`${by} ${g.key}`)}
        <div class="grid sm:grid-cols-[minmax(6rem,auto)_minmax(0,1fr)] {by === 'path' ? 'sm:!grid-cols-[minmax(0,2fr)_minmax(0,3fr)]' : ''} gap-x-4 gap-y-1.5 px-4 sm:px-5 py-2 border-b last:border-0 text-[13px]" data-testid="exclusion-group">
          <span class="font-mono pt-0.5 min-w-0 break-all">
            {#if by === "rule"}<a class="text-link hover:underline" href={events(g.key)} title="This rule's events">{g.key}</a>
            {:else if g.key}{g.key}{:else}<span class="font-sans">Whole route</span>{/if}
          </span>
          <ul class="flex flex-wrap gap-1.5 min-w-0">
            {#each g.items as x (`${x.rule} ${x.path ?? ""}`)}
              <li class="inline-flex items-stretch max-w-full rounded border bg-background text-[12px] font-mono" data-testid="exclusion">
                {#if by === "path"}<a class="px-2 py-0.5 text-link hover:underline" href={events(x.rule)} title="This rule's events">{x.rule}</a>
                {:else}<span class="px-2 py-0.5 truncate {x.path ? '' : 'font-sans'}" title={x.path ? `Off under ${x.path}` : "Off on the whole route"}>{x.path ?? "whole route"}</span>{/if}
                {#if onremove}
                  <button class="shrink-0 px-1.5 border-l grid place-items-center text-muted-foreground hover:text-foreground hover:bg-muted rounded-r focus-visible:ring-inset focus-visible:ring-offset-0" onclick={() => onremove(x)} aria-label="Turn rule {x.rule} back on {x.path ? `under ${x.path}` : 'on the whole route'}" title="Turn it back on"><X class="size-3" /></button>
                {/if}
              </li>
            {/each}
          </ul>
        </div>
      {:else}<p class="px-4 sm:px-5 py-3 text-sm text-muted-foreground">None matches.</p>{/each}
    </div>
  </div>
</div>
