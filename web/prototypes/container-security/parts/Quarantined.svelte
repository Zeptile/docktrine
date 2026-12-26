<script lang="ts">
  // Over every tab of an environment in quarantine, where a change that runs
  // has ui/Progress: since when, how far it is on each node, and the way out
  import Button from "$lib/components/ui/Button.svelte";
  import State from "$lib/components/ui/State.svelte";
  import { timeAgo } from "$lib/format";
  import { lamp } from "$lib/components/ui/state";
  import { envHref, nameOf, type Env } from "../data";
  import { count, list } from "../security";
  let { env, may, tab }: { env: Env; may: boolean; tab: string } = $props();
  let q = $derived(env.quarantine!);
  let complete = $derived(q.routes_done && q.nodes.every((n) => n.done));
  let lost = $derived(q.nodes.flatMap((n) => n.containers).some((c) => c.state === "exited"));
</script>

<section class="riveted px-4 sm:px-6 py-4" aria-label="Quarantine" data-testid="quarantined">
  <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
    <div class="min-w-0 grow basis-64">
      <h2 class="text-sm font-semibold flex items-center gap-2.5"><span class="light {q.deployment ? lamp.busy : complete ? lamp.warn : lamp.bad}"></span>
        {q.deployment ? "In quarantine until its clean deploy succeeds" : complete ? "In quarantine" : "In quarantine, but not everywhere yet"}</h2>
      <p class="text-[13px] text-muted-foreground mt-1 [overflow-wrap:anywhere]">By {q.by}, {timeAgo(q.at)}{q.reason ? `: ${q.reason}` : ""}</p>
    </div>
    <div class="flex flex-wrap gap-2">
      {#if q.deployment}<Button size="sm" variant="outline" href={envHref(nameOf(env), "history")}>Deployment {q.deployment}</Button>
      {:else}
        {#if tab !== "security"}<Button size="sm" variant="outline" href={envHref(nameOf(env))}>What it could read</Button>{/if}
        {#if may}<Button size="sm" variant="outline" href={envHref(nameOf(env), "security/lift")}>Lift</Button>{/if}
      {/if}
    </div>
  </div>
  <ul class="mt-3 pt-3 border-t text-[13px] space-y-1.5">
    <li><State level={q.routes_done ? "ok" : "bad"} text={q.routes_done ? "Its hostnames don't answer" : "Its hostnames still answer"} /></li>
    {#each q.nodes as n (n.server)}
      <li><State level={n.done ? "ok" : "bad"} text={n.done ? `${n.server}: ${n.containers.length ? `${count(n.containers.length, "container")} ${n.containers.every((c) => c.state === "paused") ? "paused" : "stopped"}, off every network` : "none of its containers is there"}` : `${n.server}: may still run there`} />
        {#if n.error}<span class="block pl-[1.125rem] text-muted-foreground [overflow-wrap:anywhere]">{n.error}. Docktrine tries again every 30 seconds.</span>{/if}</li>
    {/each}
  </ul>
  {#if lost}<p class="text-[13px] text-muted-foreground mt-2">{list(q.nodes.filter((n) => n.containers.some((c) => c.state === "exited")).map((n) => n.server))} restarted since: what was in memory is lost, the files are still there.</p>{/if}
</section>
