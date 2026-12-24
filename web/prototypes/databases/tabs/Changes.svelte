<script lang="ts">
  // Everything done to a database, by whom, with its log in a drawer
  import Alert from "$lib/components/ui/Alert.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { timeAgo } from "$lib/format";
  import { at, type Db } from "../data";
  import State from "$lib/components/ui/State.svelte";

  let { db, base, item }: { db: Db; base: string; item?: string } = $props();
  let op = $derived(db.ops.find((o) => `op-${o.id}` === item));
</script>

<div>
  <Section title="Changes">
    <Table columns={[{ id: "what", label: "What" }, { id: "state", label: "State", card: "corner" }, { id: "by", label: "By" }, { id: "took", label: "Took", align: "right", card: "hide" }, { id: "at", label: "When", align: "right" }]} data-testid="changes">
      {#each db.ops as o (o.id)}
        <tr class="group relative">
          <Cell col="what"><a href="{base}/overview/op-{o.id}" class="font-medium group-hover:text-link after:absolute after:inset-0">{o.what}</a></Cell>
          <Cell col="state"><State level={o.level} text={o.state} /></Cell>
          <Cell col="by" class="text-muted-foreground">{o.by}</Cell>
          <Cell col="took" class="text-muted-foreground whitespace-nowrap">{o.took}</Cell>
          <Cell col="at" class="text-muted-foreground whitespace-nowrap">{timeAgo(o.at)}</Cell>
        </tr>
      {/each}
    </Table>
  </Section>
  <Drawer open={!!op} title={op?.what ?? ""} subtitle={op ? `${db.name}, ${at(op.at)}, by ${op.by}` : ""} onclose={() => (location.hash = base)}>
    {#if op}
      <div class="space-y-5">
        <p class="text-sm"><State level={op.level} text={op.state} /> <span class="text-muted-foreground">· {op.took}</span></p>
        {#if op.message}<Alert kind={op.level === "bad" ? "error" : "warning"}>{op.message}</Alert>{/if}
        <pre class="terminal rounded-lg p-5 overflow-auto whitespace-pre-wrap">{op.log}</pre>
      </div>
    {/if}
  </Drawer>
</div>
