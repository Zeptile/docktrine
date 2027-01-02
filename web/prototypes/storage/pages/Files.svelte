<script lang="ts">
  // A bucket's files, a folder at a time
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import SearchBox from "$lib/components/ui/SearchBox.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { confirmAction } from "$lib/confirm";
  import { copy } from "$lib/copy";
  import { moment } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Copy, Download, File as FileIcon, Folder, FolderOpen, Upload as UploadIcon } from "lucide-svelte";
  import type { Bucket, Upload } from "../model";
  import { enc, go, may, now, plural } from "../store.svelte";
  import Crumbs from "../ui/Crumbs.svelte";
  import Uploads from "../ui/Uploads.svelte";

  // item: folders, and last a file's name after "-"
  let { b, item, base }: { b: Bucket; item: string[]; base: string } = $props();
  const to = (path: string[]) => [base, ...path.map(enc)].join("/");
  let isFile = $derived(item.at(-2) === "-");
  let folders = $derived(isFile ? item.slice(0, -2) : item);
  let here = $derived(to(folders));
  let prefix = $derived(folders.map((f) => `${f}/`).join(""));
  let file = $derived(isFile ? b.files.find((f) => f.name === prefix + item.at(-1)) : undefined);

  let query = $state("");
  let inside = $derived(b.files.filter((f) => f.name.startsWith(prefix + query.trim())).map((f) => ({ f, rest: f.name.slice(prefix.length) })));
  let dirs = $derived([...new Set(inside.filter((x) => x.rest.includes("/")).map((x) => x.rest.split("/")[0]))]);
  let files = $derived(inside.filter((x) => !x.rest.includes("/")));
  let picked = $state<string[]>([]);
  $effect(() => { void prefix; picked = []; query = ""; });
  let allPicked = $derived(files.length > 0 && files.every((x) => picked.includes(x.f.name)));

  async function remove(names: string[]) {
    const one = names.length === 1 ? names[0].split("/").at(-1) : plural(names.length, "file");
    if (!(await confirmAction({ title: `Delete ${one}?`, message: "Apps don't find it any more. A copy outside the cluster stays for 30 days.", confirmLabel: "Delete", danger: true }))) return;
    b.count -= names.length;
    b.bytes -= b.files.filter((f) => names.includes(f.name)).reduce((n, f) => n + f.bytes, 0);
    b.files = b.files.filter((f) => !names.includes(f.name));
    picked = [];
    if (isFile) go(here);
    toast(`${one} ${names.length === 1 ? "is" : "are"} deleted`);
  }

  let uploads = $state<Upload[]>([]);
  let input = $state<HTMLInputElement>();
  let over = $state(false);
  let id = 0;
  function send(list: FileList | null) {
    const into = prefix;
    for (const f of list ?? []) {
      uploads.unshift({ id: id++, name: into + f.name, bytes: Math.max(f.size, 1), sent: 0, state: "sending" });
      const u = uploads[0];
      // Names with "broken" stop half way, to show that
      u.message = /broken/.test(f.name) ? "The connection broke. What was sent is kept" : undefined;
      tick(u);
    }
  }
  function tick(u: Upload) {
    const t = setInterval(() => {
      if (!uploads.includes(u)) return clearInterval(t);
      u.sent = Math.min(u.bytes, u.sent + u.bytes / 12);
      if (u.message && u.sent > u.bytes / 2) { u.state = "failed"; return clearInterval(t); }
      if (u.sent < u.bytes) return;
      clearInterval(t);
      u.state = "done";
      if (!b.files.some((f) => f.name === u.name)) { b.count++; b.bytes += u.bytes; b.files.push({ name: u.name, bytes: u.bytes, at: now(), type: "application/octet-stream" }); }
    }, 180);
  }
</script>

