<script lang="ts">
  // The plate of Readouts that sums a page up: four in a row, two on phones
  import { cn } from "$lib/utils/cn";
  import type { HTMLAttributes } from "svelte/elements";
  import type { Snippet } from "svelte";

  interface Props extends HTMLAttributes<HTMLDivElement> {
    class?: string;
    children: Snippet;
  }
  let { class: className, children, ...props }: Props = $props();
</script>

<div class={cn("riveted px-3 sm:px-4 py-2 grid grid-cols-2 sm:grid-cols-4 sm:divide-x", className)} {...props}>{@render children()}</div>
