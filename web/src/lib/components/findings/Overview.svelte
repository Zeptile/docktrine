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
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Section from "../ui/Section.svelte";
  import Table from "../ui/Table.svelte";
  import type { Column } from "../ui/table";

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

  const columns: Column[] = [
    { id: "env", label: "Environment" },
    { id: "critical", label: "Critical", align: "right" },
    { id: "high", label: "High", align: "right" },
    { id: "exploited", label: "Exploited", align: "right" },
    { id: "alerting", label: "To fix now", align: "right" },
    { id: "patched", label: "Patched", align: "right" },
  ];
</script>

{#if !data}
  {#if error}<Alert>{error}</Alert>{:else}<Loading label="Loading findings" />{/if}
{:else if !data.scanning}
  <Empty>Image scanning is off on this install (DOCKTRINE_IMAGE_SCANNING, or no built-in registry), so there are no findings.</Empty>
{:else}
  <Section title="Vulnerable images">
    {#snippet lead()}CVEs in the images environments run, from the scans of Docktrine's registry. A virtual patch blocks some exploits at the edge;
      the fix is an updated image.{/snippet}
    {#if data.scanner}<ScannerPanel scanner={data.scanner} onchange={load} />{/if}
    {#if !data.environments.length}
      <Empty>No environment's images are read yet.</Empty>
    {:else}
      <Table {columns} data-testid="findings-envs">
        {#each data.environments as e (e.app + "/" + e.env)}
          <tr data-testid="findings-env" data-env="{e.app}/{e.env}">
            <Cell col="env">
              <a class="text-link hover:underline" href="#/apps/{encodeURIComponent(e.app)}/{encodeURIComponent(e.env)}/vulnerabilities"><AppIcon app="{e.app}/{e.env}" class="inline size-4 -mt-0.5 mr-1.5 text-brass" />{e.app}/{e.env}</a>
              <span class="block text-[12px] text-muted-foreground">{e.scanned} of {e.images} {e.images === 1 ? "image" : "images"} scanned</span>
            </Cell>
            <Cell col="critical" class={e.counts.critical ? "text-destructive" : "text-muted-foreground"}>{e.counts.critical}</Cell>
            <Cell col="high" class={e.counts.high ? "" : "text-muted-foreground"}>{e.counts.high}</Cell>
            <Cell col="exploited" class={e.counts.exploited ? "text-destructive font-semibold" : "text-muted-foreground"}>{e.counts.exploited}</Cell>
            <Cell col="alerting" class={e.counts.alerting ? "font-semibold" : "text-muted-foreground"}>{e.counts.alerting}</Cell>
            <Cell col="patched" class="text-muted-foreground">{e.counts.patched}</Cell>
          </tr>
        {/each}
      </Table>
      {#if data.findings.length}
        <h3 class="text-sm font-semibold mt-6 mb-2">To fix now: critical or exploited, with a fix</h3>
        <FindingsTable findings={data.findings} showEnv />
        {#if data.more}<p class="text-[13px] text-muted-foreground mt-2">{data.more} more on the environments' pages.</p>{/if}
      {/if}
    {/if}
    <p class="text-[13px] text-muted-foreground mt-3">{feedsLine(data)}</p>
  </Section>
{/if}
