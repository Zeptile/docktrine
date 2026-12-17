<script lang="ts">
  // The load balancer in one line; it grows only when something is wrong
  import { api, ApiError, type LBStatus } from "$lib/api";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import StatusBadge from "../ui/StatusBadge.svelte";
  import { Play } from "lucide-svelte";

  let { status, manage, onchange }: { status: LBStatus; manage: boolean; onchange: () => void } = $props();

  const modeText: Record<string, string> = {
    off: "Off: NPM serves everything",
    live: "Live",
    paused: "Paused: route changes wait until you resume",
    reverted: "Reverted to an older config: route changes wait until you resume",
    safe: "Safe mode: only Docktrine's own routes are served",
  };
  let held = $derived(status.mode === "paused" || status.mode === "reverted" || status.mode === "safe");
  let light = $derived(status.mode === "off" ? "exited" : held || status.error ? "failed" : !status.in_sync ? "pending" : "succeeded");

  async function resume() {
    try {
      await api.lb.resume();
      toast("Resumed: the load balancer runs what the routes say");
      onchange();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't resume", "error");
    }
  }
</script>

<div class="mb-4 flex flex-wrap items-center gap-x-5 gap-y-1 text-[13px]" data-testid="lb-status">
  <span class="inline-flex items-center gap-2">
    <StatusBadge status={light} label={false} />
    <span><span class="text-muted-foreground">Load balancer:</span> <strong>{held ? status.mode[0].toUpperCase() + status.mode.slice(1) : modeText[status.mode] ?? status.mode}</strong></span>
  </span>
  {#if status.mode !== "off"}
    <span class={status.in_sync ? "text-muted-foreground" : "text-warning"}>{status.in_sync ? "Running what the routes say" : "Not running what the routes say yet"}</span>
  {/if}
  <span class="text-muted-foreground">New deploys go to {status.router === "lb" ? "the load balancer" : "NPM"}</span>
  {#if status.npm}<span class="text-muted-foreground">NPM behind it at <span class="font-mono">{status.npm}</span></span>{/if}
  {#if status.firewall}<span class="text-muted-foreground">Gateway firewall: {status.firewall}</span>{/if}
</div>
{#if held}
  <Alert kind="warning" class="mb-4">
    <span class="flex-1">{manage ? modeText[status.mode] : modeText[status.mode].replace("you resume", "someone resumes it")}.</span>
    {#if manage}<Button size="sm" variant="outline" onclick={resume}><Play /> Resume</Button>{/if}
  </Alert>
{/if}
{#if status.error}<Alert class="mb-4">{status.error}</Alert>{/if}
