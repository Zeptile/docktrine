<script lang="ts">
  // Where the registry's image scanner stands: what's scanned, what failed
  // and why, and a way not to wait for the next try (routes.manage).
  // onchange runs while a scan goes on and once it's over.
  import { api, ApiError, type ScannerStatus } from "$lib/api";
  import { canEverywhere } from "$lib/session";
  import { timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import { LoaderCircle, ScanSearch } from "lucide-svelte";
  import { scannerLine } from "./util";

  let { scanner, onchange }: { scanner: ScannerStatus; onchange: () => unknown } = $props();

  let asking = $state(false);
  let error = $state<string | null>(null);
  let line = $derived(scannerLine(scanner));
  let running = $derived(asking || scanner.running);
  const light = { ok: "light-live", run: "light-deploying", bad: "light-failed", idle: "light-off" };

  // Closely while it scans, else now and then: pushes start scans too
  $effect(() => {
    const t = setInterval(() => !document.hidden && onchange(), scanner.running ? 3_000 : 30_000);
    return () => clearInterval(t);
  });

  async function scan() {
    asking = true;
    error = null;
    try {
      await api.firewall.scan();
      toast("Scanning the registry's images");
      await onchange();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't start a scan";
    } finally {
      asking = false;
    }
  }

  const clock = (s: string) => new Date(s).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
</script>

<div class="riveted px-4 sm:px-6 py-3.5 mb-6 flex flex-wrap items-center gap-x-5 gap-y-3" data-testid="scanner">
  <div class="min-w-0 grow basis-64 text-sm">
    <p class="flex items-center gap-2.5 font-medium" data-testid="scanner-state" aria-live="polite">
      <span class="light {light[line.tone]} shrink-0" aria-hidden="true"></span>{line.text}
    </p>
    {#if scanner.db_error && !scanner.running}
      <p class="text-[13px] text-destructive mt-1 break-words" data-testid="scanner-error">{scanner.db_error}</p>
    {/if}
    <p class="text-[13px] text-muted-foreground mt-1">
      {#if !scanner.running && scanner.retry_at}Tried again {new Date(scanner.retry_at).getTime() > Date.now() ? `at ${clock(scanner.retry_at)}` : "within minutes"}.
      {:else}Images are scanned when they're pushed, and again when the database changes.{/if}
      {#if scanner.db_updated_at}Vulnerability database from {timeAgo(scanner.db_updated_at)}.{/if}
    </p>
    {#if error}<p class="text-[13px] text-destructive mt-1">{error}</p>{/if}
  </div>
  {#if $canEverywhere("routes.manage")}
    <Button size="sm" variant="outline" onclick={scan} disabled={running} data-testid="scan-now">
      {#if running}<LoaderCircle class="animate-spin" /> Scanning…{:else}<ScanSearch /> Scan now{/if}
    </Button>
  {/if}
</div>
