<script lang="ts">
  // An app's SQLite files: how far the copy is, going back to a moment,
  // moving to another node, and what happens when its node is lost
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import Lines from "$lib/components/ui/Lines.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { moment, names } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { ArrowRightLeft, History } from "lucide-svelte";
  import type { AppData } from "../model";
  import { appHref, appOf, go, may, now, newestAway, run, s, streamState, worst } from "../store.svelte";
  import Moment from "../ui/Moment.svelte";
  import KeptTable from "./KeptTable.svelte";

  let { a, item }: { a: AppData; item?: string } = $props();
  let here = $derived(appHref(a, "sqlite"));
  const close = () => go(here);
  let q = $derived(a.sqlite);
  let w = $derived(q && worst(a));
  let op = $derived(s.ops[`app-${appOf(a)}`]);
  let kept = $derived(s.i.kept.filter((k) => appOf(k) === appOf(a)));
  let others = $derived(s.i.nodes.filter((n) => n !== a.node && !s.i.away.includes(n)));
  let newest = $derived(w?.sent_at ?? now());

  const field = (iso: string) => new Date(new Date(iso).getTime() - new Date(iso).getTimezoneOffset() * 60_000).toISOString().slice(0, 19);
  let when = $state("");
  let good = $state(true);
  let into = $state<"copy" | "place">("copy");
  let file = $state("");
  let to = $state("");
  let lost = $state<"wait" | "move">("wait");
  let filled = "";
  $effect(() => {
    if (item === filled || !q) return;
    filled = item ?? "";
    [when, into, file, to, lost] = [field(newest), "copy", q.files[0].path, others[0] ?? "", q.when_lost];
  });
  const keep = (why: "moved" | "restored" | "lost", node: string, pending = false) => s.i.kept.unshift({ app: a.app, env: a.env, node, why, state: pending ? "pending" : "kept", cut_at: now(), until: new Date(Date.now() + 7 * 86_400_000).toISOString(), bytes: q!.files[0].bytes });

  function restore() {
    const at = when;
    close();
    if (into === "copy") run(`app-${appOf(a)}`, `Restoring ${file} beside the app`, ["Restore", "Check the file"], () => toast(`The copy from ${moment(at)} is downloaded`), `${a.app} isn't touched.`);
    else run(`app-${appOf(a)}`, `Going back to ${moment(at)}`, ["Restore beside it", "Check the file", "Stop the app", "Put it in place", "Start it"], () => { keep("restored", a.node); toast(`${appOf(a)} is back at ${moment(at)}`); });
  }
  function move() {
    const node = to, from = a.node, rescue = a.away;
    close();
    run(`app-${appOf(a)}`, `Moving ${appOf(a)} to ${node}`, rescue ? [`End the access of ${from}`, "Restore", "Start it", "Switch traffic"] : ["Check", "Stop and send the rest", "Restore and compare", "Start it", "Switch traffic"], () => {
      keep(rescue ? "lost" : "moved", from, rescue);
      Object.assign(a, { node, away: false });
      q!.lost = undefined;
      for (const f of q!.files) Object.assign(f, { state: "ok", sent_at: now(), waiting: undefined, message: undefined });
      toast(`${appOf(a)} runs on ${node}`);
    }, rescue ? undefined : `If anything fails before traffic switches, it goes back to ${from}.`);
  }
</script>

