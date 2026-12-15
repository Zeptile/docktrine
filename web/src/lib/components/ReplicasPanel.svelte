<script lang="ts">
  // An environment's replicas, one per node, and scaling them. Design:
  // "Surfaces for replicas" in docs/roadmap/load-balancer.md.
  import { api, ApiError, type Deployment, type Environment, type ScaleResult } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import Button from "./ui/Button.svelte";
  import StatusBadge from "./ui/StatusBadge.svelte";

  export let environment: Environment;
  export let canScale = false;
  // A deployment is in progress, or another action runs
  export let busy = false;
  export let onstart: (action: () => Promise<Deployment>, done: string) => void;

  $: replicas = environment.replica_list ?? [];
  $: wanted = environment.replicas ?? 1;
  $: runningCount = replicas.filter((r) => r.state === "running").length;
  $: replicated = wanted > 1 || replicas.length > 1;

  let count = 0;
  let plan: ScaleResult | null = null;
  let planError: string | null = null;
  let planning = false;
  $: if (count === 0 && environment) count = wanted;

  function stateStatus(state: string) {
    if (state === "running") return "succeeded";
    if (state === "failed" || state === "lost" || state === "stopped") return "failed";
    return "running";
  }

  function healthClass(h: string) {
    if (h === "healthy") return "text-success";
    if (h === "unhealthy") return "text-destructive";
    return "text-muted-foreground";
  }

  async function preview() {
    planning = true;
    planError = null;
    plan = null;
    try {
      plan = await api.apps.scale(environment.app, environment.name, count, true);
    } catch (e) {
      planError = e instanceof ApiError ? e.message : "Couldn't plan the replicas";
    } finally {
      planning = false;
    }
  }

  async function scale() {
    const ok = await confirmAction({
      title: `Scale ${environment.name} to ${count}?`,
      message: `Redeploys the running version as ${count} replica${count === 1 ? "" : "s"}, one per node, one at a time behind the gateway's health checks. A replica that fails rolls them all back.`,
      confirmLabel: `Scale to ${count}`,
    });
    if (!ok) return;
    plan = null;
    onstart(async () => {
      const res = await api.apps.scale(environment.app, environment.name, count);
      if (!res.deployment) throw new Error("No deployment started");
      return res.deployment;
    }, `Scaling to ${count}`);
  }
</script>

<section class="mt-8 riveted px-6 sm:px-8 py-5" aria-label="Replicas">
  <div class="flex flex-wrap items-baseline gap-x-4 gap-y-1">
    <h2 class="section-title">Replicas</h2>
    <span class="text-sm text-muted-foreground" data-testid="replica-count">
      {#if replicated}{runningCount}/{wanted} running{:else}One, on {environment.server}{/if}
    </span>
  </div>

  {#if replicated}
    <div class="overflow-x-auto mt-3">
      <table class="w-full text-[13px]">
        <thead class="text-muted-foreground text-left">
          <tr>
            <th class="font-normal py-1 pr-4">#</th>
            <th class="font-normal py-1 pr-4">Node</th>
            <th class="font-normal py-1 pr-4">State</th>
            <th class="font-normal py-1 pr-4">Health</th>
            <th class="font-normal py-1 pr-4">Version</th>
            <th class="font-normal py-1">Since</th>
          </tr>
        </thead>
        <tbody>
          {#each replicas as r (r.server)}
            <tr class="border-t" data-testid="replica-row">
              <td class="py-1.5 pr-4 font-mono">{r.ordinal}</td>
              <td class="py-1.5 pr-4">
                <a href="#/nodes" class="hover:underline">{r.server}</a>
                {#if r.pinned}<span class="text-xs text-muted-foreground ml-1" title="Pinned by node: or nodes: in docktrine.yaml">pinned</span>{/if}
              </td>
              <td class="py-1.5 pr-4">
                <span class="inline-flex items-center gap-2"><StatusBadge status={stateStatus(r.state)} label={false} /> {r.state}</span>
              </td>
              <td class="py-1.5 pr-4 {healthClass(r.health)}" title={r.health_at ? `Checked by the gateway ${timeAgo(r.health_at)}` : "The gateway only reports checks of replicas behind a hostname, once it has made one"}>{r.health}</td>
              <td class="py-1.5 pr-4 font-mono">{r.deployment_id ? `#${r.deployment_id}` : "-"}</td>
              <td class="py-1.5 whitespace-nowrap text-muted-foreground">{timeAgo(r.updated_at)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}

  {#if canScale && environment.current_deployment_id && !environment.is_preview}
    <div class="mt-4 flex flex-wrap items-center gap-2">
      <label for="replica-count" class="text-sm text-muted-foreground">Replicas</label>
      <input id="replica-count" type="number" min="1" max="32" bind:value={count} on:input={() => (plan = null)} class="input font-mono w-20" />
      <Button size="sm" variant="secondary" onclick={preview} disabled={planning || busy || count < 1}>Preview</Button>
      {#if plan}
        <Button size="sm" onclick={scale} disabled={busy}>Scale to {count}</Button>
      {/if}
    </div>
    {#if planError}
      <p class="text-sm text-destructive mt-2 break-words" data-testid="scale-error">{planError}</p>
    {/if}
    {#if plan}
      <ul class="mt-3 space-y-1 text-[13px]" data-testid="scale-plan">
        {#each plan.schedule.replicas as p}
          <li>Replica {p.ordinal} on <span class="font-medium">{p.server}</span>: {p.new ? "starts" : "keeps running, redeployed"}{p.pinned ? " (pinned)" : ""}</li>
        {/each}
        {#each plan.schedule.remove as p}
          <li>Replica {p.ordinal} on <span class="font-medium">{p.server}</span>: drains and stops</li>
        {/each}
      </ul>
    {/if}
  {/if}
</section>
