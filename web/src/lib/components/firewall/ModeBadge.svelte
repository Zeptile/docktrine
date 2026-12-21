<script lang="ts">
  // A firewall mode at a glance: a shield and the word, in its colour.
  import type { FirewallMode } from "$lib/api";
  import { ShieldCheck, ShieldAlert, ShieldOff } from "lucide-svelte";

  let { mode, size = "sm" }: { mode: FirewallMode; size?: "sm" | "lg" } = $props();
  const look = {
    block: { icon: ShieldCheck, label: "Block", class: "text-success border-success/40 bg-success/[0.08]" },
    detect: { icon: ShieldAlert, label: "Detect", class: "text-warning border-warning/50 bg-warning/[0.08]" },
    off: { icon: ShieldOff, label: "Off", class: "text-muted-foreground border-border bg-muted/40" },
  };
  let l = $derived(look[mode] ?? look.off);
</script>

<span class="inline-flex items-center gap-1.5 rounded-full border font-medium whitespace-nowrap {l.class} {size === 'lg' ? 'px-3 py-1 text-sm' : 'px-2 py-0.5 text-[12px]'}" data-testid="mode" data-mode={mode}>
  <l.icon class={size === "lg" ? "size-4" : "size-3.5"} aria-hidden="true" />{l.label}
</span>
