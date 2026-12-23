<script lang="ts">
  // An environment's Vulnerabilities tab: the images it runs, their scans,
  // and what was found in them.
  import { onMount } from "svelte";
  import { api, ApiError, type EnvFindings, type FindingFilter } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import Alert from "../ui/Alert.svelte";
  import Loading from "../ui/Loading.svelte";
  import FindingsTable from "./FindingsTable.svelte";
  import HoldPanel from "./HoldPanel.svelte";
  import ScannerPanel from "./ScannerPanel.svelte";
  import { countsLine, feedsLine } from "./util";
  import AppIcon from "../ui/AppIcon.svelte";

  let { app, env, server }: { app: string; env: string; server?: string } = $props();

  let data = $state<EnvFindings | null>(null);
  // What the deploy hold is about, whatever the filter shows
  let alerting = $state<EnvFindings | null>(null);
  let error = $state<string | null>(null);
  let show = $state<"all" | "exploited" | "fixable" | "high">("all");
  let limit = $state(50);

  async function load() {
    const f: FindingFilter = { limit };
    if (show === "exploited") f.exploited = true;
    if (show === "fixable") f.fixable = true;
    if (show === "high") f.severity = "HIGH";
    try {
      [data, alerting] = await Promise.all([
        api.apps.findings(app, env, f),
        api.apps.findings(app, env, { alerting: true, limit: 0 }),
      ]);
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the findings";
    }
  }
  onMount(load);

  function imageState(img: EnvFindings["images"][number]): string {
    if (!img.digest) return "not in Docktrine's registry, so not scanned";
    if (!img.scan?.scanned_at) return img.scan?.error ? `scan failed: ${img.scan.error}` : "not scanned yet";
    return `scanned ${timeAgo(img.scan.scanned_at)}`;
  }
</script>

{#if error}
  <Alert>{error}</Alert>
{:else if !data}
  <Loading label="Loading findings" />
{:else if !data.scanning}
  <p class="text-sm text-muted-foreground">Image scanning is off on this install, so there are no findings.</p>
{:else}
  <HoldPanel {app} {env} {server} hold={data.hold} alerting={alerting?.findings ?? []} onchange={load} />

  <section class="mb-8" aria-labelledby="vuln-images-title">
    <h2 class="section-title mb-3" id="vuln-images-title">Images</h2>
    {#if data.scanner}<ScannerPanel scanner={data.scanner} onchange={load} />{/if}
    {#if !data.images.length}
      <p class="text-sm text-muted-foreground">Not read yet: Docktrine reads which images an environment runs a few minutes after a deploy.</p>
    {:else}
      <ul class="riveted divide-y text-[13px]" data-testid="finding-images">
        {#each data.images as img}
          <li class="px-4 py-2 flex flex-wrap items-baseline justify-between gap-x-4">
            <span><AppIcon image={img.image} service={img.service} class="inline size-3.5 -mt-0.5 mr-1.5 text-muted-foreground" />{#if img.service}<span class="font-medium">{img.service}</span>&nbsp;·&nbsp;{/if}<span class="font-mono">{img.image}</span></span>
            <span class="text-muted-foreground">
              {imageState(img)}{#if img.scan?.scanned_at}: {img.scan.critical} critical, {img.scan.high} high{/if}
            </span>
          </li>
        {/each}
      </ul>
    {/if}
  </section>

  <section aria-labelledby="vuln-findings-title">
    <div class="flex flex-wrap items-baseline justify-between gap-3 mb-3">
      <h2 class="section-title" id="vuln-findings-title">Vulnerabilities</h2>
      <label class="text-sm text-muted-foreground flex items-center gap-2">
        Show
        <select class="input h-8 py-0 text-sm w-auto" bind:value={show} onchange={load} data-testid="findings-filter">
          <option value="all">all</option>
          <option value="exploited">exploited in the wild</option>
          <option value="fixable">with a fix</option>
          <option value="high">high and critical</option>
        </select>
      </label>
    </div>
    <p class="text-sm mb-3" data-testid="findings-summary">
      {countsLine(data.counts)}.
      {#if data.counts.exploited}<span class="text-destructive font-medium">{data.counts.exploited} exploited in the wild.</span>{/if}
      {#if data.counts.alerting}Deploying with updated images fixes {data.counts.alerting === 1 ? "the critical or exploited one" : `${data.counts.alerting} critical or exploited ones`}.{/if}
    </p>
    {#if data.findings.length}
      <FindingsTable findings={data.findings} />
      {#if data.more}
        <p class="text-[13px] text-muted-foreground mt-3">{data.more.toLocaleString()} more. <button class="text-link hover:underline" onclick={() => { limit = 0; load(); }}>Show all</button></p>
      {/if}
    {:else}
      <p class="text-sm text-muted-foreground">None{show === "all" ? "" : " that match"}.</p>
    {/if}
    <p class="text-[13px] text-muted-foreground mt-3">{feedsLine(data)}</p>
  </section>
{/if}
