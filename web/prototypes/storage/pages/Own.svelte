<script lang="ts">
  // Docktrine's own database off the gateway: whether it's safe, the kit
  // that opens it, the tests, and what to do once the gateway is lost
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import Items from "$lib/components/ui/Items.svelte";
  import Progress from "$lib/components/ui/Progress.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import type { Level } from "$lib/components/ui/state";
  import { moment } from "$lib/databases";
  import { timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Download, ShieldCheck } from "lucide-svelte";
  import type { Takeover } from "../model";
  import { KIND, appHref, appOf, go, may, now, broken, run, s, safe, safety, where } from "../store.svelte";

  let { item }: { item?: string } = $props();
  const here = "#/storage/docktrine";
  const close = () => go(here);
  let c = $derived(s.i.self);
  let t = $derived(s.i.takeover);
  let outside = $derived(s.i.destinations.filter((d) => d.kind !== "local"));

  const test = () => run("self", "Testing the copy", ["Restore it beside", "Check the file", "Compare with the live one"], () => {
    c!.tests.unshift({ at: now(), ok: true, took: "14s", restored_to: now() });
    toast("The copy works: it was restored and is the same as the live database");
  });

  // Setting it up
  let to = $state("");
  let keep = $state("30");
  // The kit
  const WORDS = "copper lantern orbit willow sketch harbour velvet canyon ribbon saddle thistle beacon".split(" ");
  const propose = () => [...crypto.getRandomValues(new Uint8Array(6))].map((b) => WORDS[b % WORDS.length]).join(" ");
  let mode = $state<"words" | "own">("words");
  let words = $state("");
  let phrase = $state("");
  let again = $state("");
  let filled = "";
  $effect(() => {
    if (item === filled) return;
    filled = item ?? "";
    [to, phrase, again, words] = [outside[0]?.name ?? "", "", "", item === "kit" ? propose() : ""];
  });
  let short = $derived(mode === "own" && phrase.length > 0 && phrase.length < 14);
  let ready = $derived(mode === "words" ? again.trim() === words : phrase.length >= 14 && again === phrase);
  function setUp() {
    s.i.uses.self = s.i.uses.streams = [to];
    go(`${here}/kit`);
    run("self", "Sending the first copy", ["Send the whole database", "Restore it as a test"], () => {
      s.i.self = { destination: to, sent_at: now(), from: now(), keep_days: Number(keep), tests: [{ at: now(), ok: true, took: "3s", restored_to: now() }], kit: made ? { made_at: now(), by: "sam", changed: [] } : undefined };
      toast(`Docktrine's database is in ${to}`);
    });
  }
  let made = false;
  function kit() {
    made = true;
    if (c) c.kit = { made_at: now(), by: "sam", changed: [] };
    toast("The kit is downloaded. Keep it where your passwords are");
    close();
  }
  const date = () => new Date().toISOString().slice(0, 10);

  // After a rebuild
  const KEYS: Record<Takeover["nodes"][number]["state"], { level: Level; text: string }> = { old: { level: "bad", text: "trusts the old one" }, offered: { level: "busy", text: "has the new keys" }, trying: { level: "busy", text: "switching" }, new: { level: "busy", text: "last check" }, done: { level: "ok", text: "trusts only this one" } };
  const settle = (i: number, what: string) => { t!.differs.splice(i, 1); toast(what); };
</script>

