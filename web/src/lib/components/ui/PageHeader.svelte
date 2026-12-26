<script lang="ts">
  // The top of a page: its name, a sentence on what it's for, and what one
  // can do here. A page under another one (a route, a node) has a way back
  // and may have a light before its name.
  import { cn } from "$lib/utils/cn";
  import type { Snippet } from "svelte";
  import { ArrowLeft } from "lucide-svelte";

  interface Props {
    title: string;
    back?: { href: string; label: string };
    light?: Snippet;
    // Buttons, the main one last
    actions?: Snippet;
    class?: string;
    // The sentence under the name
    children?: Snippet;
  }
  let { title, back, light, actions, class: className, children }: Props = $props();
</script>

<header class={cn("mb-6", className)}>
  {#if back}
    <a href={back.href} class="mb-3 inline-flex items-center gap-1.5 text-sm text-muted-foreground hover:text-foreground"><ArrowLeft class="size-4" /> {back.label}</a>
  {/if}
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div class="min-w-0 grow basis-80">
      <h1 class="page-title flex items-start gap-3">
        {#if light}<span class="flex h-[1lh] shrink-0 items-center empty:hidden">{@render light()}</span>{/if}
        <span class="min-w-0 [overflow-wrap:anywhere]">{title}</span>
      </h1>
      {#if children}<p class="text-muted-foreground mt-1.5 max-w-3xl">{@render children()}</p>{/if}
    </div>
    {#if actions}<div class="flex flex-wrap gap-2">{@render actions()}</div>{/if}
  </div>
</header>
