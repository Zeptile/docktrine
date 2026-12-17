<script lang="ts">
  import type { Scope } from "$lib/api";
  import { scopeLabel } from "$lib/access";
  import { Globe, X, Users } from "lucide-svelte";

  interface Props {
    role: string;
    scope: Scope;
    team?: string;
    onremove?: () => void;
    size?: "sm" | "md";
  }
  let { role, scope, team, onremove, size = "md" }: Props = $props();

  // Built-in roles get a fixed shade, custom roles the brass outline
  const tone: Record<string, string> = {
    admin: "bg-foreground text-background border-foreground",
    deployer: "bg-plate-deep/70 text-foreground border-plate-deep",
    viewer: "bg-muted text-muted-foreground border-border",
  };
  let global = $derived(scope.kind === "global" || !scope.kind);
</script>

<span
  class="inline-flex items-stretch rounded-md border overflow-hidden max-w-full align-middle
    {size === 'sm' ? 'text-[11.5px] h-6' : 'text-[12.5px] h-7'} {tone[role] ? 'border-border' : 'border-brass/60'}"
  title="{role} {global ? 'everywhere' : 'on ' + scopeLabel(scope)}{team ? ', through team ' + team : ''}"
>
  <span class="px-2 flex items-center font-semibold {tone[role] ?? 'bg-brass/10 text-foreground'}">{role}</span>
  <span class="px-2 flex items-center gap-1 bg-card min-w-0 {global ? 'text-muted-foreground' : 'font-mono'}">
    {#if global}<Globe class="w-3 h-3 shrink-0" aria-hidden="true" />{/if}
    <span class="truncate">{global ? "everywhere" : scopeLabel(scope)}</span>
    {#if team}
      <span class="flex items-center gap-0.5 text-muted-foreground font-sans whitespace-nowrap"><Users class="w-3 h-3" aria-hidden="true" /><span class="sr-only">through team</span>{team}</span>
    {/if}
  </span>
  {#if onremove}
    <button
      class="px-1.5 bg-card border-l hover:bg-destructive hover:text-destructive-foreground text-muted-foreground"
      onclick={onremove}
      aria-label="Remove {role} {global ? 'everywhere' : 'on ' + scopeLabel(scope)}"
      title="Remove this grant"
    >
      <X class="w-3 h-3" />
    </button>
  {/if}
</span>