{#if t}
  <div class="space-y-8">
    <div class="space-y-3">
      <Progress running={{ title: "Taking over from the lost gateway", phases: ["Start a new copy", "See where apps are", "Open the gate", "New keys for nodes", "Compare", "Finish"], at: t.at, since: t.since, note: "Apps keep running. Until this is done, Docktrine deploys, moves and deletes nothing." }} log={here} />
    </div>
    <Section title="New keys for nodes">
      {#snippet lead()}The old gateway may come back. Nodes that have the new keys don't listen to it any more.{/snippet}
      <Table columns={[{ id: "node", label: "Node" }, { id: "state", label: "State", card: "corner" }, { id: "note", label: "Note", card: "plain" }, { id: "do", label: "Actions", quiet: true }]} data-testid="keys">
        {#each t.nodes as n (n.node)}
          <tr>
            <Cell col="node" class="font-medium">{n.node}</Cell><Cell col="state"><State level={KEYS[n.state].level} text={KEYS[n.state].text} /></Cell>
            <Cell col="note" class="text-muted-foreground">{n.note ?? ""}</Cell>
            <Cell col="do">{#if n.state === "old"}<div class="row-actions"><Button size="sm" variant="ghost" onclick={() => { t!.nodes = t!.nodes.filter((x) => x !== n); toast(`${n.node} is removed`); }}>Remove the node</Button></div>{/if}</Cell>
          </tr>
        {/each}
      </Table>
    </Section>
    <Section title="What runs and what Docktrine knows">
      {#snippet lead()}The database was restored to {moment(t.since)}. Nothing is changed by itself: you say what's right.{/snippet}
      {#if t.differs.length}
        <Table columns={[{ id: "app", label: "App" }, { id: "what", label: "Differs", card: "plain" }, { id: "do", label: "Actions", quiet: true }]} data-testid="differs">
          {#each t.differs as d, i (appOf(d))}
            <tr>
              <Cell col="app"><span class="font-medium">{appOf(d)}</span><span class="block text-[12px] font-normal text-muted-foreground">{d.node}</span></Cell>
              <Cell col="what">{d.what}</Cell>
              <Cell col="do"><div class="row-actions">
                {#if d.kind === "missing"}<Button size="sm" variant="ghost" href={appHref(d, "backups")}>Restore it</Button>
                {:else if d.kind === "unknown"}<Button size="sm" variant="ghost" onclick={() => settle(i, `${appOf(d)} is known again`)}>Keep it</Button><Button size="sm" variant="ghost" onclick={() => settle(i, `${appOf(d)} is stopped`)}>Stop it</Button>
                {:else}<Button size="sm" variant="ghost" onclick={() => settle(i, "What runs is the newest now")}>Keep what runs</Button><Button size="sm" variant="ghost" onclick={() => settle(i, "#230 is deployed once this is done")}>Deploy #230</Button>{/if}
              </div></Cell>
            </tr>
          {/each}
        </Table>
      {:else}<Empty>Nothing differs any more.</Empty>{/if}
    </Section>
    <Section title="Left for you"><Items items={[
      ...(c?.kit?.changed.length ? [{ id: "kit", level: "warn" as const, title: "Get a new recovery kit", detail: "The one you used has the old gateway's keys.", action: { label: "Get it", href: `${here}/kit` } }] : []),
      { id: "s3", level: "warn", title: `Make a new key for ${c?.destination}`, detail: "The old machine still has the key. Make one at the provider, put it here, then delete the old one there.", action: { label: "Change it", href: `#/storage/destinations/edit-${c?.destination}` } },
      { id: "devices", level: "warn", title: "3 devices need their configuration again", detail: "They still look for the old gateway. Their owners see it under My devices.", action: { label: "See them", href: "#/network/devices" } },
    ]} /></Section>
  </div>
{:else if !c}
  <div class="space-y-8">
    {#if s.ops.self}<Progress running={s.ops.self} log="{here}?log=self" />
    {:else}
      <Empty title="Docktrine's database is only on this machine" icon={ShieldCheck}>
        If its disk is lost, so are your apps' settings, secrets and nodes. Docktrine can send every change to another place, and a recovery kit brings it all back on a new machine.
        {#snippet action()}{#if may()}<Button href={outside.length ? `${here}/setup` : "#/storage/destinations/new"}>{outside.length ? "Set it up" : "Add a place for it"}</Button>{/if}{/snippet}
      </Empty>
    {/if}
  </div>
{:else}
  {@const ok = safe(s.i)}
  <div class="space-y-8">
    {#if s.ops.self}<Progress running={s.ops.self} log="{here}?log=self" />{/if}
    <Facts>
      <Fact label="State"><p class="font-medium"><State level={ok ? "ok" : broken(s.i) ? "bad" : "warn"} text={ok ? "Safe" : "Not safe"} /></p></Fact>
      <Fact label="Kept in"><p><a href="#/storage/destinations/{c.destination}" class="text-link hover:underline [overflow-wrap:anywhere]">{c.destination}</a></p></Fact>
      <Fact label="Last change sent"><p>{timeAgo(c.sent_at)}</p></Fact>
      <Fact label="Can go back to"><p>{moment(c.from)}</p><p class="text-[12px] text-muted-foreground">any moment since, for {c.keep_days} days</p></Fact>
    </Facts>
    <Section title={ok ? "Why it's safe" : "What's missing"}>
      <div class="riveted px-4 sm:px-6 py-4"><Checks checks={safety(s.i)!.map((x) => ({ id: x.id, status: x.ok ? "ok" : x.id === "sent" || x.id === "shut" || (x.id === "test" && c.tests.length) ? "failed" : "warning", title: x.title, detail: x.detail }))} /></div>
    </Section>
    <div class="space-y-3">
      <Setting title="Recovery kit">
        {#snippet badge()}<span class="font-normal text-[13px]"><State level={!c.kit ? "bad" : c.kit.changed.length ? "warn" : "ok"} text={!c.kit ? "none yet" : c.kit.changed.length ? "out of date" : "current"} /></span>{/snippet}
        <p>One encrypted file with the keys that open the copy and let a new gateway in. Docktrine keeps none of it: the file and its passphrase are yours to keep.</p>
        {#if c.kit}<p>Downloaded {timeAgo(c.kit.made_at)} by {c.kit.by}.</p>{/if}
        {#snippet action()}{#if may()}<Button size="sm" variant={c.kit && !c.kit.changed.length ? "outline" : "default"} href="{here}/kit"><Download /> Get {c.kit ? "a new kit" : "the kit"}</Button>{/if}{/snippet}
      </Setting>
      <Setting title="If the gateway is lost">
        <p>Six steps on a new machine, about 15 minutes. Read them now, and keep them with the kit: this page is gone then too.</p>
        {#snippet action()}<Button size="sm" variant="outline" href="{here}/recover">See the steps</Button>{/snippet}
      </Setting>
    </div>
    <Section title="Test restores">
      {#snippet lead()}Every day, Docktrine restores the copy to a file beside it and compares that with the live database.{/snippet}
      {#snippet actions()}{#if may()}<Button size="sm" variant="outline" disabled={!!s.ops.self} onclick={test}>Test it now</Button>{/if}{/snippet}
      {#if c.tests.length}
        <Table columns={[{ id: "at", label: "When" }, { id: "state", label: "Result", card: "corner" }, { id: "to", label: "Restored to" }, { id: "took", label: "Took", align: "right" }]} data-testid="tests">
          {#each c.tests as x (x.at)}
            <tr><Cell col="at" class="font-medium whitespace-nowrap">{moment(x.at)}</Cell><Cell col="state"><State level={x.ok ? "ok" : "bad"} text={x.ok ? "the same" : "failed"} note={x.message} /></Cell><Cell col="to" class="text-muted-foreground">{moment(x.restored_to)}</Cell><Cell col="took">{x.took}</Cell></tr>
          {/each}
        </Table>
      {:else}<Empty>None yet. The first runs tonight.</Empty>{/if}
    </Section>
  </div>
{/if}

<Drawer open={may() && item === "setup"} title="Copy Docktrine's database" subtitle="Every change, within seconds" onclose={close}>
  <form id="setup-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); setUp(); }}>
    {#if outside.length}
      <Choice legend="Where to" bind:value={to} options={outside.map((d) => ({ id: d.name, label: d.name, text: `${KIND[d.kind]}, ${where(d)}` }))} />
      <div><label class="label" for="o-keep">Able to go back</label><select id="o-keep" class="input sm:max-w-48" bind:value={keep}>{#each ["7", "14", "30", "90"] as d}<option value={d}>{d} days</option>{/each}</select><p class="hint">Deleted images are kept as long, so an older database still finds its own.</p></div>
      <Section title="What happens" level={3}><Steps steps={[{ text: "You get the recovery kit", note: "Without it nobody can open the copy, you neither." }, { text: `The whole database is sent to ${to}, encrypted` }, { text: "It's restored once as a test, then every day" }]} /></Section>
    {:else}<Alert>There is no place for it yet: this machine's own disk doesn't count. <a href="#/storage/destinations/new" class="text-link hover:underline">Add one</a></Alert>{/if}
  </form>
  {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button type="submit" form="setup-form" disabled={!to}>Go on</Button>{/snippet}
</Drawer>

<Drawer open={may() && item === "kit"} title="Get the recovery kit" subtitle="docktrine-kit-{date()}.age" onclose={close}>
  <form id="kit-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); kit(); }}>
    <Alert kind="warning"><strong>Whoever has the file and its passphrase has everything Docktrine has.</strong> Keep both where your passwords are, not on a server.</Alert>
    <Choice legend="Passphrase" bind:value={mode} options={[{ id: "words", label: "Six words from Docktrine", text: "Easy to write down." }, { id: "own", label: "One of my own", text: "14 characters or more." }]} />
    {#if mode === "words"}
      <div><p class="label">Write these down</p><p class="rounded-md border bg-muted/40 px-3 py-2 font-mono text-[13px] select-all" data-testid="words">{words}</p></div>
    {:else}
      <div><label class="label" for="k-own">Passphrase</label><input id="k-own" class="input" type="password" autocomplete="new-password" aria-invalid={short} bind:value={phrase} />{#if short}<p class="hint text-destructive">{14 - phrase.length} more.</p>{/if}</div>
    {/if}
    <div><label class="label" for="k-again">Type it {mode === "words" ? "from where you wrote it" : "again"}</label><input id="k-again" class="input {mode === 'words' ? 'font-mono' : ''}" type={mode === "words" ? "text" : "password"} autocomplete="off" spellcheck="false" bind:value={again} /><p class="hint">Docktrine doesn't keep it. If it's lost, get a new kit.</p></div>
    <Section title="What's in it" level={3}><Checks checks={[
      { status: "info", title: "Where the copy is, and the keys to reach and open it" }, { status: "info", title: "secret.key, .env and compose.yml" }, { status: "info", title: "Keys for nodes, the private network and the registry" }, { status: "info", title: "Keys of PostgreSQL snapshots in S3" },
    ]} /></Section>
  </form>
  {#snippet actions()}<Button variant="outline" href={here}>{c ? "Cancel" : "Later"}</Button><Button type="submit" form="kit-form" disabled={!ready}><Download /> Download</Button>{/snippet}
</Drawer>

<Drawer open={item === "recover"} title="If the gateway is lost" subtitle="What you need: the kit, its passphrase, and a new machine" onclose={close}>
  <div class="space-y-6">
    <Steps steps={[
      { text: "Turn the old machine off, if you can", note: "If it comes back later, it's shut out by itself." },
      { text: "Copy the kit to the new machine", command: `scp docktrine-kit-${date()}.age root@new-gateway:` },
      { text: "Run the installer with it", command: "sudo ./install-server.sh --restore docktrine-kit-*.age", note: 'For an earlier moment, add --to "2027-01-02 14:05".' },
      { text: "Point Docktrine's DNS name at the new machine", note: "Nodes follow within minutes. Your apps keep running all the while." },
      { text: "Sign in and open this page", note: "It shows nodes getting new keys, and where what runs differs from what Docktrine knows." },
      { text: "Get a new kit, and make a new key at the S3 provider", note: "The old machine still has the old ones." },
    ]} />
    <p class="footnote">Should nothing of Docktrine be left, <code>age -d kit.age | tar -x</code> opens the kit, and the file READ ME in it has the steps by hand.</p>
  </div>
  {#snippet actions()}<Button variant="outline" onclick={() => print()}>Print</Button><Button variant="outline" href={here}>Close</Button>{/snippet}
</Drawer>
