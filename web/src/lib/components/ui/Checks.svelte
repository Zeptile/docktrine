<script lang="ts">
  // What was checked before a change, or what goes and stays with it.
  import { AlertTriangle, CircleCheck, CircleX, Info } from "lucide-svelte";
  import type { Check } from "$lib/api";
  import type { Snippet } from "svelte";
  type Line = Omit<Check, "id"> & { id?: string };
  // more: after a line's detail, such as a link to where it's solved
  let { checks, more }: { checks: Line[]; more?: Snippet<[Line]> } = $props();
  const icons = {
    ok: { Icon: CircleCheck, class: "text-success" },
    info: { Icon: Info, class: "text-muted-foreground" },
    warning: { Icon: AlertTriangle, class: "text-warning" },
    failed: { Icon: CircleX, class: "text-destructive" },
  };
</script>

<ul class="space-y-2.5 text-sm" aria-live="polite">
  {#each checks as c (c.id ?? c.title)}
    {@const s = icons[c.status]}
    <li class="flex gap-2">
      <s.Icon class="size-4 mt-0.5 shrink-0 {s.class}" aria-hidden="true" />
      <div class="min-w-0">
        <p class={c.status === "failed" ? "text-destructive font-medium" : ""}>{c.title}</p>
        {#if c.detail}<p class="text-[13px] text-muted-foreground mt-0.5 [overflow-wrap:anywhere]">{c.detail} {@render more?.(c)}</p>{/if}
      </div>
    </li>
  {/each}
</ul>
