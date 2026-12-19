<script lang="ts">
  // The virtual patch set on the Firewall page: which one the gateway gets
  // (the image's, or a newer one published between releases), what it
  // changed, and the patches in it. routes.manage may look for a newer one.
  import { onMount } from "svelte";
  import { api, ApiError, type PatchSetView, type WAFPatch } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import Button from "../ui/Button.svelte";
  import { RefreshCw } from "lucide-svelte";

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
  let refused = $derived((set?.history ?? []).filter((h) => h.status === "refused").slice(0, 3));
  const results: Record<string, string> = {
    "up-to-date": "up to date",
    applied: "applied",
    waiting: "recorded; the load balancer will get it once it takes changes again",
    refused: "refused by the gateway",
    unsupported: "not available",
    error: "failed",
  };
</script>

<section class="mb-8" aria-labelledby="fw-patches-title">
  <div class="flex items-baseline justify-between gap-3 mb-3">
    <h2 class="section-title" id="fw-patches-title">Virtual patches</h2>
    {#if manage && set?.updates}
      <Button size="sm" variant="ghost" onclick={check} disabled={checking} data-testid="patch-set-check"><RefreshCw /> {checking ? "Checking…" : "Check now"}</Button>
    {/if}
  </div>
  {#if error}
    <p class="text-sm text-destructive">{error}</p>
  {:else if set}
    <div class="riveted px-4 sm:px-6 py-4 text-sm space-y-2" data-testid="patch-set">
      <p>
        {#if set.current}
          Set <span class="font-medium" data-testid="patch-set-version">{set.version}</span>
          <span class="text-muted-foreground">· fetched {timeAgo(set.current.fetched_at)}, signature checked · replaced {set.current.previous === "bundled" ? "the image's set" : set.current.previous}</span>
        {:else}
          <span class="font-medium" data-testid="patch-set-version">Bundled</span>
          <span class="text-muted-foreground">with the gateway's image</span>
        {/if}
      </p>
      {#if changes && (changes.added.length || changes.changed.length || changes.removed.length)}
        <p data-testid="patch-set-changes">
          {#if changes.added.length}<span class="text-success">Added {changes.added.join(", ")}</span>{/if}
          {#if changes.changed.length}<span class="text-warning">{changes.added.length ? " · " : ""}Changed {changes.changed.join(", ")}</span>{/if}
          {#if changes.removed.length}<span class="text-muted-foreground">{changes.added.length || changes.changed.length ? " · " : ""}Removed {changes.removed.join(", ")}</span>{/if}
        </p>
      {/if}
      {#if set.running && set.running !== set.version}
        <p class="text-warning" data-testid="patch-set-running">The gateway still runs {set.running === "bundled" ? "the image's set" : set.running}: it gets this one with the next config it accepts.</p>
      {/if}
      {#each refused as r (r.id)}
        <p class="text-destructive" data-testid="patch-set-refused">Set {r.version} was refused, and isn't used: {r.error}</p>
      {/each}
      <p class="text-muted-foreground" data-testid="patch-set-check-result">
        {#if !set.updates}
          Docktrine doesn't look for newer sets (DOCKTRINE_PATCH_UPDATES is off): the image's set stays until the next release.
        {:else if set.last_check}
          Checked {timeAgo(set.last_check.at)}: {results[set.last_check.result] ?? set.last_check.result}{set.last_check.newest ? ` (newest published: ${set.last_check.newest})` : ""}{set.last_check.error ? ` (${set.last_check.error})` : ""}.
        {:else}
          Docktrine looks for a newer signed set every 6 hours.
        {/if}
      </p>
      {#if list.length}
        <details>
          <summary class="cursor-pointer text-link">{list.length} patches</summary>
          <ul class="mt-2 space-y-1" data-testid="patch-set-list">
            {#each list as p (p.id)}
              <li>
                <span class="font-mono text-[12px]">{p.id}</span>
                {#if changes?.added.includes(p.id)}<span class="text-[11px] text-success">new</span>{:else if changes?.changed.includes(p.id)}<span class="text-[11px] text-warning">changed</span>{/if}
                {p.title} <span class="text-muted-foreground">({p.cves.join(", ")})</span>
              </li>
            {/each}
          </ul>
        </details>
      {/if}
    </div>
  {/if}
</section>
