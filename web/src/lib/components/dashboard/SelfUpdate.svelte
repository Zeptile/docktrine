<script lang="ts">
  // Docktrine's own version and updates, for admins. The updater on the
  // host does the work; this shows what it did and asks it to go now.
  import { onDestroy, onMount } from "svelte";
  import { api, ApiError, type SelfUpdate } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { ArrowUpCircle, RefreshCw } from "lucide-svelte";

  // Opens the change log, which has the available release's notes too
  let { onnotes }: { onnotes: () => void } = $props();

  let info = $state<SelfUpdate | null>(null);
  let error = $state<string | null>(null);
  // Since asking: waiting for the new release to answer
  let updating = $state(false);
  let checking = $state(false);
  let poll: ReturnType<typeof setInterval> | undefined;

  async function load() {
    try {
      info = await api.selfUpdate.get();
      error = null;
      if (info.requested || info.last?.outcome === "updating" || info.last?.outcome === "waiting") watch();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't check for Docktrine updates";
    }
  }

  onMount(load);
  onDestroy(() => clearInterval(poll));

  // Polls until the version changes (then reloads, for the new UI) or the
  // updater says it's done without one
  function watch() {
    if (poll) return;
    updating = true;
    const from = info?.current;
    const started = Date.now();
    poll = setInterval(async () => {
      try {
        const v = await api.version();
        if (from && v.version !== from) {
          clearInterval(poll);
          toast(`Docktrine is now ${v.version}`);
          setTimeout(() => location.reload(), 1200);
          return;
        }
        const next = await api.selfUpdate.get();
        info = next;
        const done = !next.requested && next.last && !["updating", "waiting"].includes(next.last.outcome)
          && new Date(next.last.at).getTime() > started - 5000;
        if (done || Date.now() - started > 90 * 60 * 1000) {
          clearInterval(poll);
          poll = undefined;
          updating = false;
        }
      } catch {
        // Restarting: keep asking
      }
    }, 4000);
  }

  // Looks at GitHub's releases now, instead of the last look (kept for
  // hours), for a release that was just published
  async function checkNow() {
    checking = true;
    try {
      const was = info?.due;
      info = await api.selfUpdate.check();
      error = null;
      if (info.check_error) toast(info.check_error, "error");
      else if (info.due && info.due !== was) toast(`Docktrine ${info.due} is available`);
      else if (!info.due) toast("Docktrine is up to date");
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't check for Docktrine updates", "error");
    } finally {
      checking = false;
    }
  }

  async function updateNow() {
    if (!info?.due) return;
    const ok = await confirmAction({
      title: `Update Docktrine to ${info.due}?`,
      message: `It backs up data/ first, waits for running deploys and backups, and restarts for a few seconds. If ${info.due} doesn't start properly, it goes back to ${info.current} by itself.`,
      confirmLabel: "Update now",
    });
    if (!ok) return;
    try {
      await api.selfUpdate.now();
      info = { ...info, requested: true };
      watch();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't ask for the update", "error");
    }
  }

  const outcomes: Record<string, string> = {
    current: "Up to date",
    waiting: "Waiting",
    updating: "Updating",
    updated: "Updated",
    failed: "Failed",
    rolled_back: "Rolled back",
  };
</script>

{#if info}
  <section class="riveted px-4 sm:px-6 py-3.5 mb-6 flex flex-wrap items-center gap-x-6 gap-y-2 text-sm" aria-label="Docktrine updates">
    <div class="flex items-center gap-2.5 min-w-0">
      <span class="light {info.due ? 'light-deploying' : 'light-live'} !w-2 !h-2"></span>
      <span>
        Docktrine <span class="font-mono">{info.current}</span>
        {#if updating}
          <span class="text-muted-foreground"> · updating{info.due ? ` to ${info.due}` : ""}…</span>
        {:else if info.due}
          <span class="text-muted-foreground"> ·{" "}</span><span class="font-mono">{info.due}</span> is available
          <span class="text-muted-foreground"> ·{" "}</span><button class="text-link hover:underline" onclick={onnotes}>What's new</button>
        {:else if !info.check_error}
          <span class="text-muted-foreground"> · up to date</span>
        {/if}
        {#if info.checked_at && !updating}
          <span class="text-muted-foreground text-[13px]"> · checked {timeAgo(info.checked_at)}</span>
        {/if}
      </span>
    </div>

    <div class="text-[13px] text-muted-foreground min-w-0 flex-1 basis-56">
      {#if !info.updater}
        Updates aren't set up here: run the installer again to turn them on.
      {:else if info.settings?.enabled}
        Patch and minor releases install {info.settings.schedule || "nightly around 04:00"}.
      {:else}
        Nightly updates are off; run the installer with <code>--auto-update</code> to turn them on.
      {/if}
      {#if info.last && info.last.outcome !== "current"}
        <span class="block {info.last.outcome === 'failed' || info.last.outcome === 'rolled_back' ? 'text-destructive' : ''}">
          {outcomes[info.last.outcome] ?? info.last.outcome} {timeAgo(info.last.at)}: {info.last.message}
        </span>
      {/if}
      {#if info.major}
        <span class="block">{info.major} is a new major release: upgrade to it with the installer's <code>--upgrade</code>.</span>
      {/if}
      {#if info.check_error}<span class="block">{info.check_error}</span>{/if}
    </div>

    {#if updating}
      <RefreshCw class="w-4 h-4 animate-spin text-muted-foreground" aria-label="Updating" />
    {:else}
      <button class="inline-flex items-center gap-1.5 h-9 px-3 rounded-md text-[13px] font-medium border border-input bg-card hover:bg-muted hover:border-foreground/30 disabled:opacity-60" onclick={checkNow} disabled={checking}>
        <RefreshCw class="w-4 h-4 {checking ? 'animate-spin' : ''}" /> {checking ? "Checking…" : "Check now"}
      </button>
    {/if}
    {#if !updating && info.due && info.updater}
      <button class="inline-flex items-center gap-1.5 h-9 px-3 rounded-md bg-primary text-primary-foreground text-[13px] font-medium hover:opacity-90" onclick={updateNow}>
        <ArrowUpCircle class="w-4 h-4" /> Update now
      </button>
    {/if}
  </section>
{:else if error}
  <p class="mb-6 text-[13px] text-muted-foreground">{error}</p>
{/if}
