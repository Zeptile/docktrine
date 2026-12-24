<script lang="ts">
  // What it can be restored to, where that's kept, and each snapshot
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { bytes } from "$lib/format";
  import { Archive, History, Plus } from "lucide-svelte";
  import { ago, at, DAY, primary, type Db, type Target } from "../data";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import DrawerButtons from "../parts/DrawerButtons.svelte";
  import RestoreRange from "../parts/RestoreRange.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";

  let { db, base, item, may }: { db: Db; base: string; item?: string; may: boolean } = $props();
  let here = $derived(`${base}/snapshots`);
  const close = () => (location.hash = here);
  let ranged = $derived(db.targets.filter((t) => t.from !== undefined));
  let oldest = $derived(Math.max(0, ...ranged.map((t) => t.from!)));
  let newest = $derived(Math.min(...ranged.map((t) => t.to!)));
  let target = $derived(db.targets.find((t) => t.id === item));

  // Restoring: from a snapshot's row, or any time
  const local = (iso: string) => { const d = new Date(iso); return new Date(d.getTime() - d.getTimezoneOffset() * 60_000).toISOString().slice(0, 19); };
  // A month of them is long: the last week and what was taken by hand first
  const FIRST = 8;
  let all = $state(false);
  let rows = $derived(all ? db.snapshots : db.snapshots.slice(0, FIRST));
  let picked = $derived(item?.startsWith("restore-") ? db.snapshots.find((s) => s.label === item.slice(8)) : undefined);
  let restoring = $derived(!!item?.startsWith("restore"));
  let when = $state("");
  $effect(() => { if (restoring) when = local(picked?.at ?? ago(95)); });
  let into = $state<"new" | "place">("new");
  let copy = $state("");
  let days = $derived(when ? (Date.now() - new Date(when).getTime()) / 86_400_000 : 0);
  // The newest and oldest that work, and the gaps where no place has it
  const has = (t: Target, d: number) => d <= t.from! && d >= t.to! && !(t.gaps ?? []).some(([a, b]) => d < a && d > b);
  let from = $derived(ranged.find((t) => has(t, days)));
  let bad = $derived(!when ? "Choose a time" : days < 0 ? "That time hasn't come yet" : !from ? (days > oldest ? `Too long ago: the oldest that works is ${at(ago(oldest * DAY))}` : `Nothing has that moment. The nearest that work are ${near(days)}`) : "");
  function near(d: number) {
    const gap = ranged.flatMap((t) => t.gaps ?? []).find(([a, b]) => d < a && d > b);
    return gap ? `${at(ago(gap[0] * DAY))} and ${at(ago(gap[1] * DAY))}` : at(ago(newest * DAY));
  }
</script>

