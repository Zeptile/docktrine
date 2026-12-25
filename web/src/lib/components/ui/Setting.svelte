<script lang="ts">
  // One setting on a plate: what it is now, what that means, and a small
  // button that changes it, in a drawer or a dialog.
  import { cn } from "$lib/utils/cn";
  import type { HTMLAttributes } from "svelte/elements";
  import type { Snippet } from "svelte";

  interface Props extends Omit<HTMLAttributes<HTMLElement>, "title"> {
    title: string;
    // Beside the title, such as the mode it's in
    badge?: Snippet;
    action?: Snippet;
    class?: string;
    children?: Snippet;
  }
  let { title, badge, action, class: className, children, ...props }: Props = $props();
  const id = $props.id();
</script>

<section class={cn("riveted px-4 sm:px-6 py-4 flex flex-wrap items-center gap-x-5 gap-y-3", className)} aria-labelledby={id} {...props}>
  <div class="min-w-0 grow basis-64">
    <h2 class="text-sm font-semibold flex flex-wrap items-center gap-2.5" {id}>{title} {@render badge?.()}</h2>
    {#if children}<div class="text-[13px] text-muted-foreground mt-1 space-y-1 [overflow-wrap:anywhere]">{@render children()}</div>{/if}
  </div>
  {@render action?.()}
</section>
