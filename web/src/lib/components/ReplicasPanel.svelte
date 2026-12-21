<script lang="ts">
  // An environment's replicas, one per node, and scaling them. Design:
  // "Surfaces for replicas" in docs/roadmap/load-balancer.md.
  import { api, ApiError, type Deployment, type Environment, type Replica, type ScaleResult } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import Button from "./ui/Button.svelte";
  import StatusBadge from "./ui/StatusBadge.svelte";
  import { Minus, Plus } from "lucide-svelte";

  export let environment: Environment;
  export let canScale = false;
  // A deployment is in progress, or another action runs
  export let busy = false;
  export let onstart: (action: () => Promise<Deployment>, done: string) => void;

  $: replicas = environment.replica_list ?? [];
  $: wanted = environment.replicas ?? 1;
  $: serving = replicas.filter((r) => r.state === "running" && !away(r));
  $: runningCount = serving.filter((r) => !r.extra).length;
  $: extraCount = serving.filter((r) => r.extra).length;
  $: scalable = canScale && !!environment.current_deployment_id && !environment.is_preview;
  function step(by: number) {
    count = Math.min(32, Math.max(1, count + by));
    plan = null;
  }
  $: replicated = wanted > 1 || replicas.length > 1 || replicas.some((r) => r.extra);

  let count = 0;
  let plan: ScaleResult | null = null;
  let planError: string | null = null;
  let planning = false;
  $: if (count === 0 && environment) count = wanted;

  // Its node is lost, or an intermittent one is asleep
  function away(r: Replica) {
    return r.state === "lost" || !!r.lost_at || r.node_status === "asleep";
  }

  function stateText(r: Replica) {
    if (r.state === "lost") return "replaced";
    if (r.lost_at) return "node lost";
    if (r.node_status === "asleep") return "asleep";
    return r.state;
  }

  function stateTitle(r: Replica) {
    if (r.state === "lost") return `${r.server} was lost, and another node took this replica's place; its containers are removed once the node is back`;
    if (r.lost_at) return `${r.server} was lost ${timeAgo(r.lost_at)}: another node takes this replica after a grace period, if one can`;
    if (r.node_status === "asleep") return `${r.server} is intermittent and asleep; this replica serves again when it wakes`;
    return "";
  }

  function rowStatus(r: Replica) {
    if (r.state !== "lost" && !r.lost_at && r.node_status === "asleep") return "pending";
    return away(r) ? "failed" : stateStatus(r.state);
  }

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

<section class="mt-8 riveted px-6 sm:px-8 {replicated || plan || planError ? 'py-5' : 'py-3.5'}" aria-label="Replicas">
  <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
    <h2 class="section-title">Replicas</h2>
    <span class="text-sm text-muted-foreground" data-testid="replica-count">
      {#if replicated}{runningCount}/{wanted} running{#if extraCount}, {extraCount} extra{/if}{:else}One, on {environment.server}{/if}
    </span>
    {#if scalable}
      <div class="ml-auto flex items-center gap-2">
        {#if plan}
          <Button size="sm" onclick={scale} disabled={busy}>Scale to {count}</Button>
        {:else if count !== wanted}
          <Button size="sm" variant="secondary" onclick={preview} disabled={planning || busy || count < 1}>Preview</Button>
        {/if}
        <div class="flex items-center rounded-md border border-input bg-card h-8" role="group" aria-label="Replicas">
          <button class="grid place-items-center w-8 h-full text-muted-foreground hover:text-foreground disabled:opacity-40" aria-label="One fewer replica" disabled={count <= 1} on:click={() => step(-1)}><Minus class="size-3.5" /></button>
          <input id="replica-count" type="number" min="1" max="32" bind:value={count} on:input={() => (plan = null)} aria-label="Replicas" class="w-9 h-full bg-transparent text-center font-mono text-sm tabular-nums outline-none [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none" />
          <button class="grid place-items-center w-8 h-full text-muted-foreground hover:text-foreground disabled:opacity-40" aria-label="One more replica" disabled={count >= 32} on:click={() => step(1)}><Plus class="size-3.5" /></button>
        </div>
      </div>
    {/if}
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
                {#if r.extra}<span class="text-xs text-muted-foreground ml-1" title="On an intermittent node, on top of the count, with a quarter of the others' traffic">extra</span>{/if}
              </td>
              <td class="py-1.5 pr-4">
                <span class="inline-flex items-center gap-2" title={stateTitle(r)}><StatusBadge status={rowStatus(r)} label={false} /> {stateText(r)}</span>
              </td>
              <td class="py-1.5 pr-4 {healthClass(away(r) ? '' : r.health)}" title={r.health_at ? `Checked by the gateway ${timeAgo(r.health_at)}` : "The gateway only reports checks of replicas behind a hostname, once it has made one"}>{away(r) ? "-" : r.health}</td>
              <td class="py-1.5 pr-4 font-mono">{r.deployment_id ? `#${r.deployment_id}` : "-"}</td>
              <td class="py-1.5 whitespace-nowrap text-muted-foreground">{timeAgo(r.updated_at)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}

  {#if scalable}
    {#if planError}
      <p class="text-sm text-destructive mt-2 break-words" data-testid="scale-error">{planError}</p>
    {/if}
    {#if plan}
      <ul class="mt-3 space-y-1 text-[13px]" data-testid="scale-plan">
        {#each plan.schedule.replicas as p}
          <li>Replica {p.ordinal} on <span class="font-medium">{p.server}</span>: {p.new ? "starts" : "keeps running, redeployed"}{p.pinned ? " (pinned)" : ""}{p.extra ? " (extra)" : ""}</li>
        {/each}
        {#each plan.schedule.remove as p}
          <li>Replica {p.ordinal} on <span class="font-medium">{p.server}</span>: drains and stops</li>
        {/each}
        {#each plan.schedule.lost ?? [] as p}
          <li>Replica {p.ordinal} on <span class="font-medium">{p.server}</span>: its node is away, removed once it's back</li>
        {/each}
        {#each plan.schedule.waiting ?? [] as p}
          <li>Replica {p.ordinal} on <span class="font-medium">{p.server}</span>: its node is away, updated once it's back</li>
        {/each}
        {#each Object.entries(plan.schedule.skipped ?? {}) as [node, why]}
          <li class="text-muted-foreground" data-testid="scale-skipped">Not on <span class="font-medium">{node}</span>: {why}</li>
        {/each}
      </ul>
    {/if}
  {/if}
</section>