<div class="space-y-8">
  <Section title="Can be restored to">
    {#snippet actions()}{#if may && ranged.length}<Button size="sm" variant="outline" href="{here}/restore"><History /> Restore</Button>{/if}{/snippet}
    {#if ranged.length}
      <div class="riveted px-4 sm:px-6 py-4">
        <p class="text-sm mb-4">Any moment from <strong class="font-semibold">{at(ago(oldest * DAY))}</strong> to <strong class="font-semibold">{newest < 0.005 ? "a minute ago" : at(ago(newest * DAY))}</strong>{#if ranged.some((t) => t.gaps?.length)}, except the hole in S3 from when it was down{/if}.</p>
        <RestoreRange {db} />
      </div>
    {:else}
      <Empty title="Nothing to restore yet" icon={Archive}>The first snapshot is taken tonight at 03:00. From then on you can go back to any minute. Take one now to start earlier.</Empty>
    {/if}
  </Section>

  <Section title="Kept in">
    <div class="space-y-3">
      {#each db.targets as t (t.id)}
        <Setting title={t.title}>
          {#snippet badge()}<span class="font-normal text-[13px]"><State level={t.level} text={t.state} /></span>{/snippet}
          <p><span class="font-mono break-all">{t.where}</span>, for {t.keep} days{#if t.used}, {bytes(t.used)}{/if}</p>
          <p>{t.detail}</p>
          {#snippet action()}{#if may}<Button size="sm" variant="outline" href="{here}/{t.id}">Change</Button>{/if}{/snippet}
        </Setting>
      {/each}
      {#if !db.targets.some((t) => t.id === "s3")}
        <Setting title="S3">
          {#snippet badge()}<span class="font-normal text-[13px]"><State level="off" text="not set up" /></span>{/snippet}
          <p>If {primary(db)?.node} is lost, its snapshots are lost with it. Any S3-compatible storage works; they're encrypted before they leave the node.</p>
          {#snippet action()}{#if may}<Button size="sm" variant="outline" href="{here}/s3"><Plus /> Add S3</Button>{/if}{/snippet}
        </Setting>
      {/if}
    </div>
  </Section>

  {#if db.snapshots.length}
    <Section title="Snapshots">
      <Table columns={[{ id: "at", label: "Taken" }, { id: "why", label: "Why", card: "plain" }, { id: "type", label: "Type", wide: true, card: "hide" }, { id: "in", label: "Kept in" }, { id: "size", label: "Size", align: "right", card: "corner" }, { id: "do", label: "Actions", quiet: true }]} data-testid="snapshots">
        {#each rows as s (s.label)}
          <tr>
            <Cell col="at" class="whitespace-nowrap font-medium">{at(s.at)}</Cell>
            <Cell col="why">{#if s.level === "bad"}<State level="bad" text="failed" note={s.note} />{:else}<span class="text-muted-foreground">{s.why}</span>{/if}</Cell>
            <Cell col="type" class="text-muted-foreground">{s.type}</Cell>
            <Cell col="in">{s.level === "bad" ? "" : s.in.join(", ")}</Cell>
            <Cell col="size" class="whitespace-nowrap">{s.size ? bytes(s.size) : ""}</Cell>
            <Cell col="do">{#if may && s.level === "ok"}<div class="row-actions"><Button size="sm" variant="ghost" href="{here}/restore-{s.label}">Restore</Button></div>{/if}</Cell>
          </tr>
        {/each}
      </Table>
      {#if rows.length < db.snapshots.length}<div class="mt-3 text-center"><Button size="sm" variant="ghost" onclick={() => (all = true)}>Show {db.snapshots.length - rows.length} older</Button></div>{/if}
    </Section>
  {/if}
</div>

<Drawer open={restoring} title="Restore {db.name}" subtitle="To how it was at a moment" onclose={close}>
  <div class="space-y-6">
    <div>
      <label class="label" for="when">Moment, in your time</label>
      <input id="when" class="input" type="datetime-local" step="1" bind:value={when} aria-invalid={!!bad} aria-describedby="when-hint" />
      <p class="hint {bad ? 'text-destructive' : ''}" id="when-hint">{bad || `From the copy ${from?.id === "s3" ? "in S3" : "on the node"}. What was committed after it isn't in the result.`}</p>
      <div class="mt-4"><RestoreRange {db} moment={when ? new Date(when).toISOString() : undefined} /></div>
    </div>
    <Choice legend="Into" bind:value={into} options={[
      { id: "new", label: "A new database", text: `${db.name} keeps running and nothing changes for its apps. Look at the copy, or take a table from it.` },
      { id: "place", label: `${db.name} itself`, text: "Its apps go to the restored data. What was written after that moment is no longer there for them." },
    ]} />
    {#if into === "new"}
      <div class="grid gap-4 {db.targets.some((t) => t.id === 's3') ? 'sm:grid-cols-2' : ''}">
        <div><label class="label" for="copy">Name of the new one</label><input id="copy" class="input font-mono" placeholder="{db.name}-restored" bind:value={copy} /></div>
        {#if db.targets.some((t) => t.id === "s3")}<div><label class="label" for="where">Node</label><select id="where" class="input"><option>{primary(db)?.node}</option><option>another, from S3</option></select></div>{/if}
      </div>
      <Section title="Checks" level={3}><Checks checks={[{ status: "ok", title: `Enough room on ${primary(db)?.node}: ${bytes(db.size)} of ${bytes(db.diskFree)} free` }, { status: "info", title: "No app is linked to it", detail: "Its users and passwords are those of that moment." }]} /></Section>
    {:else}
      <Section title="What happens" level={3}>
        <Steps steps={[
          { text: `It's restored beside ${db.name}, which goes on`, note: "Then checked: that it stopped at the right moment, and that nothing is damaged." },
          { text: "A snapshot is taken of how it is now" },
          { text: `The restored one takes the place of ${db.name}`, note: "Apps can't connect for a few seconds." },
          ...(db.instances.length > 1 ? [{ text: "Its replicas are built again", note: "Until then reading goes to the primary." }] : []),
          { text: "The data of now is kept", note: "Until you say that all is well, you can go back to it." },
        ]} />
      </Section>
    {/if}
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} danger={into === "place"} disabled={!!bad} label={into === "new" ? "Restore into a new database" : `Replace the data of ${db.name}`} says="Restoring {db.name}" />{/snippet}
</Drawer>

<Drawer open={item === "node" || item === "s3"} title={item === "s3" ? "Snapshots in S3" : "Snapshots on the node"} subtitle={db.name} onclose={close}>
  <div class="space-y-5">
    {#if target?.level === "bad"}<Alert>{target.detail}</Alert>{/if}
    {#if item === "s3"}
      <div><label class="label" for="endpoint">Address</label><input id="endpoint" class="input font-mono" placeholder="https://s3.example.com" value={target ? "https://s3.example.com" : ""} /><p class="hint">It has to be HTTPS.</p></div>
      <div class="grid sm:grid-cols-2 gap-4">
        <div><label class="label" for="bucket">Bucket</label><input id="bucket" class="input font-mono" value={target ? "backups" : ""} /></div>
        <div><label class="label" for="region">Region</label><input id="region" class="input font-mono" placeholder="us-east-1" /></div>
        <div><label class="label" for="key">Access key</label><input id="key" class="input font-mono" autocomplete="off" placeholder={target ? "kept, type to change it" : ""} /></div>
        <div><label class="label" for="secret-key">Secret key</label><input id="secret-key" class="input font-mono" type="password" autocomplete="off" placeholder={target ? "kept, type to change it" : ""} /></div>
      </div>
    {/if}
    <div class="grid sm:grid-cols-2 gap-4">
      <div><label class="label" for="keep">Keep for</label><select id="keep" class="input" value={String(target?.keep ?? 30)}><option value="7">7 days</option><option value="14">14 days</option><option value="30">30 days</option><option value="90">90 days</option></select></div>
      <div><label class="label" for="time">Every day at</label><input id="time" class="input" type="time" value="03:00" /></div>
    </div>
    {#if item === "s3"}
      <Section title="Connection" level={3}>
        <Checks checks={target?.level === "bad"
          ? [{ status: "failed", title: "s3.example.com doesn't answer", detail: "Connection refused, tried from tor-2 a minute ago. It's tried again every minute." }]
          : target ? [{ status: "ok", title: "Wrote, read and deleted a test file" }]
          : [{ status: "info", title: "Tested from the node before it's saved", detail: "Writes, reads and deletes a small file." }]} />
      </Section>
      {#if !target}<Alert kind="warning"><strong>Next you get a key to save.</strong> The snapshots are encrypted with it. If Docktrine is lost and you don't have it, they can't be read by anyone.</Alert>{/if}
    {:else}
      <p class="text-[13px] text-muted-foreground border-t pt-4">Kept on the same disk as the database, so quick to restore from, and lost with it.</p>
    {/if}
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} label={item === "s3" ? (target ? "Test and save" : "Test and go on") : "Save"} says="Saved" />{/snippet}
</Drawer>

<Drawer open={item === "confirm" || item === "undo"} title={item === "undo" ? "Go back to before the restore" : "Keep the restored data"} subtitle={db.name} onclose={close}>
  <div class="space-y-6">
    {#if item === "undo"}
      <Alert>What was written to {db.name} since the restore, 48 minutes ago, is lost for its apps. A snapshot is taken first, so it can still be got back.</Alert>
      <Steps steps={[{ text: "A snapshot is taken of how it is now" }, { text: `${db.name} gets the data from before the restore`, note: "Apps can't connect for a few seconds." }, { text: "The data of now is removed", note: "Unless no snapshot could be taken of it." }]} />
    {:else}
      <p class="text-sm">The data from before the restore is deleted, which frees 820 MiB on {primary(db)?.node}. After this, going back takes another restore, from the snapshots.</p>
    {/if}
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} danger label={item === "undo" ? "Go back" : "Delete the old data"} says={item === "undo" ? "Going back" : "The old data is deleted"} />{/snippet}
</Drawer>
