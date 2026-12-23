<script lang="ts">
  // The Registry page: #/registry[/<repository>]. What's stored, where the
  // image scanner stands, and each repository's tags; a search looks
  // through all of them.
  import { onMount } from "svelte";
  import { api, ApiError, type RegistryOverview, type RegistryRepo, type RegistryTag } from "$lib/api";
  import { bytes, timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { canEverywhere } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Drawer from "./ui/Drawer.svelte";
  import Loading from "./ui/Loading.svelte";
  import ScannerPanel from "./findings/ScannerPanel.svelte";
  import PushGuide from "./registry/PushGuide.svelte";
  import TagTable from "./registry/TagTable.svelte";
  import { matchTags, sortTags } from "./registry/util";
  import { Sparkles, LoaderCircle, Search, Upload } from "lucide-svelte";
  import AppIcon from "./ui/AppIcon.svelte";

  // The repository to show, as in #/registry/shop/worker
  let { repo: wanted }: { repo?: string } = $props();

  let overview = $state<RegistryOverview | null>(null);
  let repos = $state<RegistryRepo[]>([]);
  let tags = $state<RegistryTag[]>([]);
  let error = $state<string | null>(null);
  let cleaning = $state(false);
  let pushing = $state(false);
  let query = $state("");

  let host = $derived(overview?.host ?? "");
  let canClean = $derived($canEverywhere("registry.delete"));
  let selected = $derived(repos.find((r) => r.name === wanted) ?? repos[0]);
  let searching = $derived(query.trim() !== "");
  let shown = $derived(sortTags(searching ? matchTags(tags, query) : tags.filter((t) => t.repo === selected?.name)));
  let runningIn = $derived(new Set(tags.filter((t) => t.used_by.length).map((t) => t.repo)));
  let last = $derived(overview?.recent_pushes?.[0]);
  let stored = $derived(overview?.usage?.bytes ?? 0);
  let unused = $derived(overview?.usage?.unused ?? 0);

  onMount(load);

  async function load() {
    try {
      const o = await api.registry.get();
      if (o.enabled) [repos, tags] = await Promise.all([api.registry.repos(), api.registry.tags()]);
      overview = o;
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the registry";
    }
  }

  async function remove(t: RegistryTag) {
    const running = t.used_by.length
      ? ` It is running in ${t.used_by.join(", ")}: those keep running, but can't be redeployed from this tag.`
      : "";
    const ok = await confirmAction({
      title: `Delete ${t.repo}:${t.tag}?`,
      message: `Anyone pulling ${t.image} will get “not found”.${running} The space is freed when you clean up.`,
      confirmLabel: "Delete tag",
      danger: true,
    });
    if (!ok) return;
    try {
      const res = await api.registry.deleteTag(t.repo, t.tag);
      toast(res.message);
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't delete the tag", "error");
    }
  }

  async function clean() {
    const ok = await confirmAction({
      title: "Free unused space?",
      message:
        "This removes layers no image uses, uploads that never finished, and images no tag points to any more, such as what latest pointed to before the last push. Images an environment runs, and anything pushed in the last hour, are kept.",
      confirmLabel: "Clean up",
    });
    if (!ok) return;
    cleaning = true;
    try {
      const res = await api.registry.gc();
      toast(res.bytes ? `Freed ${bytes(res.bytes)}` : "Nothing to free");
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't clean up", "error");
    } finally {
      cleaning = false;
    }
  }

  const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;
</script>

<header class="flex flex-wrap items-end justify-between gap-4 mb-6">
  <div class="min-w-0">
    <h1 class="page-title">Registry</h1>
    <p class="text-muted-foreground mt-1.5">
      Your own images, kept by Docktrine{#if host}{" at "}<span class="font-mono text-[14px] text-foreground break-all">{host}</span>{/if}.
    </p>
  </div>
  {#if overview?.enabled && repos.length}
    <Button onclick={() => (pushing = true)} data-testid="push"><Upload /> Push an image</Button>
  {/if}
</header>

{#if error}
  <Alert class="mb-6">{error}</Alert>
{/if}

{#if !overview}
  {#if !error}<Loading label="Loading the registry" />{/if}
{:else if !overview.enabled}
  <Alert class="mb-6">
    The built-in registry is turned off on this server (<code>DOCKTRINE_BUILTIN_REGISTRY=false</code>).
    {#if overview.external}Deploys push to <span class="font-mono">{overview.external}</span>.{/if}
  </Alert>
{:else}
  {#if overview.external}
    <p class="mb-6 text-sm text-muted-foreground border-l-[3px] border-brass pl-3">
      <code>docktrine deploy</code> pushes to <span class="font-mono text-foreground">{overview.external}</span>
      (<code>DOCKTRINE_REGISTRY</code>) on this server. This registry works all the same; unset that to make it the default.
    </p>
  {/if}
  {#if !overview.public_url_set}
    <p class="mb-6 text-sm text-muted-foreground border-l-[3px] border-brass pl-3">
      <code>DOCKTRINE_URL</code> isn't set, so images are named after the address you opened Docktrine at, and nodes can only
      pull them from this machine. Set it to Docktrine's public HTTPS address so every machine can push and pull.
    </p>
  {/if}

  {#if !repos.length}
    <section class="riveted px-5 sm:px-8 py-7 max-w-3xl" aria-labelledby="first-push" data-testid="registry-empty">
      <h2 class="section-title" id="first-push">Push your first image</h2>
      <p class="text-sm text-muted-foreground mt-1 mb-5">It shows up here, ready to launch on any of your nodes.</p>
      <PushGuide {overview} example="myapp" />
    </section>
  {:else}
    <!-- What's stored, and how much of it could go -->
    <div class="riveted mb-6 grid lg:grid-cols-[minmax(0,1fr)_auto] lg:divide-x" data-testid="storage">
      <div class="px-5 sm:px-6 py-4 flex flex-wrap items-center gap-x-6 gap-y-3">
        <div class="grow basis-64 min-w-0">
          <p class="flex flex-wrap items-baseline gap-x-2.5">
            <span class="font-slab font-bold text-[1.6rem] leading-tight tabular-nums">{bytes(stored)}</span>
            <span class="text-sm text-muted-foreground">stored{#if unused}, <span class="text-brass font-medium">{bytes(unused)} unused</span>{/if}</span>
          </p>
          <div class="mt-2 h-2 rounded-full bg-muted overflow-hidden flex" aria-hidden="true">
            <span class="h-full bg-success/70" style="width:{stored ? ((stored - unused) / stored) * 100 : 0}%"></span>
            <span class="h-full bg-brass" style="width:{stored ? (unused / stored) * 100 : 0}%"></span>
          </div>
        </div>
        {#if canClean}
          <Button size="sm" variant="outline" onclick={clean} disabled={cleaning} data-testid="clean">
            {#if cleaning}<LoaderCircle class="animate-spin" /> Cleaning up…{:else}<Sparkles /> Clean up{/if}
          </Button>
        {/if}
      </div>
      <div class="px-5 sm:px-6 py-4 border-t lg:border-t-0 text-sm flex flex-col justify-center gap-1">
        <p>{plural(overview.repositories ?? repos.length, "repository", "repositories")}, {plural(overview.tags ?? tags.length, "tag", "tags")}</p>
        {#if last}
          <p class="text-muted-foreground">
            Last push <a href="#/registry/{last.repo}" class="text-link hover:underline font-mono text-[13px] break-all" title={last.image} onclick={() => (query = "")}>{last.repo}:{last.tag.length > 20 ? `${last.tag.slice(0, 20)}…` : last.tag}</a> {timeAgo(last.pushed_at)}
          </p>
        {/if}
      </div>
    </div>

    {#if overview.scanner}<ScannerPanel scanner={overview.scanner} onchange={load} />{/if}

    <div class="relative mb-5">
      <Search class="absolute left-3 top-3 size-4 text-muted-foreground pointer-events-none" />
      <input class="input !pl-9" type="search" bind:value={query} placeholder="Search every repository: a tag, digest, person or environment" aria-label="Search tags" data-testid="search" />
    </div>

    {#if searching}
      <section aria-label="Search results">
        <h2 class="section-title mb-3" aria-live="polite">{plural(shown.length, "tag matches", "tags match")}</h2>
        {#if shown.length}
          <TagTable tags={shown} showRepo scanning={!!overview.scanner} ondelete={remove} />
        {:else}
          <p class="text-sm text-muted-foreground">
            Nothing here is called that. <button class="text-link hover:underline" onclick={() => (query = "")}>Clear the search</button>
          </p>
        {/if}
      </section>
    {:else}
      <div class="grid lg:grid-cols-[16rem_minmax(0,1fr)] gap-x-8 gap-y-5">
        <!-- Repositories: a list beside the tags, a select above them on phones -->
        <select class="input lg:hidden" aria-label="Repository" value={selected?.name} onchange={(e) => (location.hash = `#/registry/${e.currentTarget.value}`)}>
          {#each repos as r (r.name)}<option value={r.name}>{r.name} ({plural(r.tags, "tag", "tags")})</option>{/each}
        </select>
        <nav class="hidden lg:block" aria-label="Repositories">
          <h2 class="section-title mb-3">Repositories</h2>
          <ul class="riveted py-1.5">
            {#each repos as r (r.name)}
              {@const on = selected?.name === r.name}
              <li>
                <a href="#/registry/{r.name}" aria-current={on ? "page" : undefined} data-testid="repo"
                  class="relative px-4 py-2.5 flex items-start gap-3 hover:bg-plate/60 {on ? 'bg-plate/80' : ''}">
                  {#if on}<span class="absolute inset-y-0 left-0 w-[3px] bg-brass"></span>{/if}
                  <span class="light {runningIn.has(r.name) ? 'light-live' : 'light-off'} !w-2 !h-2 mt-2" title={runningIn.has(r.name) ? "Running somewhere" : "Not running"}></span>
                  <span class="min-w-0 grow">
                    <span class="engraved text-[16px] block truncate" title={r.name}><AppIcon image={r.name} class="inline size-4 -mt-1 mr-1.5 text-brass" />{r.name}</span>
                    <span class="flex justify-between gap-2 text-[12.5px] text-muted-foreground tabular-nums">
                      <span class="truncate">{plural(r.tags, "tag", "tags")}{#if r.pushed_at}{` · ${timeAgo(r.pushed_at)}`}{/if}</span>
                      <span class="whitespace-nowrap">{bytes(r.size)}</span>
                    </span>
                  </span>
                </a>
              </li>
            {/each}
          </ul>
        </nav>

        <section class="min-w-0" aria-label="Tags">
          <h2 class="section-title truncate mb-3 hidden lg:block">{selected?.name}</h2>
          {#if shown.length}
            {#key selected?.name}
              <TagTable tags={shown} scanning={!!overview.scanner} ondelete={remove} />
            {/key}
          {:else}
            <p class="text-sm text-muted-foreground">No tags. Its images are untagged; cleaning up removes them.</p>
          {/if}
        </section>
      </div>
    {/if}

    <Drawer open={pushing} title="Push an image" subtitle="To {host}" onclose={() => (pushing = false)}>
      <PushGuide {overview} example={selected?.name ?? "myapp"} />
    </Drawer>
  {/if}
{/if}
