<script lang="ts">
  // An environment's deploy hold: on, it refuses deploys of images with a
  // critical or exploited vulnerability that has a fix, unless the risk of
  // each is accepted here (who, why, until when; audited).
  import { api, ApiError, type DeployHold, type Finding } from "$lib/api";
  import { can } from "$lib/session";
  import { toast } from "$lib/toast";
  import { timeAgo } from "$lib/format";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import { ShieldAlert, ShieldCheck } from "lucide-svelte";

  let { app, env, server, hold, alerting, onchange }: {
    app: string;
    env: string;
    server?: string;
    hold: DeployHold;
    // Critical or exploited findings with a fix in what runs now
    alerting: Finding[];
    onchange: () => void;
  } = $props();

  let busy = $state(false);
  let error = $state<string | null>(null);
  // The CVEs the accept form is open for
  let accepting = $state<string[]>([]);
  let reason = $state("");
  let duration = $state("30d");

  const canDeploy = $derived($can("apps.deploy", { app, env, server }));
  const held = $derived(alerting.filter((f) => !f.accepted));
  const heldIDs = $derived([...new Set(held.map((f) => f.vuln_id))]);

  function date(s: string): string {
    return new Date(s).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
  }

  async function act(what: () => Promise<unknown>, done: string, fail: string) {
    busy = true;
    error = null;
    try {
      await what();
      toast(done);
      onchange();
    } catch (e) {
      error = e instanceof ApiError ? e.message : fail;
    } finally {
      busy = false;
    }
  }

  function toggle() {
    const on = !hold.enabled;
    act(() => api.apps.setHold(app, env, on), on ? "Deploy hold on" : "Deploy hold off", "Couldn't change the hold");
  }

  async function accept(e: SubmitEvent) {
    e.preventDefault();
    const ids = accepting;
    await act(() => api.apps.acceptRisk(app, env, { vuln_ids: ids, reason, for: duration }),
      ids.length === 1 ? `${ids[0]} accepted` : `${ids.length} vulnerabilities accepted`, "Couldn't accept the risk");
    if (!error) {
      accepting = [];
      reason = "";
    }
  }

  function revoke(id: string) {
    act(() => api.apps.revokeRisk(app, env, id), `${id} no longer accepted`, "Couldn't withdraw the acceptance");
  }
</script>

