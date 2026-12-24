<script lang="ts">
  // Going back to a moment, into a new database or in place, and what ends a
  // restore in place: keeping it, or going back to the data from before
  import { api, ApiError, type Check, type DatabaseChange, type DatabaseDetails, type DatabaseSnapshots, type RestoreRequest } from "$lib/api";
  import { consumer, linked, nameProblem, names, primary, replicas, restoreFrom, retired, wentBack } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { can } from "$lib/session";
  import { toast } from "$lib/toast";
  import Preflight from "../launch/Preflight.svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Choice from "../ui/Choice.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Section from "../ui/Section.svelte";
  import Steps from "../ui/Steps.svelte";
  import RestoreRange from "./RestoreRange.svelte";

  interface Props {
    db: DatabaseDetails;
    all: DatabaseSnapshots;
    // restore, restore-<a snapshot's ID>, confirm or undo
    item?: string;
    here: string;
    may: boolean;
    mayDestroy: boolean;
    busy: boolean;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, all, item, here, may, mayDestroy, busy, change }: Props = $props();
  const close = () => (location.hash = here);
  const why = (e: unknown) => (e instanceof ApiError ? e.message : "Couldn't do that: the server didn't answer");

  let node = $derived(primary(db)?.server ?? "");
  let old = $derived(retired(db));
  let copied = $derived(replicas(db).length ? [{ text: `The data is copied again to ${names(replicas(db).map((r) => r.server))}`, note: "Until then, what reads from replicas reads from the primary." }] : []);
  let sending = $state(false);
  let refused = $state("");

  let open = $derived(may && (item === "restore" || !!item?.startsWith("restore-")));
  let snapshot = $derived(item?.startsWith("restore-") ? all.snapshots.find((s) => String(s.id) === item.slice(8) && s.status === "ok") : undefined);
  // As the field has it: this browser's time, to the second
  const field = (ms: number) => new Date(ms - new Date(ms).getTimezoneOffset() * 60_000).toISOString().slice(0, 19);
  const ms = (iso: string) => new Date(iso).getTime();

  let when = $state("");
  let into = $state<"new" | "place">("new");
  let copy = $state("");
  let where = $state("");
  let checks = $state<Check[]>([]);
  let checking = $state(false);
  // Once for each opening: the page asks again meanwhile
  let filled = "";
  $effect(() => {
    if (!open) filled = "";
    else if (filled !== item) {
      filled = item!;
      const newest = Math.max(...all.targets.filter((t) => t.to).map((t) => ms(t.to!)));
      when = snapshot?.finished_at ? field(ms(snapshot.finished_at)) : Number.isFinite(newest) ? field(newest) : "";
      [into, copy, where, refused, sending] = ["new", `${db.name}-restored`.slice(0, 40), node, "", false];
    }
  });

  let at = $derived(new Date(when).getTime());
  // The snapshot itself, until another time is chosen
  let exact = $derived(!!snapshot?.finished_at && when === field(ms(snapshot.finished_at)));
  let source = $derived(exact ? { from: all.targets.find((t) => t.kind === snapshot!.target), why: "" } : restoreFrom(all.targets, at));
  let wrong = $derived(copy ? nameProblem(copy) : "Give it a name");

  // Another node can restore what is in S3
  let nodes = $state<string[]>([]);
  let inS3 = $derived(exact ? snapshot!.target === "s3" : !!restoreFrom(all.targets.filter((t) => t.kind === "s3"), at).from);
  $effect(() => {
    if (!open || !inS3 || nodes.length) return;
    api.servers.list().then((l) => (nodes = l.map((s) => s.name).filter((n) => $can("databases.manage", { server: n, database: copy }))), () => {});
  });
  let elsewhere = $derived(inS3 && nodes.some((n) => n !== node));
  $effect(() => { if (!elsewhere) where = node; });

  let body = $derived<RestoreRequest>({
    ...(exact ? { snapshot: snapshot!.id } : { time: Number.isNaN(at) ? "" : new Date(at).toISOString() }),
    ...(into === "place" ? { in_place: true } : { name: copy, node: where }),
  });
  // node is for the words of the checks
  let request = $derived(!open || source.why || (into === "new" && wrong) ? null : { node: into === "place" ? node : where, body });
  let ready = $derived(!!request && !checking && !busy && !sending && checks.length > 0 && !checks.some((c) => c.status === "failed"));

  // That the snapshots have the moment is said under the field already
  async function ask({ body }: { body: RestoreRequest }, signal: AbortSignal) {
    const { checks } = await api.databases.preflightRestore(db.name, body, signal);
    return { checks: checks.filter((c) => c.id !== "moment" || c.status !== "ok") };
  }

  let apps = $derived(names(linked(db).map(consumer)));

  async function restore() {
    if (!ready) return;
    sending = true;
    refused = "";
    if (into === "place") {
      if (await change(() => api.databases.restore(db.name, body), (w) => (refused = w))) close();
    } else {
      try {
        const { database } = await api.databases.restore(db.name, body);
        location.hash = `#/databases/${encodeURIComponent(database.name)}`;
      } catch (e) {
        refused = why(e);
      }
    }
    sending = false;
  }

  // What ends it
  let ending = $derived(!!old && mayDestroy && (item === "confirm" || item === "undo"));
  $effect(() => { if (ending) [refused, sending] = ["", false]; });
  let back = $derived(wentBack(db));
  let kept = $derived(back ? "the restored data" : "the data from before the restore");
  let size = $derived(back ? undefined : all.snapshots.find((s) => s.reason === "restore" && s.status === "ok")?.data_bytes);

  async function end() {
    if (sending || busy) return;
    sending = true;
    refused = "";
    const undo = item === "undo";
    if (await change(() => (undo ? api.databases.undoRestore(db.name) : api.databases.confirmRestore(db.name)), (w) => (refused = w))) {
      if (!undo) toast(`Deleting ${kept}`);
      close();
    }
    sending = false;
  }
