<script lang="ts">
  // What needs someone, a line each with the button that goes there. The
  // dashboard's "Needs attention" and "Alerts" look like this, each with
  // markup of its own: all three can be this one.
  import Button from "$lib/components/ui/Button.svelte";
  import { lamp, tone } from "$lib/components/ui/state";
  import type { Item } from "../security";
  let { items }: { items: Item[] } = $props();
</script>

<ul class="riveted px-4 sm:px-6 py-1.5 text-sm">
  {#each items as i (i.id)}
    <li class="border-b last:border-0 grid grid-cols-[auto_minmax(0,1fr)] sm:grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-x-3.5 gap-y-2 py-3" data-item={i.id}>
      <span class="flex h-6 items-center"><span class="light {lamp[i.level]}"></span></span>
      <div class="min-w-0 [overflow-wrap:anywhere]">
        <p>{#if i.subject}<span class="engraved text-[15px] mr-1.5">{i.subject}</span>{/if}<span class="font-medium {tone[i.level]}">{i.title}</span></p>
        {#if i.detail}<p class="text-[13px] text-muted-foreground mt-0.5">{i.detail}</p>{/if}
        {#if i.on}<p class="text-[13px] mt-0.5 flex flex-wrap gap-x-3">{#each i.on as o (o.href)}<a href={o.href} class="text-link hover:underline">{o.label}</a>{/each}</p>{/if}
      </div>
      <Button size="sm" variant="outline" class="col-start-2 sm:col-start-auto justify-self-start" href={i.action.href}>{i.action.label}</Button>
    </li>
  {/each}
</ul>
