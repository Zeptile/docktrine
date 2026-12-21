<script lang="ts">
  // The virtual patch set on the Firewall page: which one the gateway gets
  // (the image's, or a newer one published between releases), what it
  // changed, and the patches in it. routes.manage may look for a newer one.
  import { onMount } from "svelte";
  import { api, ApiError, type PatchSetView, type WAFPatch } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import Button from "../ui/Button.svelte";
  import { RefreshCw, PackageCheck } from "lucide-svelte";

  let { manage = false }: { manage?: boolean } = $props();

  let set = $state<PatchSetView | null>(null);
  let list = $state<WAFPatch[]>([]);
  let error = $state<string | null>(null);
  let checking = $state(false);

  async function load(next?: Promise<PatchSetView>) {
    try {
      const [s, l] = await Promise.all([next ?? api.firewall.patchSet(), api.firewall.patches()]);
      set = s;
      list = l;
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the virtual patches";
    }
  }

  async function check() {
    checking = true;
    await load(api.firewall.checkPatchSet());
    checking = false;
  }

  onMount(() => load());

  let changes = $derived(set?.current?.changes);
  // A long list shows its new and changed patches first
  const FEW = 8;
  let all = $state(false);
  let ordered = $derived([...list].sort((a, b) => rank(b.id) - rank(a.id)));
  let shown = $derived(all ? ordered : ordered.slice(0, FEW));
  const rank = (id: string) => (changes?.added.includes(id) ? 2 : changes?.changed.includes(id) ? 1 : 0);
  let refused = $derived((set?.history ?? []).filter((h) => h.status === "refused").slice(0, 3));
  const results: Record<string, string> = {
    "up-to-date": "Up to date",
    applied: "Newer set applied",
    waiting: "Newer set recorded; the load balancer gets it once it takes changes again",
    refused: "Refused by the gateway",
    unsupported: "Not available",
    error: "Check failed",
  };
</script>

<section class="mb-8" aria-labelledby="fw-patches-title">
  <div class="flex items-baseline justify-between gap-3 mb-1">
    <h2 class="section-title" id="fw-patches-title">Virtual patches</h2>
    {#if manage && set?.updates}
      <Button size="sm" variant="ghost" onclick={check} disabled={checking} data-testid="patch-set-check"><RefreshCw class={checking ? "animate-spin" : ""} /> {checking ? "Checking…" : "Check now"}</Button>
    {/if}
  </div>
  <p class="text-sm text-muted-foreground mb-3">Rules for known, exploited CVEs. They run on every inspected route and follow its mode, until the software behind it is updated.</p>
  {#if error}
    <p class="text-sm text-destructive">{error}</p>
  {:else if set}
    <div class="riveted" data-testid="patch-set">
      <div class="px-4 sm:px-6 py-3.5 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-sm border-b">
        <span class="flex items-center gap-2 font-medium">
          <PackageCheck class="size-4 text-brass" aria-hidden="true" />
          {#if set.current}Set <span data-testid="patch-set-version">{set.version}</span>{:else}<span data-testid="patch-set-version">Bundled</span> with the gateway's image{/if}
        </span>
        {#if set.current}<span class="text-[13px] text-muted-foreground">fetched {timeAgo(set.current.fetched_at)}, signature checked, replaced {set.current.previous === "bundled" ? "the image's set" : set.current.previous}</span>{/if}
        <span class="text-[13px] text-muted-foreground sm:ml-auto" data-testid="patch-set-check-result">
          {#if !set.updates}
            Not looking for newer sets (DOCKTRINE_PATCH_UPDATES is off)
          {:else if set.last_check}
            <span class={set.last_check.error || set.last_check.result === "error" ? "text-destructive" : ""}>{results[set.last_check.result] ?? set.last_check.result}{set.last_check.error ? `: ${set.last_check.error}` : ""}</span> · checked {timeAgo(set.last_check.at)}
          {:else}
            Checked for newer signed sets every 6 hours
          {/if}
        </span>
      </div>
      {#if set.running && set.running !== set.version}
        <p class="px-4 sm:px-6 py-2 text-[13px] text-warning border-b" data-testid="patch-set-running">The gateway still runs {set.running === "bundled" ? "the image's set" : set.running}: it gets this one with the next config it accepts.</p>
      {/if}
      {#each refused as r (r.id)}
        <p class="px-4 sm:px-6 py-2 text-[13px] text-destructive border-b" data-testid="patch-set-refused">Set {r.version} was refused, and isn't used: {r.error}</p>
      {/each}
      {#if list.length}
        <table class="w-full text-[13px]" data-testid="patch-set-list">
          <tbody>
            {#each shown as p (p.id)}
              <tr class="border-b last:border-0">
                <td class="pl-4 sm:pl-6 pr-3 py-2 whitespace-nowrap font-mono align-top sm:align-middle">{p.id}</td>
                <td class="px-3 py-2">
                  {p.title}
                  {#if changes?.added.includes(p.id)}<span class="ml-1.5 rounded-full border border-success/40 bg-success/[0.08] px-1.5 text-[11px] text-success">new in {set.version}</span>
                  {:else if changes?.changed.includes(p.id)}<span class="ml-1.5 rounded-full border border-warning/50 bg-warning/[0.08] px-1.5 text-[11px] text-warning">updated</span>{/if}
                  <span class="block sm:hidden">{@render cves(p.cves)}</span>
                </td>
                <td class="px-3 py-2 text-muted-foreground whitespace-nowrap hidden md:table-cell">{p.software}</td>
                <td class="pl-3 pr-4 sm:pr-6 py-2 text-right hidden sm:table-cell">{@render cves(p.cves)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
        {#if list.length > FEW}
          <button class="w-full border-t px-4 py-2 text-[13px] text-link hover:bg-muted/40" onclick={() => (all = !all)}>{all ? "Show fewer" : `Show all ${list.length} patches`}</button>
        {/if}
      {/if}
      {#if changes?.removed.length}
        <p class="px-4 sm:px-6 py-2 text-[13px] text-muted-foreground border-t" data-testid="patch-set-changes">Removed in {set.version}: {changes.removed.join(", ")}</p>
      {/if}
    </div>
  {/if}
</section>

{#snippet cves(list: string[])}
  {#each list as c, i}{#if i}{", "}{/if}<a class="font-mono text-[12px] text-link hover:underline whitespace-nowrap" href="https://nvd.nist.gov/vuln/detail/{c}" target="_blank" rel="noreferrer">{c}</a>{/each}
{/snippet}