{#snippet every()}<input type="checkbox" class="accent-[rgb(var(--brass))]" aria-label="Select every file here" checked={allPicked} onchange={() => (picked = allPicked ? [] : files.map((x) => x.f.name))} />{/snippet}

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="space-y-4 rounded-lg {over ? 'outline outline-2 outline-offset-8 outline-brass' : ''}" ondragover={(e) => { if (may()) { e.preventDefault(); over = true; } }} ondragleave={() => (over = false)} ondrop={(e) => { e.preventDefault(); over = false; if (may()) send(e.dataTransfer?.files ?? null); }}>
  <div class="flex flex-wrap items-center justify-between gap-3">
    <Crumbs label="Folder" items={[{ label: b.name, href: base }, ...folders.map((f, i) => ({ label: f, href: to(folders.slice(0, i + 1)) }))]} />
    <div class="flex flex-wrap items-center gap-2 grow justify-end">
      <SearchBox bind:value={query} label="Names here that begin with" class="max-w-xs" />
      {#if may()}<Button size="sm" class="h-9" onclick={() => input?.click()}><UploadIcon /> Upload</Button><input bind:this={input} type="file" multiple class="hidden" aria-label="Files to upload" onchange={(e) => { send(e.currentTarget.files); e.currentTarget.value = ""; }} />{/if}
    </div>
  </div>
  {#if uploads.length}<Uploads {uploads} stop={(u) => (uploads = uploads.filter((x) => x.id !== u.id))} again={(u) => { u.message = undefined; u.state = "sending"; tick(u); }} />{/if}
  {#if picked.length}
    <div class="flex flex-wrap items-center gap-2 text-sm" role="status"><span class="mr-auto">{plural(picked.length, "file")} selected</span><Button size="sm" variant="outline" onclick={() => toast(`Downloading ${plural(picked.length, "file")} as one archive`)}><Download /> Download</Button><Button size="sm" variant="outline" class="text-destructive" onclick={() => remove(picked)}>Delete</Button></div>
  {/if}
  {#if dirs.length || files.length}
    <Table columns={[...(may() ? [{ id: "pick", label: "Select", class: "w-10", card: "corner" as const, head: every }] : []), { id: "name", label: "Name", title: true }, { id: "size", label: "Size", align: "right" }, { id: "at", label: "Changed" }]} data-testid="bucket-files">
      {#each dirs as f (f)}
        <tr class="group relative">{#if may()}<Cell col="pick"></Cell>{/if}<Cell col="name"><a href={to([...folders, f])} class="font-medium group-hover:text-link after:absolute after:inset-0 inline-flex items-start gap-2"><Folder class="size-4 mt-0.5 shrink-0 text-brass" aria-hidden="true" /><span class="[overflow-wrap:anywhere]">{f}</span></a></Cell><Cell col="size"></Cell><Cell col="at"></Cell></tr>
      {/each}
      {#each files as { f, rest } (f.name)}
        <tr class="group relative">{#if may()}<Cell col="pick"><input type="checkbox" class="relative z-10 accent-[rgb(var(--brass))]" aria-label="Select {rest}" value={f.name} bind:group={picked} /></Cell>{/if}<Cell col="name"><a href={to([...folders, "-", rest])} class="group-hover:text-link after:absolute after:inset-0 inline-flex items-start gap-2"><FileIcon class="size-4 mt-0.5 shrink-0 text-muted-foreground" aria-hidden="true" /><span class="[overflow-wrap:anywhere]">{rest}</span></a></Cell><Cell col="size" class="whitespace-nowrap">{bytes(f.bytes)}</Cell><Cell col="at" class="whitespace-nowrap text-muted-foreground">{timeAgo(f.at)}</Cell></tr>
      {/each}
    </Table>
  {:else if query}<Empty>Nothing here begins with that.</Empty>
  {:else}<Empty title={folders.length ? "Nothing in this folder" : "No files yet"} icon={FolderOpen}>{may() ? "Drop files here, or let a linked app write some." : "A linked app can write some."}</Empty>{/if}
</div>

<Drawer open={!!file} title={item.at(-1) ?? ""} subtitle={prefix ? `In ${prefix}` : `In ${b.name}`} onclose={() => go(here)}>
  {#if file}
    <div class="space-y-6">
      <Facts bare><Fact label="Size"><p>{bytes(file.bytes)}</p></Fact><Fact label="Type"><p class="[overflow-wrap:anywhere]">{file.type}</p></Fact><Fact label="Changed"><p>{moment(file.at)}</p></Fact><Fact label="Public"><p>{b.host ? "yes" : "no"}</p></Fact></Facts>
      {#if b.host}<div><p class="label">Public address</p><div class="flex items-start gap-2"><p class="min-w-0 flex-1 rounded-md border bg-muted/40 px-3 py-2 font-mono text-[13px] break-all select-all">https://{b.host}/{file.name}</p><Button variant="outline" onclick={() => copy(`https://${b.host}/${file!.name}`, "the address")} aria-label="Copy the address"><Copy /> Copy</Button></div></div>{/if}
      <p class="footnote">Files are only downloaded here, never opened: a page or picture from a bucket could run scripts as you.</p>
    </div>
  {/if}
  {#snippet actions()}{#if may()}<Button variant="ghost" class="mr-auto text-destructive" onclick={() => remove([file!.name])}>Delete</Button>{/if}<Button onclick={() => toast(`Downloading ${item.at(-1)}`)}><Download /> Download</Button>{/snippet}
</Drawer>
