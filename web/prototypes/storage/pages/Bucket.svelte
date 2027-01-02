<script lang="ts">
  // One bucket: its files, who may use it, and its settings
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import Tabs from "$lib/components/ui/Tabs.svelte";
  import TypeName from "$lib/components/ui/TypeName.svelte";
  import { confirmAction } from "$lib/confirm";
  import { timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Link, Plus } from "lucide-svelte";
  import type { Key } from "../model";
  import { appOf, destination, enc, go, may, plural, s } from "../store.svelte";
  import Fill from "../ui/Fill.svelte";
  import Once from "../ui/Once.svelte";
  import Files from "./Files.svelte";
  import Supports from "./Supports.svelte";

  let { name, tab = "files", item }: { name: string; tab?: string; item: string[] } = $props();
  let b = $derived(s.i.buckets.find((x) => x.name === name));
  let d = $derived(b && destination(b.destination));
  let base = $derived(`#/storage/buckets/${enc(name)}`);
  const back = { href: "#/storage/buckets", label: "Buckets" };
  let open = $derived(may() ? (item[0] ?? "") : "");

  // Linking an app, and keys for anything else
  let app = $state("");
  let secrets = $state("");
  let rights = $state<"write" | "read">("write");
  let keyName = $state("");
  let made = $state<{ label: string; value: string }[] | null>(null);
  let host = $state("");
  let limit = $state<number | null>(null);
  let expire = $state<number | null>(null);
  let typed = $state("");
  let unlinked = $derived(s.i.apps.filter((a) => !a.destroyed && !b?.keys.some((k) => k.app === appOf(a))).map(appOf));
  let filled = "";
  $effect(() => {
    if (open === filled) return;
    filled = open;
    made = null;
    [app, secrets, rights, keyName, host, typed] = [unlinked[0] ?? "", name.replace(/-/g, "_").toUpperCase(), "write", "", b?.host ?? "", ""];
    [limit, expire] = [b?.limit ? b.limit / 1024 ** 3 : null, b?.expire_days ?? null];
  });
  const random = (n: number) => [...crypto.getRandomValues(new Uint8Array(n))].map((x) => x.toString(16).padStart(2, "0")).join("");
  const address = $derived(d?.kind === "s3" ? d.address! : "https://storage.docktrine.internal:9443");
  function link() {
    b!.keys.unshift({ name: app, app, secrets, rights, access: `GK${random(4)}` });
    toast(`${app} is linked. It has the secrets from its next deploy`);
    go(`${base}/access`);
  }
  function makeKey() {
    const access = `GK${random(12)}`;
    b!.keys.push({ name: keyName, rights, access: access.slice(0, 10) });
    made = [{ label: "Address", value: address }, { label: "Access key", value: access }, { label: "Secret key", value: random(32) }];
  }
  async function revoke(k: Key) {
    if (await confirmAction({ title: k.app ? `Unlink ${k.app}?` : `Delete the key ${k.name}?`, message: k.app ? "Its key stops working at once, and its secrets go with the next deploy. The files stay." : "Whatever uses it gets refused from now on.", confirmLabel: k.app ? "Unlink it" : "Delete it", danger: true })) b!.keys = b!.keys.filter((x) => x !== k);
  }
  const settings = (what: string) => { toast(what); go(`${base}/settings`); };
  let hostWrong = $derived(host && !/^[a-z0-9-]+(\.[a-z0-9-]+)+$/.test(host) ? "A hostname, such as files.example.com." : "");
</script>

