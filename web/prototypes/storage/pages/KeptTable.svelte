<script lang="ts">
  // What a move or a restore left on a node
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { confirmAction } from "$lib/confirm";
  import { moment } from "$lib/databases";
  import { bytes, timeUntil } from "$lib/format";
  import { toast } from "$lib/toast";
  import type { Kept } from "../model";
  import { appHref, appOf, may, s } from "../store.svelte";
  // apps: the list of all of them, which names each one's app
  let { kept, apps = false }: { kept: Kept[]; apps?: boolean } = $props();
  const WHY = { moved: "moved away", lost: "its node was lost", restored: "restored" };
  async function remove(k: Kept) {
    if (await confirmAction({ title: `Delete what ${k.app} left on ${k.node}?`, message: k.after ? `${bytes(k.after)} in it is nowhere else. This can't be undone.` : "All of it is in the app's copy too.", confirmLabel: "Delete it", danger: true })) s.i.kept = s.i.kept.filter((x) => x !== k);
  }
</script>

<Table columns={[{ id: "app", label: apps ? "App" : "Where" }, { id: "state", label: "State", card: "corner" }, { id: "why", label: "Why" }, { id: "after", label: "Only there" }, { id: "until", label: "Kept for", wide: true }, { id: "do", label: "Actions", quiet: true }]} data-testid="kept-data">
  {#each kept as k (appOf(k) + k.node + k.cut_at)}
    <tr>
      <Cell col="app">{#if apps}<a href={appHref(k, "sqlite")} class="font-medium hover:text-link [overflow-wrap:anywhere]">{appOf(k)}</a><span class="block text-[12px] font-normal text-muted-foreground [overflow-wrap:anywhere]">on {k.node}</span>{:else}<span class="font-medium">{k.node}</span>{/if}</Cell>
      <Cell col="state"><State level={k.state === "pending" ? "bad" : "off"} text={k.state === "pending" ? "may still run" : "stopped"} /></Cell>
      <Cell col="why">{WHY[k.why]}<span class="block text-[12px] text-muted-foreground">{moment(k.cut_at)}</span></Cell>
      <Cell col="after" class={k.after ? "text-warning" : "text-muted-foreground"}>{k.state === "pending" ? "not known yet" : k.after ? `${bytes(k.after)} written after that` : "nothing"}</Cell>
      <Cell col="until" class="whitespace-nowrap text-muted-foreground">{k.until ? timeUntil(k.until) : ""}</Cell>
      <Cell col="do">{#if may() && k.state === "kept"}<div class="row-actions"><Button size="sm" variant="ghost" onclick={() => toast(`Downloading the file from ${k.node}`)}>Download</Button><Button size="sm" variant="ghost" onclick={() => remove(k)}>Delete</Button></div>{/if}</Cell>
    </tr>
  {/each}
</Table>
