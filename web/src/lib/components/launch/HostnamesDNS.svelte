<script lang="ts" module>
  import type { DNSStatus } from "$lib/api";
  import { CircleCheck, CircleX, AlertTriangle } from "lucide-svelte";

  // How each status is marked: green when it reaches the gateway, amber
  // when that can't be told or is only partly so, red when it doesn't
  export const dnsLook: Record<DNSStatus, { Icon: typeof CircleCheck; class: string }> = {
    ok: { Icon: CircleCheck, class: "text-success" },
    warning: { Icon: AlertTriangle, class: "text-warning" },
    proxied: { Icon: AlertTriangle, class: "text-warning" },
    unknown: { Icon: AlertTriangle, class: "text-warning" },
    error: { Icon: AlertTriangle, class: "text-warning" },
    mismatch: { Icon: CircleX, class: "text-destructive" },
    missing: { Icon: CircleX, class: "text-destructive" },
    invalid: { Icon: CircleX, class: "text-destructive" },
  };
</script>

<script lang="ts">
  import { untrack } from "svelte";
  import { api, ApiError, type DNSReport, type DNSResult } from "$lib/api";
  import { LoaderCircle, RefreshCw } from "lucide-svelte";

  interface Props {
    // The hostnames to check, as typed
    hosts: string[];
    // Read by the input, to mark each hostname
    results?: Record<string, DNSResult>;
  }

  let { hosts, results = $bindable({}) }: Props = $props();

  let gateway = $state<DNSReport["gateway"] | null>(null);
  let checking = $state(false);
  let error = $state<string | null>(null);

  // Checked a moment after typing stops; an answer to an older check is
  // dropped. DNS never holds the launch: records often come after it.
  let key = $derived(hosts.join(","));
  let controller: AbortController | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;

  $effect(() => {
    const k = key;
    untrack(() => schedule(k ? 600 : 0));
    return () => clearTimeout(timer);
  });

  function schedule(delay: number, fresh = false) {
    clearTimeout(timer);
    const list = [...hosts];
    if (!list.length) {
      controller?.abort();
      results = {};
      gateway = null;
      error = null;
      checking = false;
      return;
    }
    // Already known, as when a typed name becomes a chip or one is removed
    if (!fresh && !error && list.every((h) => results[h])) {
      controller?.abort();
      checking = false;
      return;
    }
    checking = true;
    timer = setTimeout(() => run(list, fresh), delay);
  }

  // Right away, as when the field loses focus
  export function checkNow() {
    schedule(0);
  }

  async function run(list: string[], fresh: boolean) {
    controller?.abort();
    const mine = (controller = new AbortController());
    try {
      const res = await api.launch.checkDNS(list, fresh, mine.signal);
      if (mine.signal.aborted) return;
      const next: Record<string, DNSResult> = {};
      for (const r of res.results) next[r.hostname] = r;
      results = next;
      gateway = res.gateway;
      error = null;
    } catch (e) {
      if (mine.signal.aborted) return;
      error = e instanceof ApiError ? e.message : "the request failed";
    }
    checking = false;
  }

  let shown = $derived(hosts.map((h) => results[h]).filter((r): r is DNSResult => !!r && r.status !== "invalid"));
  let gatewayUnknown = $derived(!!gateway && !gateway.addresses.length);
</script>

{#if hosts.length}
  <div class="mt-2.5" aria-live="polite">
    <div class="flex items-center gap-1.5 text-[13px] text-muted-foreground">
      <span class="shrink-0">DNS</span>
      {#if checking}
        <LoaderCircle class="w-3.5 h-3.5 shrink-0 animate-spin" aria-label="Checking" />
      {:else if gateway?.addresses.length}
        <span class="truncate">· the gateway is at <span class="font-mono">{gateway.addresses.join(", ")}</span></span>
      {/if}
      <button
        type="button"
        class="ml-auto shrink-0 inline-flex items-center gap-1 text-link hover:underline underline-offset-2 disabled:opacity-50 disabled:no-underline"
        disabled={checking}
        onclick={() => schedule(0, true)}
        title="DNS changes can take a while to show up"
      >
        <RefreshCw class="w-3 h-3" /> Check again
      </button>
    </div>
    {#if error}
      <p class="hint text-warning">Couldn't check DNS: {error}</p>
    {:else if !shown.length && checking}
      <p class="hint">Looking up {hosts.length === 1 ? hosts[0] : `${hosts.length} hostnames`}…</p>
    {:else}
      <ul class="mt-1.5 space-y-2 text-sm transition-opacity {checking ? 'opacity-60' : ''}">
        {#each shown as r (r.hostname)}
          {@const s = dnsLook[r.status]}
          <li class="flex gap-2">
            <s.Icon class="w-4 h-4 mt-0.5 shrink-0 {s.class}" />
            <div class="min-w-0">
              <p class="[overflow-wrap:anywhere]">
                <span class="font-mono text-[13px]">{r.hostname}</span>
                <span class={r.status === "mismatch" || r.status === "missing" ? "text-destructive font-medium" : ""}>· {r.title}</span>
              </p>
              {#if r.status === "ok"}
                <p class="text-[13px] text-muted-foreground mt-0.5 [overflow-wrap:anywhere]">
                  {r.checked ? `Checked as ${r.checked}, which resolves` : "Resolves"} to
                  <span class="font-mono">{r.addresses?.join(", ")}</span>
                </p>
              {:else if r.status === "unknown"}
                <p class="text-[13px] text-muted-foreground mt-0.5 [overflow-wrap:anywhere]">
                  Resolves to <span class="font-mono">{r.addresses?.join(", ")}</span>
                </p>
              {:else if r.detail}
                <p class="text-[13px] text-muted-foreground mt-0.5 [overflow-wrap:anywhere]">{r.detail}</p>
              {/if}
            </div>
          </li>
        {/each}
      </ul>
      {#if gateway?.note}
        <p class="hint [overflow-wrap:anywhere] {gatewayUnknown ? 'text-warning' : ''}">{gateway.note}</p>
      {/if}
    {/if}
  </div>
{/if}