</script>

<Drawer {open} title="Restore {db.name}" subtitle="To how it was at a moment" onclose={close}>
  <form id="restore-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); restore(); }}>
    <div>
      <label class="label" for="when">Moment, in your time</label>
      <input id="when" class="input" type="datetime-local" step="1" bind:value={when} aria-invalid={!!source.why} aria-describedby="when-hint" />
      <p class="hint {source.why ? 'text-destructive' : ''}" id="when-hint">{source.why || `From the snapshots ${into === "new" && where !== node ? "in S3" : source.from?.kind === "s3" ? "in S3" : "on the node"}. What was committed after it isn't in the result.`}</p>
      <div class="mt-4"><RestoreRange targets={all.targets} snapshots={all.snapshots} picked={Number.isNaN(at) ? undefined : at} /></div>
    </div>
    <Choice legend="Into" bind:value={into} options={[
      { id: "new", label: "A new database", text: `${db.name} keeps running and nothing changes for its apps. Look at the copy, or take a table from it.` },
      { id: "place", label: `${db.name} itself`, disabled: !mayDestroy || !!old,
        text: old ? "Its last restore isn't confirmed yet: keep that one or go back first." : !mayDestroy ? "This needs the permission to destroy it." : "Its apps go to the restored data. What was written after that moment is no longer there for them." },
    ]} />
    {#if into === "new"}
      <div class="grid gap-4 {elsewhere ? 'sm:grid-cols-2' : ''}">
        <div>
          <label class="label" for="copy">Name of the new one</label>
          <input id="copy" class="input font-mono" autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={copy} aria-invalid={!!wrong} aria-describedby={wrong ? "copy-hint" : undefined} />
          {#if wrong}<p class="hint text-destructive" id="copy-hint">{wrong}</p>{/if}
        </div>
        {#if elsewhere}
          <div>
            <label class="label" for="where">Node</label>
            <select id="where" class="input" bind:value={where}>{#each nodes as n}<option value={n}>{n}</option>{/each}</select>
          </div>
        {/if}
      </div>
    {:else}
      <Section title="What happens" level={3}>
        <Steps steps={[
          { text: `It's restored beside ${db.name}, which goes on`, note: "Then checked: that it stopped at the right moment, and that nothing is damaged." },
          ...(db.state === "running" ? [{ text: "A snapshot is taken of how it is now" }] : []),
          { text: `The restored one takes the place of ${db.name}`, note: apps ? `${apps} can't connect for a few seconds.` : "Nobody can connect for a few seconds." },
          ...copied,
          { text: "The data of now is kept", note: "Until you say that all is well, you can go back to it." },
        ]} />
      </Section>
    {/if}
    <div data-testid="checks">
      <Preflight {request} check={ask} bind:checks bind:checking />
    </div>
    {#if refused}<Alert>{refused}</Alert>{/if}
  </form>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" href={here}>Cancel</Button>
      <Button type="submit" form="restore-form" variant={into === "place" ? "destructive" : "default"} disabled={!ready}>{sending ? "Starting…" : into === "new" ? "Restore into a new database" : `Replace the data of ${db.name}`}</Button>
    </div>
  {/snippet}
</Drawer>

<Drawer open={ending} title={item === "undo" ? (back ? "Back to the restored data" : "Go back to before the restore") : back ? "Delete the restored data" : "Keep the restored data"} subtitle={db.name} onclose={close}>
  <div class="space-y-6">
    {#if item === "undo"}
      <Alert>What was written to {db.name} since {back ? "it went back" : "the restore"}{old?.retired_at ? `, ${timeAgo(old.retired_at)},` : ""} is lost for its apps. A snapshot is taken first, so it can still be got back.</Alert>
      <Steps steps={[
        ...(db.state === "running" ? [{ text: "A snapshot is taken of how it is now" }] : []),
        { text: `${db.name} gets ${kept}`, note: apps ? `${apps} can't connect for a few seconds.` : "Nobody can connect for a few seconds." },
        ...copied,
        { text: "The data of now is removed", note: "Unless no snapshot could be taken of it." },
      ]} />
    {:else}
      <p class="text-sm">{db.name} stays as it is, and {kept} is deleted from {old?.server}{size ? `, which frees about ${bytes(size)}` : ""}. {back ? "It can't be got back." : "After this, going back takes another restore, from the snapshots."}</p>
    {/if}
    {#if refused}<Alert>{refused}</Alert>{/if}
  </div>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" href={here}>Cancel</Button>
      <Button variant="destructive" disabled={sending || busy} onclick={end}>{item === "undo" ? "Go back" : back ? "Delete it" : "Delete the old data"}</Button>
    </div>
  {/snippet}
</Drawer>
