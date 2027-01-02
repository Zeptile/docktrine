<script lang="ts">
  // What needs someone, what comes back after a loss, and where everything is
  import Cell from "$lib/components/ui/Cell.svelte";
  import Items from "$lib/components/ui/Items.svelte";
  import Readout from "$lib/components/ui/Readout.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Summary from "$lib/components/ui/Summary.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import type { Item, Level } from "$lib/components/ui/state";
  import { names } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { OWN } from "../model";
  import { appHref, appOf, backupState, broken, may, newest, newestAway, plural, s, safe, safety, streamState, worst } from "../store.svelte";

  let i = $derived(s.i);
  let live = $derived(i.apps.filter((a) => !a.destroyed));
  // An app comes back from a stream or from a backup off its node
  let alone = $derived(live.filter((a) => !newestAway(a)));
  let stored = $derived(i.destinations.reduce((n, d) => n + d.bytes, 0));

  let items = $derived.by(() => {
    const list: Item[] = [];
    const add = (level: Level, id: string, subject: string, href: string, title: string, detail: string, label: string, to = href, note?: string) =>
      list.push({ level, id, subject, href, title, detail, note, action: may() ? { label, href: to } : undefined });
    if (!i.self) add("bad", "self", "Docktrine", "#/storage/docktrine", "has no copy of its own database", "If this machine is lost, so are your apps' settings, secrets and nodes.", "Set it up", "#/storage/docktrine/setup");
    else for (const c of safety(i)!) if (!c.ok) add(c.id === "test" && !i.self.tests.length ? "warn" : c.id === "kit" ? "warn" : "bad", c.id, "Docktrine", "#/storage/docktrine", `${c.title[0].toLowerCase()}${c.title.slice(1)}`, c.detail ?? "", c.id === "kit" ? "Get a new kit" : "Look at it", c.id === "kit" ? "#/storage/docktrine/kit" : undefined);
    for (const a of live) {
      const stream = a.sqlite && worst(a);
      if (a.sqlite?.lost) add("bad", `lost-${a.app}`, appOf(a), appHref(a, "sqlite"), "lost its node", a.sqlite.lost.text, "Look at it");
      else if (stream && stream.state !== "ok") add(streamState(stream.state).level, `stream-${a.app}`, appOf(a), appHref(a, "sqlite"), streamState(stream.state).text, `${stream.message}.`, "Look at it");
      const b = backupState(a);
      if (b.level === "bad") add("bad", `backup-${a.app}`, appOf(a), appHref(a, "backups"), "couldn't be backed up", a.backups[0].copies.find((c) => c.state === "failed")?.message ?? "", "Look at it", undefined, timeAgo(a.backups[0].at));
    }
    for (const d of i.destinations) if (d.state === "failing") add("bad", `dest-${d.name}`, d.name, `#/storage/destinations/${d.name}`, "doesn't work", `${d.message}. Nothing can be sent to it or restored from it.`, "Look at it");
    if (i.cluster?.risk) add("warn", "risk", "The cluster", "#/storage/cluster", "misses copies", `${bytes(i.cluster.risk.bytes)} ${i.cluster.risk.text}`, "Look at it");
    if (i.cluster?.outside?.hold) add("warn", "hold", i.cluster.outside.hold.bucket, "#/storage/cluster/outside", "lost many files at once", `${i.cluster.outside.hold.gone.toLocaleString("en")} of ${i.cluster.outside.hold.of.toLocaleString("en")} files are gone. Their copies outside stay until someone says it was meant.`, "Was it meant?");
    const only = alone.filter((a) => backupState(a).level === "warn");
    if (only.length) add("warn", "alone", "", "", `${plural(only.length, "app is", "apps are")} only backed up on ${only.length === 1 ? "its" : "their"} own node`, `${names(only.map(appOf))}. Lost with the node.`, only.length === 1 ? "Send it elsewhere" : "Send them elsewhere", only.length === 1 && i.nodes.length > 1 ? `${appHref(only[0], "backups")}/places` : i.destinations.length > 1 ? "#/storage/destinations/use-backups" : "#/storage/destinations/new");
    const order: Level[] = ["bad", "warn", "busy", "ok", "off"];
    return list.sort((x, y) => order.indexOf(x.level) - order.indexOf(y.level));
  });

  interface Loss { what: string; note: string; level: Level; text: string; missing: string }
  let losses = $derived.by<Loss[]>(() => {
    const outside = i.destinations.find((d) => d.kind === "s3");
    const list: Loss[] = [];
    if (i.nodes.length > 1) list.push({
      what: "A node", note: "with the apps on it", level: alone.length ? "bad" : "ok",
      text: alone.length ? `${names(alone.map((a) => a.app))} can't be restored` : "Every app can be restored elsewhere",
      missing: "SQLite: the last seconds. Other files: since the last backup, up to a day",
    });
    list.push({
      what: i.nodes.length > 1 ? "The gateway" : "This machine", note: i.nodes.length > 1 ? "with Docktrine's database" : "with everything on it",
      level: !i.self ? "bad" : safe(i) ? "ok" : "warn",
      text: !i.self ? "Nothing comes back by itself" : safe(i) ? `Comes back from ${i.self.destination}, with the recovery kit` : "May not come back: see what needs you",
      missing: i.self ? `Docktrine's last seconds.${i.uses.images?.[0] === "gateway" ? " Images are built or pushed again" : ""}` : "All settings, secrets and apps",
    });
    if (i.cluster) list.push({
      what: "The whole cluster", note: "every copy in it at once", level: !i.cluster.outside ? "bad" : i.cluster.outside.level,
      text: i.cluster.outside ? `Comes back from ${i.cluster.outside.to}` : "Nothing comes back: there is no copy outside", missing: i.cluster.outside ? `The last ${i.cluster.outside.behind}` : "Everything in it",
    });
    if (outside) list.push({ what: outside.name, note: "the outside S3 itself", level: "ok", text: "Nothing stops. Older backups that are only there are gone", missing: "Nothing that's in use" });
    return list;
  });

  let kept = $derived.by(() => {
    const u = i.uses, place = (list?: string[]) => (list?.length ? names(list.map((p) => (p === OWN ? "each app's node" : p))) : "");
    const streams = live.filter((a) => a.sqlite), newestOf = live.map(newest).filter(Boolean).map((b) => b.at).sort();
    return [
      { what: "Docktrine's own database", href: "#/storage/docktrine", place: place(u.self), newest: i.self ? timeAgo(i.self.sent_at) : "", sealed: !!i.self, none: "no copy" },
      { what: "Backups of volumes", href: "#/storage/backups", place: place(u.backups), newest: newestOf.length ? `oldest of them ${timeAgo(newestOf[0])}` : "", sealed: true, clear: "not on the app's node" },
      { what: "SQLite files", href: "#/storage/sqlite", place: streams.length ? place(u.streams) : "", newest: streams.length ? timeAgo(streams.map((a) => worst(a).sent_at ?? "").sort()[0]) : "", sealed: true, none: "no app uses it" },
      { what: "Snapshots of PostgreSQL", href: "#/databases", place: place(u.databases), newest: u.databases ? "1m ago" : "", sealed: true, none: "on each database's node" },
      { what: "Images", href: "#/registry", place: place(u.images), newest: "", sealed: i.destinations.find((d) => d.name === u.images?.[0])?.kind === "s3" },
      ...(i.buckets.length ? [{ what: "Buckets of apps", href: "#/storage/buckets", place: names([...new Set(i.buckets.map((b) => b.destination))]), newest: "", sealed: false }] : []),
    ] as { what: string; href: string; place: string; newest: string; sealed: boolean; none?: string; clear?: string }[];
  });
