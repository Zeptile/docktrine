<script lang="ts">
  // A cell of ui/Table.svelte: col is its column's id. A row's details,
  // across every column, have none.
  import { getContext } from "svelte";
  import { cn } from "$lib/utils/cn";
  import type { HTMLTdAttributes } from "svelte/elements";
  import type { Snippet } from "svelte";
  import { TABLE, type Column } from "./table";

  interface Props extends HTMLTdAttributes {
    col?: string;
    class?: string;
    children?: Snippet;
  }
  let { col, class: className, children, ...props }: Props = $props();

  const columns = getContext<() => Column[]>(TABLE);
  let c = $derived(columns().find((x) => x.id === col));
  let title = $derived(!!c && (columns().find((x) => x.title) ?? columns()[0]) === c);
  let kind = $derived(!c ? "details" : title ? "title" : (c.card ?? (c.quiet ? "plain" : "line")));
</script>

<td
  class={cn(c?.align === "right" && "text-right tabular-nums", className)}
  class:wide={c?.wide}
  data-card={kind}
  data-label={kind === "line" ? c?.label : undefined}
  colspan={c ? undefined : columns().length}
  {...props}>{@render children?.()}</td>

<style>
  td {
    padding: 0.625rem 0.75rem;
    vertical-align: middle;
  }
  td:first-child {
    padding-left: 1rem;
  }
  /* A row's buttons, in a div of their own */
  td :global(.row-actions) {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 0.25rem;
    margin-block: -0.25rem;
  }

  @container table (min-width: 44rem) and (max-width: 55.99rem) {
    .wide {
      display: none;
    }
  }
  /* On a card. The label is a float in the cell's padding: positioned, it
     would lie over a link that covers the row */
  @container table (max-width: 43.99rem) {
    td,
    td:first-child {
      display: flow-root;
      grid-column: 1 / -1;
      padding: 0;
      max-width: none;
      min-width: 0;
      text-align: left;
      white-space: normal;
      overflow-wrap: anywhere;
    }
    td:empty,
    td[data-card="hide"] {
      display: none;
    }
    td[data-card="title"] {
      grid-column: 1;
      grid-row: 1;
      font-size: 14px;
    }
    td[data-card="corner"] {
      grid-column: 2;
      grid-row: 1;
      text-align: right;
    }
    td[data-card="plain"] :global(.row-actions) {
      justify-content: flex-start;
      flex-wrap: wrap;
      margin: 0.25rem 0 0;
    }
    td[data-card="line"] {
      padding-left: 7.5rem;
    }
    td[data-card="line"]::before {
      content: attr(data-label);
      float: left;
      width: 7rem;
      margin-left: -7.5rem;
      margin-right: 0.5rem;
      color: rgb(var(--muted-foreground));
      font-family: theme("fontFamily.sans");
      font-weight: 400;
    }
  }
</style>