{#if !q || !w}
  <Empty title="{a.app} names no SQLite file">If it has one, name it in docktrine.yaml. Every change is then sent to another place within seconds, and the app can move to another node.</Empty>
  <div class="mt-6 max-w-2xl"><Lines label="docktrine.yaml" text={"sqlite:\n  files: [/data/app.db]"} /></div>
{:else}
  {@const state = streamState(w.state)}
  <div class="space-y-8">
    {#if q.lost && !op}
      <Alert><strong>{q.lost.state === "held" ? "It can't move by itself." : `${a.node} doesn't answer.`}</strong> {q.lost.text} At most what it wrote after {moment(newest)} is missing then.
        {#if may()}<div class="mt-2.5"><Button size="sm" variant="outline" href="{here}/move">Move it now</Button></div>{/if}</Alert>
    {:else if w.state !== "ok" && !op}<Alert kind={state.level === "bad" ? "error" : "warning"}><strong>{w.path} {state.level === "bad" ? "isn't being copied fast enough" : "is behind"}.</strong> {w.message}. {bytes(w.waiting)} wait on the node.</Alert>{/if}
    <Facts>
      <Fact label="State"><p class="font-medium"><State level={q.lost ? "bad" : state.level} text={q.lost ? "node is lost" : state.text} /></p></Fact>
      <Fact label="Last change sent"><p>{timeAgo(newest)}</p></Fact>
      <Fact label="Can go back to"><p>{moment(q.from)}</p><p class="text-[12px] text-muted-foreground">any moment since, for {q.keep_days} days</p></Fact>
      <Fact label="Kept in"><p><a href="#/storage/destinations/{q.destination}" class="text-link hover:underline [overflow-wrap:anywhere]">{q.destination}</a></p></Fact>
    </Facts>
    <Section title="Files">
      {#snippet actions()}{#if may()}<Button size="sm" variant="outline" disabled={!!op} href={op ? undefined : `${here}/restore`}><History /> Restore</Button>{#if others.length}<Button size="sm" variant="outline" disabled={!!op} href={op ? undefined : `${here}/move`}><ArrowRightLeft /> Move to another node</Button>{/if}{/if}{/snippet}
      <Table columns={[{ id: "path", label: "File" }, { id: "state", label: "State", card: "corner" }, { id: "sent", label: "Last change sent" }, { id: "size", label: "Size", align: "right" }]} data-testid="files">
        {#each q.files as f (f.path)}
          <tr><Cell col="path" class="font-mono text-[12px] [overflow-wrap:anywhere]">{f.path}</Cell><Cell col="state"><State level={streamState(f.state).level} text={streamState(f.state).text} /></Cell><Cell col="sent" class="text-muted-foreground">{timeAgo(f.sent_at)}{f.waiting ? `, ${bytes(f.waiting)} waiting` : ""}</Cell><Cell col="size" class="whitespace-nowrap">{bytes(f.bytes)}</Cell></tr>
        {/each}
      </Table>
      {#if q.uncovered}
        <Alert kind="warning" class="mt-3"><strong>{names(q.uncovered.paths)} {q.uncovered.paths.length === 1 ? "isn't" : "aren't"} part of this.</strong> Those {bytes(q.uncovered.bytes)} are only in backups, the newest off {a.node} from {timeAgo(newestAway(a)?.at) || "never"}. After a loss, the app's database is newer than its files.
          {#if may()}<div class="mt-2.5 flex flex-wrap gap-2"><Button size="sm" variant="outline" href="{appHref(a, 'backups')}/places">Back up more often</Button>{#if s.i.buckets.length}<Button size="sm" variant="outline" href="#/storage/buckets/new">Use a bucket for them</Button>{/if}</div>{/if}</Alert>
      {/if}
    </Section>
    <Setting title="If {a.node} is lost">
      {#snippet badge()}<span class="font-normal text-[13px]">{q.when_lost === "move" ? "it moves by itself" : "it waits for you"}</span>{/snippet}
      <p>{q.when_lost === "move" ? "After 8 minutes of silence it starts on another node, without its last seconds of writes." : "You get an alert, and decide whether to move it or wait for the node."}</p>
      {#snippet action()}{#if may()}<Button size="sm" variant="outline" href="{here}/lost">Change</Button>{/if}{/snippet}
    </Setting>
    {#if kept.length}<Section title="Left behind">{#snippet lead()}Its data from before a move or a restore.{/snippet}<KeptTable {kept} /></Section>{/if}
  </div>

  <Drawer open={may() && item === "restore"} title="Restore {appOf(a)}" subtitle="To how it was at a moment" onclose={close}>
    <form id="sqlite-restore" class="space-y-6" onsubmit={(e) => { e.preventDefault(); restore(); }}>
      {#if q.files.length > 1}<div><label class="label" for="s-file">File</label><select id="s-file" class="input font-mono" bind:value={file}>{#each q.files as f}<option>{f.path}</option>{/each}</select></div>{/if}
      <Moment from={q.from} to={newest} bind:value={when} bind:ok={good} hint="What was written after it isn't in the result." />
      <Choice legend="Into" bind:value={into} options={[
        { id: "copy", label: "A copy to look at", text: `You download it. ${a.app} goes on and nothing changes.` },
        { id: "place", label: `${a.app} itself`, text: "It stops for a moment and starts with the restored file. What it has now is kept for 7 days.", disabled: a.away },
      ]} />
      {#if into === "place"}<Section title="What happens" level={3}><Steps steps={[{ text: "The file is restored beside the one in use, and checked" }, { text: `${a.app} stops`, note: "Visitors see a page that says it's back soon." }, { text: "The restored file takes its place", note: "Other files in the volume stay as they are." }, { text: `${a.app} starts` }]} /></Section>{/if}
    </form>
    {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button type="submit" form="sqlite-restore" disabled={!good} variant={into === "place" ? "destructive" : "default"}>{into === "place" ? `Replace the data of ${a.app}` : "Restore and download"}</Button>{/snippet}
  </Drawer>

  <Drawer open={may() && item === "move"} title="Move {appOf(a)}" subtitle="From {a.node}" onclose={close}>
    <form id="move-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); move(); }}>
      <div><label class="label" for="m-to">To</label><select id="m-to" class="input" bind:value={to}>{#each others as n}<option>{n}</option>{/each}</select></div>
      {#if a.away}<Alert kind="warning"><strong>What {a.app} wrote after {moment(newest)} isn't in the copy.</strong> If {a.node} comes back, that is kept for you to look at, but isn't put together with the rest.</Alert>{/if}
      <Section title="What happens" level={3}><Steps steps={a.away ? [
        { text: `${a.node} may not write to the copy any more`, note: "From here on it can't be called off." }, { text: `The newest version is restored on ${to}` }, { text: `${a.app} starts there, and gets the traffic` }, { text: `If ${a.node} returns, its ${a.app} is stopped first` },
      ] : [
        { text: `${a.app} stops`, note: "Visitors see a page that says it's moving. About a minute for this size." }, { text: "The last changes are sent" }, { text: `It's restored on ${to}, and has to be the same byte for byte` }, { text: `${a.app} starts there, and gets the traffic`, note: `If anything fails before, it starts on ${a.node} again.` }, { text: `The data on ${a.node} is kept for 7 days` },
      ]} /></Section>
      <Section title="Checks" level={3}><Checks checks={[{ status: "ok", title: `${to} answers` }, { status: "ok", title: `${to} has room for the data twice` }, { status: "ok", title: `${to} can run the image` }, ...(w.waiting ? [{ status: "warning" as const, title: `${bytes(w.waiting)} have to be sent first`, detail: `${a.app} is stopped for that long.` }] : [])]} /></Section>
    </form>
    {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button type="submit" form="move-form">Move to {to}</Button>{/snippet}
  </Drawer>

  <Drawer open={may() && item === "lost"} title="If {a.node} is lost" subtitle={appOf(a)} onclose={close}>
    <form id="lost-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); q!.when_lost = lost; toast(lost === "move" ? `${a.app} moves by itself` : `${a.app} waits for you`); close(); }}>
      <Choice legend="Then" bind:value={lost} options={[
        { id: "wait", label: "Wait for me", text: "You get an alert. Moving it is one button." },
        { id: "move", label: "Move by itself", text: "After 8 minutes of silence it starts on another node. Its last seconds of writes are missing there." },
      ]} />
      {#if lost === "move"}
        <Alert kind="warning"><strong>If {a.app} crashes while the gateway is away, it stays stopped until the gateway is back.</strong> Only the gateway may start it, or it could run twice.</Alert>
        {#if q.uncovered}<Alert kind="warning">{names(q.uncovered.paths)} come from the newest backup, up to a day old.</Alert>{/if}
      {/if}
      <Section title="To keep it" level={3}>{#snippet lead()}The next deploy goes by docktrine.yaml, so change it there too.{/snippet}<Lines text={`sqlite:\n  files: [${q.files.map((f) => f.path).join(", ")}]\n  when_lost: ${lost}`} /></Section>
    </form>
    {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button type="submit" form="lost-form" disabled={lost === q.when_lost}>Save</Button>{/snippet}
  </Drawer>
{/if}
