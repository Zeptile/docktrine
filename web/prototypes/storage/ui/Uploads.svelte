<script lang="ts">
  // Files on their way, each with how far it is, and a way to stop it or try
  // it again
  import { bytes } from "$lib/format";
  import Button from "$lib/components/ui/Button.svelte";
  import State from "$lib/components/ui/State.svelte";
  import type { Upload } from "../model";
  let { uploads, stop, again }: { uploads: Upload[]; stop: (u: Upload) => void; again: (u: Upload) => void } = $props();
</script>

<ul class="riveted px-4 sm:px-6 py-1.5 text-[13px]" aria-label="Uploads" aria-live="polite">
  {#each uploads as u (u.id)}
    <li class="border-b last:border-0 py-2.5 grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1.5">
      <span class="font-medium [overflow-wrap:anywhere]">{u.name}</span>
      <span class="row-span-2">
        {#if u.state === "failed"}<Button size="sm" variant="outline" onclick={() => again(u)}>Go on</Button>
        {:else}<Button size="sm" variant="ghost" onclick={() => stop(u)}>{u.state === "done" ? "Put away" : "Stop"}</Button>{/if}
      </span>
      {#if u.state === "sending"}
        <span class="flex items-center gap-3 text-muted-foreground tabular-nums">
          <span class="h-1.5 grow max-w-xs rounded-full bg-foreground/10 overflow-hidden" role="progressbar" aria-label={u.name} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round((u.sent / u.bytes) * 100)}>
            <span class="block h-full bg-brass" style="width: {(u.sent / u.bytes) * 100}%"></span>
          </span>
          {bytes(u.sent)} of {bytes(u.bytes)}
        </span>
      {:else}<span><State level={u.state === "done" ? "ok" : "bad"} text={u.state === "done" ? `uploaded, ${bytes(u.bytes)}` : (u.message ?? "failed")} /></span>{/if}
    </li>
  {/each}
</ul>
