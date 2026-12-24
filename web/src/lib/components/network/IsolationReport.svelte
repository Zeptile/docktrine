<script lang="ts">
  // Who talks to whom on a node outside declared links, and the
  // docktrine.yaml lines that would declare it.
  import type { IsolationReport, IsolationTalk } from "$lib/api";
  import { ref, serviceName } from "../links/util";
  import AppIcon from "../ui/AppIcon.svelte";
  import Cell from "../ui/Cell.svelte";
  import Table from "../ui/Table.svelte";

  let { report: r, onclose }: { report: IsolationReport; onclose: () => void } = $props();

  function talkNote(t: IsolationTalk) {
    switch (t.link) {
      case "allowed":
        return `declared: connect by ${serviceName(t.provider)} to keep it`;
      case "pending":
        return "declared, pending";
      case "revoked":
        return "declared, revoked";
    }
    return "not declared";
  }
  const envHref = (r: { app: string; environment: string }) => `#/apps/${encodeURIComponent(r.app)}/${encodeURIComponent(r.environment)}`;
</script>

<div class="rounded-md bg-plate px-4 py-3.5 text-[13px] space-y-3" data-testid="isolation-report">
  <div class="flex flex-wrap items-baseline justify-between gap-2">
    <p class="font-medium">
      {#if r.seconds === 0}
        Connections couldn't be sampled
      {:else if r.talks.length === 0}
        No app talked to another outside declared links in {r.seconds} s
      {:else}
        {r.talks.length} connection{r.talks.length === 1 ? "" : "s"} outside declared links in {r.seconds} s
      {/if}
    </p>
    <button class="text-muted-foreground hover:text-foreground" onclick={onclose}>Close</button>
  </div>
  {#if r.talks.length}
    <div class="-mx-4">
      <Table bare columns={[{ id: "from", label: "From" }, { id: "to", label: "To" }, { id: "port", label: "Port" }, { id: "over", label: "Over" }, { id: "link", label: "Link" }]}>
        {#each r.talks as t}
          <tr>
            <Cell col="from"><a href={envHref(t.consumer)} class="inline-flex items-start gap-1.5 hover:underline"><AppIcon app={ref(t.consumer)} class="size-4 mt-px text-brass" />{ref(t.consumer)}</a></Cell>
            <Cell col="to"><a href={envHref(t.provider)} class="inline-flex items-start gap-1.5 hover:underline"><AppIcon app={ref(t.provider)} class="size-4 mt-px text-brass" />{ref(t.provider)}</a>{#if t.service}{" "}<span class="text-muted-foreground">({t.service})</span>{/if}</Cell>
            <Cell col="port" class="font-mono">{t.port}/{t.protocol}</Cell>
            <Cell col="over">{t.via === "route" ? `route ${t.route ?? ""}` : "shared network"}</Cell>
            <Cell col="link" class={t.link === "allowed" ? "text-muted-foreground" : "text-warning"}>{talkNote(t)}</Cell>
          </tr>
        {/each}
      </Table>
    </div>
  {/if}
  {#if r.manifest.length}
    <div>
      <p class="text-muted-foreground mb-1.5">Add these to each docktrine.yaml, then deploy:</p>
      <div class="grid gap-2">
        {#each r.manifest as m}
          <div class="min-w-0">
            <p class="font-medium">{ref(m.environment)}</p>
            <pre class="mt-1 font-mono text-[12px] bg-card border rounded-md px-3 py-2 overflow-x-auto">{m.yaml}</pre>
          </div>
        {/each}
      </div>
    </div>
  {/if}
  {#if r.redeploy.length}
    <p data-testid="isolation-redeploy">
      <span class="text-warning">Deploy again {r.isolated ? "to isolate them" : "before turning it on"}:</span>
      {#each r.redeploy as e, i}{i ? ", " : " "}<a href={envHref(e)} class="text-link hover:underline">{ref(e)}</a>{/each}<span class="text-muted-foreground">. Deployed before networks per environment, they stay on the shared network until then.</span>
    </p>
  {/if}
  {#if r.shared.length}
    <p>Still on the shared network: <span class="font-mono">{r.shared.join(", ")}</span></p>
  {/if}
  {#each r.warnings as w}<p class="text-warning">{w}</p>{/each}
</div>