{#if !b || !d}<PageHeader title={name} {back} /><Alert>There is no bucket {name}, or you can't see it.</Alert>
{:else}
  <PageHeader title={b.name} {back}>
    A bucket in {b.destination}{b.host ? `, public at ${b.host}` : ", private"}.
    {#snippet actions()}{#if may()}<Button variant={tab === "files" ? "outline" : "default"} href="{base}/access/link"><Link /> Link an app</Button>{/if}{/snippet}
  </PageHeader>
  <div class="mb-6"><Facts>
    <Fact label="Stored"><Fill used={b.bytes} total={b.limit} /></Fact>
    <Fact label="Files"><p>{b.count.toLocaleString("en")}</p></Fact>
    <Fact label="Linked apps"><p class="[overflow-wrap:anywhere]">{b.keys.filter((k) => k.app).map((k) => k.app).join(", ") || "none"}</p></Fact>
    <Fact label="Address"><p class="font-mono text-[13px] [overflow-wrap:anywhere]">{address.replace("https://", "")}</p></Fact>
  </Facts></div>
  <Tabs label={b.name} active={tab} tabs={[{ id: "files", label: "Files", href: base }, { id: "access", label: "Apps and keys", href: `${base}/access`, count: b.keys.length }, { id: "settings", label: "Settings", href: `${base}/settings` }]} />

  {#if tab === "files"}<Files {b} {item} base="{base}/files" />
  {:else if tab === "access"}
    <div class="space-y-8">
      <Section title="Keys">
        {#snippet lead()}Each app has one of its own, so one can be taken away without touching the others.{/snippet}
        {#snippet actions()}{#if may()}<Button size="sm" variant="outline" href="{base}/access/key"><Plus /> Key for something else</Button>{/if}{/snippet}
        {#if b.keys.length}
          <Table columns={[{ id: "name", label: "For" }, { id: "rights", label: "May" }, { id: "secrets", label: "Secrets" }, { id: "used", label: "Last used" }, { id: "do", label: "Actions", quiet: true }]} data-testid="bucket-keys">
            {#each b.keys as k (k.name)}
              <tr>
                <Cell col="name"><span class="font-medium [overflow-wrap:anywhere]">{k.name}</span><span class="block font-mono text-[12px] font-normal text-muted-foreground">{k.access}…</span></Cell>
                <Cell col="rights">{k.rights === "write" ? "read and write" : "read"}</Cell>
                <Cell col="secrets" class="font-mono text-[12px]">{k.secrets ? `${k.secrets}_*` : ""}</Cell>
                <Cell col="used" class="text-muted-foreground">{k.used_at ? timeAgo(k.used_at) : "never"}</Cell>
                <Cell col="do">{#if may()}<div class="row-actions"><Button size="sm" variant="ghost" onclick={() => revoke(k)}>{k.app ? "Unlink" : "Delete"}</Button></div>{/if}</Cell>
              </tr>
            {/each}
          </Table>
        {:else}<Empty>Nothing uses it yet. Link an app, or make a key.</Empty>{/if}
      </Section>
      <Section title="What apps can do here"><div class="riveted px-4 sm:px-6 py-4"><Supports {d} apps /></div></Section>
    </div>
  {:else if tab === "settings"}
    <div class="space-y-3">
      <Setting title="Public">
        {#snippet badge()}<span class="font-normal text-[13px]">{b.host ?? "no"}</span>{/snippet}
        <p>{b.host ? "Anyone can read a file whose address they know. Nobody can list or change them. The firewall and rate limits apply." : "Only its keys open it."}</p>
        {#snippet action()}{#if may()}<Button size="sm" variant="outline" href="{base}/settings/public">{b.host ? "Change" : "Make it public"}</Button>{/if}{/snippet}
      </Setting>
      <Setting title="Limit">
        {#snippet badge()}<span class="font-normal text-[13px]">{b.limit ? `${b.limit / 1024 ** 3} GiB` : "none"}</span>{/snippet}
        <p>When it's reached, writing is refused. Reading and deleting go on.</p>
        {#snippet action()}{#if may()}<Button size="sm" variant="outline" href="{base}/settings/rules">Change</Button>{/if}{/snippet}
      </Setting>
      <Setting title="Delete old files">
        {#snippet badge()}<span class="font-normal text-[13px]">{b.expire_days ? `after ${b.expire_days} days` : "never"}</span>{/snippet}
        <p>Counted from when a file was last written.</p>
        {#snippet action()}{#if may()}<Button size="sm" variant="outline" href="{base}/settings/rules">Change</Button>{/if}{/snippet}
      </Setting>
      <Setting title="Delete the bucket">
        <p>{b.count ? `With its ${plural(b.count, "file")}.` : "It's empty."}{s.i.cluster?.outside && d.kind === "cluster" ? ` The copies outside stay for ${s.i.cluster.outside.days} days.` : ""}</p>
        {#snippet action()}{#if may()}<Button size="sm" variant="outline" class="text-destructive" href="{base}/settings/delete">Delete</Button>{/if}{/snippet}
      </Setting>
    </div>
  {:else}<Empty>There is no such tab.</Empty>{/if}

  <Drawer open={open === "link"} title="Link an app" subtitle="To {b.name}" onclose={() => go(`${base}/access`)}>
    <form id="link-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); link(); }}>
      {#if unlinked.length}
        <div class="grid sm:grid-cols-2 gap-4">
          <div><label class="label" for="l-app">App</label><select id="l-app" class="input" bind:value={app}>{#each unlinked as a}<option>{a}</option>{/each}</select></div>
          <div><label class="label" for="l-secrets">Secrets begin with</label><input id="l-secrets" class="input font-mono" bind:value={secrets} /></div>
        </div>
        <Choice legend="It may" bind:value={rights} options={[{ id: "write", label: "Read and write", text: "Also delete." }, { id: "read", label: "Only read", text: "It can list and download." }]} />
        <Section title="What it gets" level={3}><p class="font-mono text-[13px] space-y-1">{#each ["ENDPOINT", "BUCKET", "REGION", "ACCESS_KEY", "SECRET_KEY"] as x}<span class="block">{secrets}_{x}</span>{/each}</p><p class="hint">With its next deploy. Most S3 clients need nothing else.</p></Section>
        <Section title="What it can do there" level={3}><Supports {d} apps /></Section>
      {:else}<Empty>Every app is linked already.</Empty>{/if}
    </form>
    {#snippet actions()}<Button variant="outline" href="{base}/access">Cancel</Button><Button type="submit" form="link-form" disabled={!app || !/^[A-Z][A-Z0-9_]*$/.test(secrets)}>Link it</Button>{/snippet}
  </Drawer>

  <Drawer open={open === "key"} title={made ? "Save the key" : "Make a key"} subtitle={b.name} onclose={() => go(`${base}/access`)}>
    {#if made}<Once values={made} />
    {:else}
      <form id="key-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); makeKey(); }}>
        <div><label class="label" for="k-name">What for</label><input id="k-name" class="input" placeholder="laptop-sync" bind:value={keyName} /></div>
        <Choice legend="It may" bind:value={rights} options={[{ id: "read", label: "Only read", text: "List and download." }, { id: "write", label: "Read and write", text: "Also delete." }]} />
        {#if d.kind === "cluster"}<p class="footnote">The address works on the private network only: on your nodes, and on devices that are on it.</p>{/if}
      </form>
    {/if}
    {#snippet actions()}{#if made}<Button href="{base}/access">I saved it</Button>{:else}<Button variant="outline" href="{base}/access">Cancel</Button><Button type="submit" form="key-form" disabled={!keyName.trim()}>Make it</Button>{/if}{/snippet}
  </Drawer>

  <Drawer open={open === "public"} title={b.host ? "Public address" : "Make it public"} subtitle={b.name} onclose={() => go(`${base}/settings`)}>
    <form id="public-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); b!.host = host; settings(`${name} is public at ${host}`); }}>
      <Alert kind="warning"><strong>Anyone can read all {plural(b.count, "file")} in it</strong> who knows or guesses their names. Nobody can list, write or delete.</Alert>
      <div><label class="label" for="p-host">Hostname</label><input id="p-host" class="input font-mono" placeholder="files.example.com" aria-invalid={!!hostWrong} bind:value={host} /><p class="hint {hostWrong ? 'text-destructive' : ''}">{hostWrong || "It gets a certificate, the firewall and rate limits, as a route does."}</p></div>
      {#if host && !hostWrong}<Checks checks={[{ status: "ok", title: `${host} leads to the gateway` }, { status: "ok", title: "No other route has it" }]} />{/if}
    </form>
    {#snippet actions()}{#if b.host}<Button variant="ghost" class="mr-auto text-destructive" onclick={() => { b!.host = undefined; settings(`${name} is private again, from now on`); }}>Make it private</Button>{/if}<Button variant="outline" href="{base}/settings">Cancel</Button><Button type="submit" form="public-form" disabled={!host || !!hostWrong || host === b.host}>{b.host ? "Save" : "Make it public"}</Button>{/snippet}
  </Drawer>

  <Drawer open={open === "rules"} title="Limit and old files" subtitle={b.name} onclose={() => go(`${base}/settings`)}>
    <form id="rules-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); b!.limit = limit ? limit * 1024 ** 3 : undefined; b!.expire_days = expire ?? undefined; settings("Saved"); }}>
      <div><label class="label" for="q-limit">At most, in GiB</label><input id="q-limit" class="input sm:max-w-40" type="number" min="1" placeholder="no limit" bind:value={limit} /></div>
      <div><label class="label" for="q-days">Delete files after, in days</label><input id="q-days" class="input sm:max-w-40" type="number" min="1" placeholder="never" bind:value={expire} /></div>
      {#if limit && limit * 1024 ** 3 < b.bytes}<Alert kind="warning">It holds more than that already, so nothing can be written until files are deleted.</Alert>{/if}
      {#if expire && expire !== b.expire_days && b.count}<Alert kind="warning">Files that are older than {plural(expire, "day")} are deleted within a day of saving this.</Alert>{/if}
    </form>
    {#snippet actions()}<Button variant="outline" href="{base}/settings">Cancel</Button><Button type="submit" form="rules-form">Save</Button>{/snippet}
  </Drawer>

  <Drawer open={open === "delete"} title="Delete {b.name}" subtitle="With everything in it" onclose={() => go(`${base}/settings`)}>
    <div class="space-y-6">
      {#if b.keys.some((k) => k.app)}<Alert><strong>{b.keys.filter((k) => k.app).map((k) => k.app).join(", ")} still {b.keys.filter((k) => k.app).length === 1 ? "uses" : "use"} it.</strong> Unlink first.</Alert>
      {:else}
        <Steps steps={[...(b.host ? [{ text: `${b.host} stops answering` }] : []), { text: "Its keys stop working" }, { text: `${plural(b.count, "file")} are deleted` }]} />
        <TypeName name={b.name} bind:value={typed} />
      {/if}
    </div>
    {#snippet actions()}<Button variant="outline" href="{base}/settings">Cancel</Button><Button variant="destructive" disabled={typed !== b.name || b.keys.some((k) => k.app)} onclick={() => { s.i.buckets = s.i.buckets.filter((x) => x.name !== name); toast(`${name} is deleted`); go("#/storage/buckets"); }}>Delete it</Button>{/snippet}
  </Drawer>
{/if}
