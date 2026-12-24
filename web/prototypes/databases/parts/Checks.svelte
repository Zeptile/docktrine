<script lang="ts">
  // What was checked before a change, or what it will do. Launch's preflight
  // list, without the asking.
  import { AlertTriangle, CircleCheck, CircleX, Info } from "lucide-svelte";
  import type { Check } from "$lib/api";
  let { checks }: { checks: Omit<Check, "id">[] } = $props();
  const icons = {
    ok: { Icon: CircleCheck, class: "text-success" },
    info: { Icon: Info, class: "text-muted-foreground" },
    warning: { Icon: AlertTriangle, class: "text-warning" },
    failed: { Icon: CircleX, class: "text-destructive" },
  };
</script>

<ul class="space-y-2.5 text-sm" aria-live="polite">
  {#each checks as c (c.title)}
    {@const s = icons[c.status]}
    <li class="flex gap-2">
      <s.Icon class="size-4 mt-0.5 shrink-0 {s.class}" aria-hidden="true" />
      <div class="min-w-0">
        <p class={c.status === "failed" ? "text-destructive font-medium" : ""}>{c.title}</p>
        {#if c.detail}<p class="text-[13px] text-muted-foreground mt-0.5">{c.detail}</p>{/if}
      </div>
    </li>
  {/each}
</ul>
