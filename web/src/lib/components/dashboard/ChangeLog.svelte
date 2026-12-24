<script lang="ts">
  // What changed in each release: the notes built into the server, and those
  // of the releases an update would install
  import { api, ApiError, type Changelog, type ReleaseNotes } from "$lib/api";
  import { inline } from "$lib/changelog";
  import { REPO } from "$lib/docs";
  import Alert from "../ui/Alert.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Loading from "../ui/Loading.svelte";
  import { ExternalLink } from "lucide-svelte";

  let { open, onclose }: { open: boolean; onclose: () => void } = $props();

  let log = $state<Changelog | null>(null);
  let error = $state<string | null>(null);

  // Read again each time it's opened: an update may have come out since
  $effect(() => {
    if (!open) return;
    api.changelog().then(
      (l) => ((log = l), (error = null)),
      (e) => (error = e instanceof ApiError ? e.message : "Couldn't load the change log"),
    );
  });

  // The date alone, whatever the time zone
  const day = (d: string) =>
    new Date(`${d}T00:00:00Z`).toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric", timeZone: "UTC" });
</script>

{#snippet release(r: ReleaseNotes, state: "available" | "running" | "")}
  <article class="border-b last:border-0 pb-7 mb-7 last:pb-0 last:mb-0" aria-labelledby="release-{r.version}">
    <h3 id="release-{r.version}" class="font-slab text-lg font-bold leading-snug">
      <span class="font-mono text-[0.95em] font-medium">{r.version}</span>{#if r.title}<span class="ml-2.5">{r.title}</span>{/if}
    </h3>
    <p class="text-[13px] text-muted-foreground mt-0.5 flex flex-wrap items-center gap-x-1.5">
      {day(r.date)}
      {#if state}
        <span aria-hidden="true">·</span>
        <span class="inline-flex items-center gap-1.5 text-foreground">
          <span class="light {state === 'running' ? 'light-live' : 'light-deploying !animate-none'} !w-2 !h-2"></span>
          {state === "running" ? "Running now" : "Not installed yet"}
        </span>
      {/if}
    </p>
    {#each r.sections as s}
      <h4 class="mt-5 mb-2 text-[13px] font-semibold text-brass">{s.title}</h4>
      <ul class="list-disc pl-5 space-y-1.5 text-sm marker:text-muted-foreground">
        {#each s.items as item}
          <li class="break-words">
            {#each inline(item) as p}{#if p.kind === "bold"}<strong class="font-semibold">{p.text}</strong>{:else if p.kind === "code"}<code>{p.text}</code>{:else if p.kind === "link"}<a class="text-link hover:underline" href={p.href} target="_blank" rel="noopener">{p.text}</a>{:else}{p.text}{/if}{/each}
          </li>
        {/each}
      </ul>
    {/each}
  </article>
{/snippet}

<Drawer {open} {onclose} title="Change log" subtitle={log ? `This is Docktrine ${log.current}` : "What changed in each release"}>
  {#if error}
    <Alert kind="error">{error}</Alert>
  {:else if !log}
    <Loading label="Loading the change log" />
  {:else}
    {#if log.newer_error}<p class="mb-6 text-[13px] text-muted-foreground">{log.newer_error}</p>{/if}
    {#each log.newer as r (r.version)}{@render release(r, "available")}{/each}
    {#each log.releases as r (r.version)}{@render release(r, r.version === log.current ? "running" : "")}{/each}
  {/if}
  {#snippet footer()}
    <a class="inline-flex items-center gap-1.5 text-[13px] text-link hover:underline" href="{REPO}/releases" target="_blank" rel="noopener">
      All releases on GitHub <ExternalLink class="w-3.5 h-3.5" />
    </a>
  {/snippet}
</Drawer>
