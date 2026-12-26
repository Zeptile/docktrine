<script lang="ts">
  // Over every tab of an environment in quarantine, where a change that runs
  // has ui/Progress: since when, how far it is on each node, and the way out
  import type { QuarantineView } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { count, envHref, list } from "$lib/security";
  import Button from "../ui/Button.svelte";
  import State from "../ui/State.svelte";
  import { lamp } from "../ui/state";

  // onreads: goes to what it could read
  let { view, mayLift, onreads }: { view: QuarantineView; mayLift: boolean; onreads: () => void } = $props();
  let q = $derived(view.quarantine!);
  let lifting = $derived(q.state === "lifting");
  let lost = $derived(q.nodes.filter((n) => n.containers.some((c) => c.state === "exited")).map((n) => n.server));

  function doneText(n: (typeof q.nodes)[number]) {
    if (lifting) return "its containers go on";
    if (!n.containers.length) return "none of its containers is there";
    return `${count(n.containers.length, "container")} ${n.containers.every((c) => c.state === "paused") ? "paused" : "stopped"}, off every network`;
  }
</script>

<section class="riveted px-4 sm:px-6 py-4" aria-label="Quarantine" data-testid="quarantined">
  <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
    <div class="min-w-0 grow basis-64">
      <h2 class="text-sm font-semibold flex items-center gap-2.5"><span class="light {q.state === 'deploying' ? lamp.busy : view.complete || lifting ? lamp.warn : lamp.bad}"></span>
        {lifting ? "Quarantine lifted, but not everywhere yet" : q.state === "deploying" ? "In quarantine until its clean deploy succeeds" : view.complete ? "In quarantine" : "In quarantine, but not everywhere yet"}</h2>
      <p class="text-[13px] text-muted-foreground mt-1 [overflow-wrap:anywhere]">By {q.by}, {timeAgo(q.at)}{q.reason ? `: ${q.reason}` : ""}{#if lifting && q.lifted_by}. Lifted by {q.lifted_by}, {timeAgo(q.lifted_at)}{/if}</p>
    </div>
    {#if !lifting}
      <div class="flex flex-wrap gap-2">
        {#if q.state === "deploying"}<Button size="sm" variant="outline" href={envHref(view.app, view.environment, "")}>{q.deployment_id ? `Deployment ${q.deployment_id}` : "Its deployment"}</Button>
        {:else}
          <Button size="sm" variant="outline" href={envHref(view.app, view.environment)} onclick={onreads}>What it could read</Button>
          {#if mayLift}<Button size="sm" variant="outline" href={envHref(view.app, view.environment, "security/lift")}>Lift</Button>{/if}
        {/if}
      </div>
    {/if}
  </div>
  <ul class="mt-3 pt-3 border-t text-[13px] space-y-1.5">
    <li>
      <State level={q.routes_done ? "ok" : lifting ? "warn" : "bad"} text={lifting ? (q.routes_done ? "Its hostnames answer again" : "Its hostnames aren't back yet") : q.routes_done ? "Its hostnames don't answer" : "Its hostnames may still answer"} />
      {#if q.routes_error}<span class="block pl-[1.125rem] text-muted-foreground [overflow-wrap:anywhere]">{q.routes_error}</span>{/if}
    </li>
    {#each q.nodes as n (n.server)}
      <li><State level={n.done ? "ok" : lifting ? "warn" : "bad"} text="{n.server}: {n.done ? doneText(n) : lifting ? 'not done there yet' : 'may still run there'}" />
        {#if n.error}<span class="block pl-[1.125rem] text-muted-foreground [overflow-wrap:anywhere]">{n.error.replace(/\.$/, "")}. Docktrine tries again every 30 seconds.</span>{/if}</li>
    {/each}
  </ul>
  {#if lost.length && !lifting}<p class="text-[13px] text-muted-foreground mt-2">{list(lost)} restarted since: what was in memory is lost, the files are still there.</p>{/if}
</section>