</script>

<div class="space-y-8">
  <Summary>
    <Readout id="own" label="Docktrine's copy" value={!i.self ? "None" : safe(i) ? "Safe" : "Not safe"} tone={!i.self || broken(i) ? "text-destructive" : safe(i) ? "" : "text-warning"} href="#/storage/docktrine" />
    <Readout id="alone" label="Apps at risk" value={alone.length} of="of {live.length}" tone={alone.length ? "text-warning" : ""} href="#/storage/backups" />
    <Readout id="stored" label="Stored" value={bytes(stored)} href="#/storage/destinations" />
    {#if i.cluster}<Readout id="full" label="Cluster full in" value={i.cluster.full_in ?? ""} of={i.cluster.full_in ? "days" : "not soon"} href="#/storage/cluster" />
    {:else}<Readout id="sqlite" label="SQLite apps" value={live.filter((a) => a.sqlite).length} href="#/storage/sqlite" />{/if}
  </Summary>

  {#if items.length}<Section title="Needs you"><Items {items} /></Section>{/if}

  {#if !i.shut}<Section title="If you lose…">
    {#snippet lead()}What would come back today, going by copies that were checked.{/snippet}
    <Table columns={[{ id: "what", label: "What's lost" }, { id: "back", label: "Then" }, { id: "missing", label: "Missing at most" }]} data-testid="losses">
      {#each losses as l (l.what)}
        <tr>
          <Cell col="what"><span class="font-medium">{l.what}</span><span class="block text-[12px] font-normal text-muted-foreground">{l.note}</span></Cell>
          <Cell col="back"><State level={l.level} text={l.text} /></Cell>
          <Cell col="missing" class="text-muted-foreground">{l.missing}</Cell>
        </tr>
      {/each}
    </Table>
  </Section>{/if}

  <Section title="What is kept where">
    <Table columns={[{ id: "what", label: "What" }, { id: "in", label: "Kept in" }, { id: "newest", label: "Newest copy" }, { id: "sealed", label: "Encrypted" }]} data-testid="kept">
      {#each kept as k (k.what)}
        <tr class="group relative">
          <Cell col="what"><a href={k.href} class="font-medium group-hover:text-link after:absolute after:inset-0">{k.what}</a></Cell>
          <Cell col="in">{#if k.place}{k.place}{:else}<span class="text-muted-foreground">{k.none}</span>{/if}</Cell>
          <Cell col="newest" class="text-muted-foreground">{k.newest}</Cell>
          <Cell col="sealed" class="text-muted-foreground">{!k.place ? "" : k.sealed ? `yes${k.clear ? `, ${k.clear}` : ""}` : "no"}</Cell>
        </tr>
      {/each}
    </Table>
    <p class="hint">Images are encrypted only in outside S3. Apps read and write their buckets themselves, so those aren't, except for the cluster's copy outside. Neither are the disks that the data comes from.</p>
  </Section>
</div>
