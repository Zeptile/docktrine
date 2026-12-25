<script lang="ts">
  // Managed databases (docs/roadmap/managed-databases.md#screens): the list,
  // the form that creates one, and one with its tabs.
  import Create from "./databases/Create.svelte";
  import Detail from "./databases/Detail.svelte";
  import List from "./databases/List.svelte";

  let { name, tab, item }: { name?: string; tab?: string; item?: string } = $props();
</script>

{#if name === "new"}
  {#key tab}<Create like={tab} />{/key}
{:else if name}
  {#key name}<Detail {name} {tab} {item} />{/key}
{:else}
  <List />
{/if}
