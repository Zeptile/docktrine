<script lang="ts">
  // The Firewall page's Vulnerable images: each environment one sees with
  // its counts, and the findings to fix now across them.
  import { onMount } from "svelte";
  import { api, ApiError, type FindingsOverview } from "$lib/api";
  import Alert from "../ui/Alert.svelte";
  import Loading from "../ui/Loading.svelte";
  import ScannerPanel from "./ScannerPanel.svelte";
  import FindingsTable from "./FindingsTable.svelte";
  import { feedsLine } from "./util";
  import AppIcon from "../ui/AppIcon.svelte";

  let data = $state<FindingsOverview | null>(null);
  let error = $state<string | null>(null);
  async function load() {
    try {
      data = await api.firewall.findings({ alerting: true, limit: 50 });
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the findings";
    }
  }
  onMount(load);
</script>

{#if !data}
  {#if error}<Alert>{error}</Alert>{:else}<Loading label="Loading findings" />{/if}
{:else if !data.scanning}
  <p class="text-sm text-muted-foreground">Image scanning is off on this install (DOCKTRINE_IMAGE_SCANNING, or no built-in registry), so there are no findings.</p>
{:else}
  <section class="mb-8" aria-labelledby="fw-findings-title">
    <h2 class="section-title mb-1" id="fw-findings-title">Vulnerable images</h2>
    <p class="text-sm text-muted-foreground mb-3">
      CVEs in the images environments run, from the scans of Docktrine's registry. A virtual patch blocks some exploits at the edge;
      the fix is an updated image.
    </p>
    {#if data.scanner}<ScannerPanel scanner={data.scanner} onchange={load} />{/if}
    {#if !data.environments.length}
      <p class="text-sm text-muted-foreground">No environment's images are read yet.</p>
    {:else}
      <div class="riveted overflow-x-auto relative mb-4">
        <table class="w-full text-[13px]" data-testid="findings-envs">
          <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
            <tr class="border-b">
              <th class="font-medium px-4 py-2.5">Environment</th>
              <th class="font-medium px-3 py-2.5 text-right">Critical</th>
              <th class="font-medium px-3 py-2.5 text-right">High</th>
              <th class="font-medium px-3 py-2.5 text-right">Exploited</th>
              <th class="font-medium px-3 py-2.5 text-right">To fix now</th>
              <th class="font-medium px-3 py-2.5 text-right">Patched</th>
            </tr>
          </thead>
          <tbody>
            {#each data.environments as e (e.app + "/" + e.env)}
              <tr class="border-b last:border-0" data-testid="findings-env" data-env="{e.app}/{e.env}">
                <td class="px-4 py-2">
                  <a class="text-link hover:underline" href="#/apps/{encodeURIComponent(e.app)}/{encodeURIComponent(e.env)}/vulnerabilities"><AppIcon app="{e.app}/{e.env}" class="inline size-4 -mt-0.5 mr-1.5 text-brass" />{e.app}/{e.env}</a>
                  <span class="block text-[12px] text-muted-foreground">{e.scanned} of {e.images} {e.images === 1 ? "image" : "images"} scanned</span>
                </td>
                <td class="px-3 py-2 text-right tabular-nums {e.counts.critical ? 'text-destructive' : 'text-muted-foreground'}">{e.counts.critical}</td>
                <td class="px-3 py-2 text-right tabular-nums {e.counts.high ? '' : 'text-muted-foreground'}">{e.counts.high}</td>
                <td class="px-3 py-2 text-right tabular-nums {e.counts.exploited ? 'text-destructive font-semibold' : 'text-muted-foreground'}">{e.counts.exploited}</td>
                <td class="px-3 py-2 text-right tabular-nums {e.counts.alerting ? 'font-semibold' : 'text-muted-foreground'}">{e.counts.alerting}</td>
                <td class="px-3 py-2 text-right tabular-nums text-muted-foreground">{e.counts.patched}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
      {#if data.findings.length}
        <h3 class="text-sm font-medium mb-2">To fix now: critical or exploited, with a fix</h3>
        <FindingsTable findings={data.findings} showEnv />
        {#if data.more}<p class="text-[13px] text-muted-foreground mt-2">{data.more} more on the environments' pages.</p>{/if}
      {/if}
    {/if}
    <p class="text-[13px] text-muted-foreground mt-3">{feedsLine(data)}</p>
  </section>
{/if}
