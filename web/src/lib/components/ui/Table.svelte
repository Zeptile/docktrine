<script lang="ts">
  // A table that becomes cards where it has no room, such as on phones: a
  // card per row, titled by its first cell, with a line for each other one.
  // It measures its own width, not the window's, so it also works beside a
  // list or in a drawer.
  //
  //   <Table columns={[{ id: "name", label: "Name" }, { id: "size", label: "Size", align: "right" }]}>
  //     {#each rows as r (r.id)}
  //       <tr><Cell col="name">{r.name}</Cell><Cell col="size">{bytes(r.size)}</Cell></tr>
  //     {/each}
  //   </Table>
  import { setContext } from "svelte";
  import { cn } from "$lib/utils/cn";
  import type { HTMLTableAttributes } from "svelte/elements";
  import type { Snippet } from "svelte";
  import { TABLE, type Column } from "./table";

  interface Props extends HTMLTableAttributes {
    columns: Column[];
    // Without the riveted plate, inside a panel that has one
    bare?: boolean;
    class?: string;
    // The rows
    children: Snippet;
  }
  let { columns, bare = false, class: className, children, ...props }: Props = $props();

  setContext(TABLE, () => columns);
  let kept = $derived(columns.some((c) => c.head));
</script>

<div class={cn("frame relative overflow-x-auto", !bare && "riveted")}>
  <table class={cn("w-full text-[13px]", className)} {...props}>
    <thead class:kept>
      <tr>
        {#each columns as c (c.id)}
          <th scope="col" class={cn("smallcaps", c.align === "right" ? "text-right" : "text-left", c.class)} class:wide={c.wide} class:keep={c.head}>
            {#if c.head}{@render c.head()}{:else if c.quiet}<span class="sr-only">{c.label}</span>{:else}{c.label}{/if}
          </th>
        {/each}
      </tr>
    </thead>
    <tbody>{@render children()}</tbody>
  </table>
</div>

<style>
  .frame {
    container: table / inline-size;
  }
  th {
    padding: 0.625rem 0.75rem;
  }
  th:first-child {
    padding-left: 1rem;
  }
  .frame :global(tr) {
    border-bottom: 1px solid rgb(var(--border));
  }
  .frame tbody > :global(tr:last-child) {
    border-bottom: 0;
  }
  .frame tbody > :global(tr:hover) {
    background: rgb(var(--muted) / 0.4);
  }

  .frame :global(.cards-only) {
    display: none;
  }

  @container table (min-width: 44rem) and (max-width: 55.99rem) {
    .wide {
      display: none;
    }
  }
  /* Cards. The same width is in Cell.svelte */
  @container table (max-width: 43.99rem) {
    table,
    tbody {
      display: block;
    }
    .frame :global(.cards-only) {
      display: inline;
    }
    thead {
      display: none;
    }
    thead.kept,
    thead.kept tr {
      display: block;
    }
    thead.kept th {
      display: none;
    }
    thead.kept th.keep {
      display: block;
      width: auto;
      padding: 0.625rem 1rem;
      text-align: right;
    }
    .frame tbody > :global(tr) {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      gap: 0.25rem 0.75rem;
      padding: 0.75rem 1rem;
    }
  }
</style>
