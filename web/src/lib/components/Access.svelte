<script lang="ts">
  import { canEverywhere } from "$lib/session";
  import People from "./access/People.svelte";
  import Teams from "./access/Teams.svelte";
  import Roles from "./access/Roles.svelte";
  import AuditLog from "./access/AuditLog.svelte";
  import Empty from "./ui/Empty.svelte";
  import PageHeader from "./ui/PageHeader.svelte";
  import Tabs from "./ui/Tabs.svelte";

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
          { id: "people", label: "People", href: "#/access/people" },
          { id: "teams", label: "Teams", href: "#/access/teams" },
          { id: "roles", label: "Roles", href: "#/access/roles" },
        ]
      : []),
    ...(audit ? [{ id: "audit", label: "Audit log", href: "#/access/audit" }] : []),
  ]);
  let active = $derived(tabs.find((t) => t.id === tab)?.id ?? tabs[0]?.id);
</script>

<PageHeader title="Access">
  Who can sign in, what each person and team may do, and where. Every change and every sign-in is in the audit log.
</PageHeader>

{#if !tabs.length}
  <Empty title="Nothing here for you">Managing people takes the right to, and so does reading the audit log.</Empty>
{:else}
  <Tabs {tabs} {active} label="Access" />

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
