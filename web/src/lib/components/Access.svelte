<script lang="ts">
  import { canEverywhere } from "$lib/session";
  import People from "./access/People.svelte";
  import Teams from "./access/Teams.svelte";
  import Roles from "./access/Roles.svelte";
  import AuditLog from "./access/AuditLog.svelte";
  import { Users, UsersRound, ShieldCheck, ScrollText } from "lucide-svelte";

  interface Props {
    tab?: string;
    // A person or team to open, or audit filters ("actor_id=3")
    item?: string;
  }
  let { tab, item }: Props = $props();

  let manage = $derived($canEverywhere("users.manage"));
  let audit = $derived($canEverywhere("audit.view"));

  let tabs = $derived([
    ...(manage
      ? [
          { id: "people", label: "People", icon: Users },
          { id: "teams", label: "Teams", icon: UsersRound },
          { id: "roles", label: "Roles", icon: ShieldCheck },
        ]
      : []),
    ...(audit ? [{ id: "audit", label: "Audit log", icon: ScrollText }] : []),
  ]);
  let active = $derived(tabs.find((t) => t.id === tab)?.id ?? tabs[0]?.id);
</script>

<header class="mb-8">
  <h1 class="page-title">Access</h1>
  <p class="text-muted-foreground mt-1.5 max-w-2xl">
    Who can sign in, what each person and team may do, and where. Every change and every sign-in is in the audit log.
  </p>
</header>

{#if !tabs.length}
  <p class="text-muted-foreground">You don't have access to manage users or read the audit log.</p>
{:else}
  <nav class="flex gap-1 border-b mb-8 overflow-x-auto overflow-y-hidden" aria-label="Access sections">
    {#each tabs as t}
      <a
        href="#/access/{t.id}"
        aria-current={active === t.id ? "page" : undefined}
        class="flex items-center gap-2 px-2.5 sm:px-3.5 h-10 -mb-px border-b-2 text-sm whitespace-nowrap
          {active === t.id ? 'border-brass font-semibold text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}"
      >
        <t.icon class="w-4 h-4 hidden sm:block" />
        {t.label}
      </a>
    {/each}
  </nav>

  {#if active === "people"}
    <People open={item} />
  {:else if active === "teams"}
    <Teams open={item} />
  {:else if active === "roles"}
    <Roles open={item} />
  {:else if active === "audit"}
    <AuditLog initial={item} />
  {/if}
{/if}
