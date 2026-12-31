<script lang="ts">
  // For everyone signed in: a banner when an update is about to stop
  // Docktrine, and a page over the others while it's stopped, instead of
  // their errors. Loads the new release's UI once it's back.
  import { onMount } from "svelte";
  import { api, ApiError, type SystemNotice } from "$lib/api";
  import { next, type Phase } from "$lib/notice";
  import { RefreshCw } from "lucide-svelte";

  let phase = $state<Phase>("quiet");
  let notice = $state<SystemNotice | null>(null);
  let now = $state(Date.now());
  let seconds = $derived(notice?.stops_at ? Math.max(0, Math.round((new Date(notice.stops_at).getTime() - now) / 1000)) : 0);

  onMount(() => {
    let timer: ReturnType<typeof setTimeout>;
    let gone = false;
    async function look() {
      let answer: SystemNotice | null = null;
      let known = true;
      try {
        answer = await api.selfUpdate.notice();
      } catch (e) {
        // Refused isn't down: signed out, for one. A proxy's 5xx is
        known = !(e instanceof ApiError) || e.status >= 500;
      }
      if (gone) return;
      if (known) {
        phase = next(phase, answer);
        if (answer) notice = answer;
      }
      if (phase === "back") {
        location.reload();
        return;
      }
      timer = setTimeout(look, phase === "quiet" ? 10_000 : 3_000);
    }
    look();
    const clock = setInterval(() => (now = Date.now()), 1000);
    return () => {
      gone = true;
      clearTimeout(timer);
      clearInterval(clock);
    };
  });
</script>

{#if phase === "soon"}
  <div role="status" class="border-b border-border bg-muted px-4 sm:px-6 py-2.5 text-sm">
    <span class="font-medium">Docktrine is about to update{seconds > 0 ? `, in ${seconds} s` : ""}.</span>
    <span class="text-muted-foreground">Save your work: this page and deploys are unavailable for a few minutes. Your apps keep running.</span>
  </div>
{:else if phase === "down"}
  <div role="alert" class="fixed inset-0 z-[100] bg-background flex flex-col items-center justify-center gap-3 px-6 text-center">
    <RefreshCw class="w-6 h-6 animate-spin text-muted-foreground" aria-hidden="true" />
    <p class="text-lg font-medium">Docktrine is updating</p>
    <p class="text-sm text-muted-foreground max-w-md">It's back in a few minutes, and this page loads again by itself. Your apps keep running.</p>
  </div>
{/if}
