<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type RegistryOverview, type RegistryRepo, type RegistryTag } from "$lib/api";
  import { bytes, timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { can, canEverywhere, me } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import { Copy, Check, Trash2, Rocket, Sparkles, KeyRound, Package, Layers, LoaderCircle } from "lucide-svelte";

  // The repository to show, as in #/registry/shop/worker
  let { repo: wanted }: { repo?: string } = $props();

  let overview = $state<RegistryOverview | null>(null);
  let repos = $state<RegistryRepo[]>([]);
  let selected = $state<string | null>(null);
  let tags = $state<RegistryTag[]>([]);
  let loadingTags = $state(false);
  let error = $state<string | null>(null);
  let cleaning = $state(false);

  // How to push: with Docker alone, or with the CLI
  let how = $state<"docker" | "cli">("docker");
  let newKey = $state<string | null>(null);
  let creatingKey = $state(false);
  let copied = $state<string | null>(null);

  let host = $derived(overview?.host ?? "");
  let username = $derived($me?.user?.username ?? "docktrine");
  let example = $derived(selected ?? repos[0]?.name ?? "myapp");
  let canClean = $derived($canEverywhere("registry.delete"));

  onMount(load);

  async function load() {
    try {
      const [o, r] = await Promise.all([api.registry.get(), api.registry.repos().catch(() => [] as RegistryRepo[])]);
      overview = o;
      repos = r;
      error = null;
      const pick = wanted && r.some((x) => x.name === wanted) ? wanted : selected ?? r[0]?.name ?? null;
      if (pick) await select(pick, false);
      else tags = [];
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the registry";
    }
  }

  async function select(name: string, updateHash = true) {
    selected = name;
    if (updateHash) history.replaceState(history.state, "", `#/registry/${name}`);
    loadingTags = true;
    try {
      tags = await api.registry.tags(name);
    } catch (e) {
      tags = [];
      toast(e instanceof ApiError ? e.message : "Couldn't load the tags", "error");
    } finally {
      loadingTags = false;
    }
  }

  async function copy(text: string, id: string) {
    try {
      await navigator.clipboard.writeText(text);
      copied = id;
      setTimeout(() => copied === id && (copied = null), 2000);
    } catch {
      // Clipboard blocked; the text stays selectable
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

  async function createKey() {
    creatingKey = true;
    try {
      const key = await api.keys.create(`docker ${new Date().toISOString().slice(0, 16).replace("T", " ")}`);
      newKey = key.key;
      how = "docker";
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't create a key", "error");
    } finally {
      creatingKey = false;
    }
  }

  let dockerSteps = $derived(
    [
      newKey
        ? `echo ${newKey} | docker login ${host} -u ${username} --password-stdin`
        : `docker login ${host} -u ${username}    # password: an API key`,
      `docker tag ${example} ${host}/${example}:1.0`,
      `docker push ${host}/${example}:1.0`,
    ].join("\n")
  );
  let cliSteps = $derived(
    [
      `docktrine registry    # logs Docker in`,
      `docker push ${host}/${example}:1.0`,
      ``,
      `# Or build, push and deploy from docktrine.yaml in one go:`,
      `docktrine deploy prod`,
    ].join("\n")
  );
</script>

<header class="flex flex-wrap items-end justify-between gap-4 mb-8">
  <div>
    <h1 class="page-title">Registry</h1>
    <p class="text-muted-foreground mt-1.5">
      Your own images, kept by Docktrine{#if host}{" at "}<span class="font-mono text-[14px] text-foreground">{host}</span>{/if}{#if overview?.public_url_set}, behind the same certificate as this page{/if}.
    </p>
  </div>
  {#if canClean && overview?.usage}
    <Button variant="outline" onclick={clean} disabled={cleaning}>
      {#if cleaning}<LoaderCircle class="animate-spin" /> Cleaning up…{:else}<Sparkles /> Clean up{/if}
    </Button>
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

  <!-- Readouts -->
  <div class="riveted px-3 sm:px-4 py-2 grid grid-cols-2 sm:flex sm:divide-x mb-8">
    {@render readout("Repositories", String(overview.repositories ?? 0))}
    {@render readout("Tags", String(overview.tags ?? 0))}
    {@render readout("Stored", bytes(overview.usage?.bytes))}
    {@render readout("Unused", bytes(overview.usage?.unused), canClean && !!overview.usage?.unused)}
  </div>

  <div class="grid lg:grid-cols-[16rem_minmax(0,1fr)] gap-8">
    <!-- Repositories -->
    <nav aria-label="Repositories">
      <h2 class="section-title mb-3">Repositories</h2>
      {#if repos.length === 0}
        <p class="text-sm text-muted-foreground flex items-center gap-2.5">
          <Package class="w-4 h-4 opacity-70" /> No images yet. Push one as shown below.
        </p>
      {:else}
        <ul class="riveted py-1.5">
          {#each repos as r (r.name)}
            <li>
              <button
                class="w-full text-left px-4 py-2.5 flex items-baseline justify-between gap-3 hover:bg-plate/60
                  {selected === r.name ? 'bg-plate/80' : ''}"
                aria-current={selected === r.name ? "true" : undefined}
                onclick={() => select(r.name)}
              >
                <span class="min-w-0">
                  <span class="engraved text-[17px] block truncate {selected === r.name ? 'text-brass' : ''}">{r.name}</span>
                  <span class="text-[12.5px] text-muted-foreground">
                    {r.tags} {r.tags === 1 ? "tag" : "tags"}{#if r.pushed_at}{` · ${timeAgo(r.pushed_at)}`}{/if}
                  </span>
                </span>
                <span class="text-[12.5px] text-muted-foreground tabular-nums whitespace-nowrap">{bytes(r.size)}</span>
              </button>
            </li>
          {/each}
        </ul>
      {/if}
    </nav>

    <!-- Tags of the selected repository -->
    <section aria-label="Tags">
      {#if selected}
        <div class="flex items-baseline justify-between gap-3 mb-3">
          <h2 class="section-title truncate">{selected}</h2>
          {#if loadingTags}<LoaderCircle class="w-4 h-4 animate-spin text-muted-foreground" />{/if}
        </div>
        {#if tags.length === 0 && !loadingTags}
          <p class="text-sm text-muted-foreground">No tags. Its images are untagged; cleaning up removes them.</p>
        {:else}
          <div class="riveted overflow-x-auto">
            <table class="w-full text-sm">
              <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
                <tr class="border-b">
                  <th class="font-medium px-4 py-2.5">Tag</th>
                  <th class="font-medium px-3 py-2.5">Platforms</th>
                  <th class="font-medium px-3 py-2.5 text-right">Size</th>
                  <th class="font-medium px-3 py-2.5">Pushed</th>
                  <th class="font-medium px-3 py-2.5">Running in</th>
                  <th class="px-3 py-2.5"><span class="sr-only">Actions</span></th>
                </tr>
              </thead>
              <tbody>
                {#each tags as t (t.tag)}
                  <tr class="border-b last:border-0 align-top">
                    <td class="px-4 py-3">
                      <span class="font-mono text-[13px] font-semibold break-all">{t.tag}</span>
                      <span class="block font-mono text-[11.5px] text-muted-foreground" title={t.digest}>{t.digest.slice(7, 19)}</span>
                    </td>
                    <td class="px-3 py-3 text-[13px]">
                      {#if t.platforms.length}
                        <span class="flex items-center gap-1.5" title={t.index ? "Built for several platforms" : undefined}>
                          {#if t.index}<Layers class="w-3.5 h-3.5 text-muted-foreground shrink-0" />{/if}
                          {t.platforms.join(", ")}
                        </span>
                      {:else}<span class="text-muted-foreground">-</span>{/if}
                    </td>
                    <td class="px-3 py-3 text-right tabular-nums whitespace-nowrap text-[13px]">{bytes(t.size)}</td>
                    <td class="px-3 py-3 text-[13px] whitespace-nowrap" title={new Date(t.pushed_at).toLocaleString()}>
                      {timeAgo(t.pushed_at)}
                      <span class="block text-muted-foreground">{t.pushed_by || "-"}</span>
                    </td>
                    <td class="px-3 py-3 text-[13px]">
                      {#each t.used_by as env}
                        {@const [a, e] = env.split("/")}
                        <a href="#/apps/{encodeURIComponent(a)}/{encodeURIComponent(e)}" class="block text-link hover:underline">{env}</a>
                      {:else}<span class="text-muted-foreground">-</span>{/each}
                    </td>
                    <td class="px-3 py-2.5">
                      <div class="flex items-center justify-end gap-1">
                        <Button size="icon" variant="ghost" class="h-8 w-8" title="Copy {t.image}" aria-label="Copy the image name" onclick={() => copy(t.image, t.image)}>
                          {#if copied === t.image}<Check />{:else}<Copy />{/if}
                        </Button>
                        {#if $can("apps.deploy")}
                          <a href="#/launch/image/{encodeURIComponent(t.image)}" title="Launch {t.image}" aria-label="Launch this image"
                            class="h-8 w-8 grid place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground [&_svg]:size-4">
                            <Rocket />
                          </a>
                        {/if}
                        {#if $can("registry.delete", { app: selected.split("/")[0] })}
                          <Button size="icon" variant="ghost" class="h-8 w-8 hover:text-destructive" title="Delete {t.repo}:{t.tag}" aria-label="Delete this tag" onclick={() => remove(t)}>
                            <Trash2 />
                          </Button>
                        {/if}
                      </div>
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      {/if}

      <!-- How to push -->
      <div class="mt-10">
        <div class="flex flex-wrap items-end justify-between gap-3 mb-3">
          <h2 class="section-title">Push an image</h2>
          <div class="flex gap-1 text-sm" role="tablist">
            {#each [["docker", "Docker"], ["cli", "Docktrine CLI"]] as [id, label]}
              <button role="tab" aria-selected={how === id}
                class="h-8 px-3 rounded-md {how === id ? 'bg-plate font-semibold' : 'text-muted-foreground hover:bg-muted'}"
                onclick={() => (how = id as "docker" | "cli")}>{label}</button>
            {/each}
          </div>
        </div>
        <div class="relative">
          <pre class="terminal rounded-lg p-4 pr-24 overflow-x-auto whitespace-pre">{how === "docker" ? dockerSteps : cliSteps}</pre>
          <Button size="sm" variant="secondary" class="absolute top-3 right-3" onclick={() => copy(how === "docker" ? dockerSteps : cliSteps, "steps")}>
            {#if copied === "steps"}<Check /> Copied{:else}<Copy /> Copy{/if}
          </Button>
        </div>
        {#if how === "docker"}
          <p class="hint">
            {#if newKey}
              That's a new API key, shown only this once. Docker keeps it after logging in; revoke it under
              <a href="#/account" class="text-link hover:underline">Account</a> when you no longer need it.
            {:else}
              Log in with an API key as the password, not your Docktrine password.
              {#if $me?.user}
                <button class="text-link hover:underline inline-flex items-center gap-1" onclick={createKey} disabled={creatingKey}>
                  <KeyRound class="w-3.5 h-3.5" />{creatingKey ? "Creating…" : "Create a key for Docker"}
                </button>
              {/if}
            {/if}
            {#if overview?.public_url_set}No <code>insecure-registries</code> needed: it is served over HTTPS at Docktrine's own address.{:else}Docker allows plain HTTP to <code>localhost</code>, so nothing else to set up here.{/if}
          </p>
        {:else}
          <p class="hint">
            <code>docktrine registry</code> logs Docker in with your CLI's API key. <code>docktrine deploy</code> does it
            by itself the first time. Images named <span class="font-mono">{host}/&lt;app&gt;</span> or
            <span class="font-mono">{host}/&lt;app&gt;/&lt;anything&gt;</span> belong to that app: whoever can push to the app can push them.
          </p>
        {/if}
      </div>
    </section>
  </div>
{/if}

{#snippet readout(label: string, value: string, attention = false)}
  <div class="flex-1 min-w-0 px-3 sm:px-5 pt-2.5 pb-3">
    <span class="block text-[11px] uppercase tracking-[0.12em] font-medium whitespace-nowrap {attention ? 'text-brass' : 'text-muted-foreground'}">{label}</span>
    <span class="block font-slab font-bold text-[1.6rem] leading-tight tabular-nums">{value}</span>
  </div>
{/snippet}
