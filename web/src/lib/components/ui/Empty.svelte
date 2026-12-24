<script lang="ts">
  // Nothing to show. With a title it's a plate, for a page or tab that has
  // nothing yet: what would be here, and how to get it. Without one it's a
  // line, for a list inside a page or one that filters emptied.
  import { cn } from "$lib/utils/cn";
  import type { Users } from "lucide-svelte";
  import type { HTMLAttributes } from "svelte/elements";
  import type { Snippet } from "svelte";

  interface Props extends HTMLAttributes<HTMLElement> {
    title?: string;
    icon?: typeof Users;
    // A button or link that gets the first one
    action?: Snippet;
    class?: string;
    children?: Snippet;
  }
  let { title, icon: Icon, action, class: className, children, ...props }: Props = $props();
</script>

{#if title}
  <div class={cn("riveted px-6 py-10 text-center", className)} {...props}>
    {#if Icon}<Icon class="size-8 mx-auto text-muted-foreground mb-3" aria-hidden="true" />{/if}
    <p class="font-semibold">{title}</p>
    {#if children}<p class="text-sm text-muted-foreground mt-1 max-w-lg mx-auto text-balance">{@render children()}</p>{/if}
    {#if action}<div class="mt-5 flex flex-wrap justify-center gap-2">{@render action()}</div>{/if}
  </div>
{:else}
  <p class={cn("text-sm text-muted-foreground", className)} {...props}>{@render children?.()}</p>
{/if}
