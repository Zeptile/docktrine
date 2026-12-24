<script lang="ts">
  // Starts looking as someone; only for admins in their own session
  import { me } from "$lib/session";
  import { startViewAs, type ViewKind } from "$lib/viewas";
  import Button from "./ui/Button.svelte";
  import { Eye } from "lucide-svelte";

  interface Props {
    kind: ViewKind;
    id: number;
    name: string;
    // Only the icon, in a row of others
    icon?: boolean;
    label?: string;
  }
  let { kind, id, name, icon = false, label = "View as" }: Props = $props();
</script>

{#if $me?.can_view_as}
  {#if icon}
    <Button size="sm" variant="ghost" title="View as {name}" aria-label="View as {name}" onclick={() => startViewAs(kind, id)}><Eye /></Button>
  {:else}
    <Button size="sm" variant="outline" aria-label="{label} {name}" title="See Docktrine as {name} does, read-only" onclick={() => startViewAs(kind, id)}><Eye /> {label}</Button>
  {/if}
{/if}