<section class="riveted mb-8 px-5 py-4 border-l-[3px] {hold.enabled ? 'border-l-brass' : ''}" aria-labelledby="hold-title" data-testid="deploy-hold">
  <div class="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
    <div class="min-w-0 max-w-2xl">
      <h2 id="hold-title" class="section-title flex items-center gap-2">
        {#if hold.enabled}<ShieldAlert class="w-5 h-5 text-brass shrink-0" />{:else}<ShieldCheck class="w-5 h-5 text-muted-foreground shrink-0" />{/if}
        Deploy hold: <span data-testid="hold-state">{hold.enabled ? "on" : "off"}</span>
      </h2>
      <p class="text-sm text-muted-foreground mt-1">
        {#if hold.enabled}
          Deploys of images with a critical or exploited vulnerability that has a fix are refused, unless its risk is accepted here.
        {:else}
          When on, deploys of images with a critical or exploited vulnerability that has a fix are refused, unless its risk is accepted.
        {/if}
        Images that aren't in Docktrine's registry aren't scanned, and pass.
        {#if hold.changed_at}Turned {hold.enabled ? "on" : "off"} by {hold.changed_by} {timeAgo(hold.changed_at)}.{/if}
      </p>
      {#if hold.enabled && !hold.scanning}
        <p class="text-sm text-warning mt-1">Image scanning is off on this install, so the hold can't check anything.</p>
      {/if}
    </div>
    {#if canDeploy}
      <Button variant={hold.enabled ? "outline" : "default"} size="sm" disabled={busy} onclick={toggle} data-testid="hold-toggle">
        {hold.enabled ? "Turn off" : "Turn on"}
      </Button>
    {/if}
  </div>

  {#if error}<Alert class="mt-3">{error}</Alert>{/if}

  {#if held.length}
    <div class="mt-4" data-testid="hold-held">
      <p class="text-sm">
        {#if hold.enabled}
          What runs now has {heldIDs.length === 1 ? "one vulnerability" : `${heldIDs.length} vulnerabilities`} the hold refuses: a deploy that keeps {heldIDs.length === 1 ? "it" : "them"} fails. Update the images to the fixed versions, or accept the risk.
        {:else}
          What runs now has {heldIDs.length === 1 ? "one vulnerability" : `${heldIDs.length} vulnerabilities`} a hold would refuse.
        {/if}
      </p>
      <ul class="mt-2 text-[13px] space-y-1">
        {#each held as f (f.vuln_id + f.pkg_name + f.installed_version)}
          <li class="flex flex-wrap items-baseline gap-x-2" data-testid="held" data-vuln={f.vuln_id}>
            <span class="font-mono font-medium">{f.vuln_id}</span>
            <span class="text-muted-foreground">{f.severity.toLowerCase()}{f.kev ? ", exploited in the wild" : ""} in <span class="font-mono">{f.pkg_name} {f.installed_version}</span>, fixed in <span class="font-mono">{f.fixed_version}</span>{f.patch ? `, covered by ${f.patch}` : ""}</span>
            {#if canDeploy && !accepting.includes(f.vuln_id)}
              <button class="text-link hover:underline" onclick={() => (accepting = [f.vuln_id])}>Accept the risk</button>
            {/if}
          </li>
        {/each}
      </ul>
      {#if canDeploy && heldIDs.length > 1 && !accepting.length}
        <button class="text-link hover:underline text-[13px] mt-2" onclick={() => (accepting = heldIDs)}>Accept all {heldIDs.length}</button>
      {/if}
    </div>
  {/if}

  {#if accepting.length}
    <form class="mt-4 grid gap-3 max-w-xl" onsubmit={accept} data-testid="accept-form">
      <p class="text-sm font-medium">Accept the risk of {accepting.join(", ")}</p>
      <label class="text-sm grid gap-1">
        Why is it safe enough for now?
        <input class="input" bind:value={reason} required maxlength="500" placeholder="Not reachable from outside; fix in the next release" data-testid="accept-reason" />
      </label>
      <label class="text-sm flex items-center gap-2">
        For
        <select class="input h-8 py-0 text-sm w-auto" bind:value={duration} data-testid="accept-duration">
          <option value="7d">7 days</option>
          <option value="30d">30 days</option>
          <option value="90d">90 days</option>
        </select>
        <span class="text-muted-foreground">then the hold refuses it again. Your name and reason go in the audit log.</span>
      </label>
      <div class="flex gap-2">
        <Button size="sm" type="submit" disabled={busy || !reason.trim()} data-testid="accept-submit">Accept</Button>
        <Button size="sm" variant="ghost" type="button" onclick={() => (accepting = [])}>Cancel</Button>
      </div>
    </form>
  {/if}

  {#if hold.acceptances.length}
    <div class="mt-4">
      <h3 class="text-sm font-medium">Accepted risks</h3>
      <ul class="mt-1 text-[13px] divide-y" data-testid="acceptances">
        {#each hold.acceptances as a (a.id)}
          <li class="py-1.5 flex flex-wrap items-baseline gap-x-2" data-testid="acceptance" data-vuln={a.vuln_id}>
            <span class="font-mono font-medium">{a.vuln_id}</span>
            <span class="text-muted-foreground">until {date(a.expires_at)}, by {a.accepted_by}:</span>
            <span class="break-words">{a.reason}</span>
            {#if canDeploy}
              <button class="text-link hover:underline ml-auto" disabled={busy} onclick={() => revoke(a.vuln_id)}>Withdraw</button>
            {/if}
          </li>
        {/each}
      </ul>
    </div>
  {/if}
</section>
