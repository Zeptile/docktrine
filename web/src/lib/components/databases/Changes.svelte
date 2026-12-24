<script lang="ts">
  // What was done to a database, by whom, with its log in a drawer
  import type { DatabaseDetails } from "$lib/api";
  import { opState, what } from "$lib/databases";
  import { duration, timeAgo } from "$lib/format";
  import Alert from "../ui/Alert.svelte";
  import Cell from "../ui/Cell.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Section from "../ui/Section.svelte";
  import State from "../ui/State.svelte";
  import Table from "../ui/Table.svelte";

  let { db, base, item }: { db: DatabaseDetails; base: string; item?: string } = $props();
  let op = $derived(db.operations.find((o) => `op-${o.id}` === item));
  const at = (iso: string) => new Date(iso).toLocaleString(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
</script>

<div>
  <Section title="Changes">
    <Table columns={[{ id: "what", label: "What" }, { id: "state", label: "State", card: "corner" }, { id: "by", label: "By" }, { id: "took", label: "Took", align: "right", card: "hide" }, { id: "at", label: "When", align: "right" }]} data-testid="changes">
      {#each db.operations as o (o.id)}
        {@const s = opState(o)}
        <tr class="group relative">
          <Cell col="what"><a href="{base}/overview/op-{o.id}" class="font-medium group-hover:text-link after:absolute after:inset-0">{what(o)}</a></Cell>
          <Cell col="state"><State level={s.level} text={s.text} /></Cell>
          <Cell col="by" class="text-muted-foreground">{o.created_by}</Cell>
          <Cell col="took" class="text-muted-foreground whitespace-nowrap">{duration(o.created_at, o.finished_at)}</Cell>
          <Cell col="at" class="text-muted-foreground whitespace-nowrap">{timeAgo(o.created_at)}</Cell>
        </tr>
      {/each}
    </Table>
    {#if db.operations.length === 10}<p class="hint">The last 10. Older ones are in the audit log.</p>{/if}
  </Section>
  <Drawer open={!!op} title={op ? what(op) : ""} subtitle={op ? `${db.name}, ${at(op.created_at)}${op.created_by ? `, by ${op.created_by}` : ""}` : ""} onclose={() => (location.hash = base)}>
    {#if op}
      {@const s = opState(op)}
      <div class="space-y-5">
        <p class="text-sm"><State level={s.level} text={s.text} /> <span class="text-muted-foreground tabular-nums">· {duration(op.created_at, op.finished_at)}{op.finished_at ? "" : " so far"}</span></p>
        {#if op.message}<Alert>{op.message}</Alert>{/if}
        <pre class="terminal rounded-lg p-5 overflow-auto whitespace-pre-wrap [overflow-wrap:anywhere]" data-testid="op-log">{op.log || "Nothing yet."}</pre>
        <p class="hint">Times are in UTC.</p>
      </div>
    {/if}
  </Drawer>
</div>
