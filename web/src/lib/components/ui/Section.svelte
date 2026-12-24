<script lang="ts">
  // A titled part of a page (level 2) or of a drawer (level 3). Space them
  // from outside: space-y-8 around several.
  import type { HTMLAttributes } from "svelte/elements";
  import type { Snippet } from "svelte";

  interface Props extends Omit<HTMLAttributes<HTMLElement>, "title"> {
    title: string;
    level?: 2 | 3;
    // A sentence or two under the title
    lead?: Snippet;
    // Small buttons beside the title
    actions?: Snippet;
    children?: Snippet;
  }
  let { title, level = 2, lead, actions, children, ...props }: Props = $props();
  const id = $props.id();
</script>

<section aria-labelledby={id} {...props}>
  <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 {lead ? 'mb-1' : 'mb-3'}">
    <svelte:element this={`h${level}`} {id} class="section-title min-w-0 break-words">{title}</svelte:element>
    {#if actions}<div class="flex flex-wrap items-center gap-2">{@render actions()}</div>{/if}
  </div>
  {#if lead}<p class="text-sm text-muted-foreground mb-3 max-w-3xl">{@render lead()}</p>{/if}
  {@render children?.()}
</section>
