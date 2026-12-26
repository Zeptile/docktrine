<script lang="ts">
  // What needs someone, a line each, with the button that goes there
  import type { Snippet } from "svelte";
  import Button from "./Button.svelte";
  import { lamp, tone, type Item } from "./state";
  // more: after an item's detail
  let { items, more }: { items: Item[]; more?: Snippet<[Item]> } = $props();
</script>

<ol class="riveted px-4 sm:px-6 py-1.5 text-sm">
  {#each items as i (i.id)}
    <li class="border-b last:border-0 grid grid-cols-[auto_minmax(0,1fr)] sm:grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-x-3.5 gap-y-2 py-3" data-item={i.id}>
      <span class="flex h-6 items-center"><span class="light {lamp[i.level]}"></span></span>
      <div class="min-w-0 [overflow-wrap:anywhere]">
        <p>
          {#if i.subject}<svelte:element this={i.href ? "a" : "span"} href={i.href} class="engraved text-[15px] mr-1.5 {i.href ? 'hover:text-brass' : ''}">{i.subject}</svelte:element>{/if}<span class="font-medium {tone[i.level]}">{i.title}</span>
        </p>
        {#if i.detail}<p class="text-[13px] text-muted-foreground mt-0.5">{i.detail}</p>{/if}
        {#if i.on}<p class="text-[13px] mt-0.5 flex flex-wrap gap-x-3">{#each i.on as o (o.href)}<a href={o.href} class="text-link hover:underline">{o.label}</a>{/each}</p>{/if}
        {@render more?.(i)}
      </div>
      {#if i.note || i.action}
        <div class="col-start-2 sm:col-start-auto flex flex-wrap items-center gap-x-3 gap-y-1.5">
          {#if i.note}<span class="text-[12px] text-muted-foreground whitespace-nowrap">{i.note}</span>{/if}
          {#if i.action}{@const Icon = i.action.icon}<Button size="sm" variant="outline" href={i.action.href}>{#if Icon}<Icon />{/if}{i.action.label}</Button>{/if}
        </div>
      {/if}
    </li>
  {/each}
</ol>
