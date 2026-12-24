<script lang="ts">
  // The environment's Shell tab, with psql in it
  import Alert from "$lib/components/ui/Alert.svelte";
  import { primary, type Db } from "../data";
  import Terminal from "../parts/Terminal.svelte";
  let { db }: { db: Db } = $props();
  let dbname = $derived(db.databases[0]?.name ?? "postgres");
</script>

{#if primary(db)?.level === "bad"}
  <Alert>The console is on the primary, and {primary(db)?.node} doesn't answer.</Alert>
{:else}
  <Alert kind="warning" class="mb-4">You are <code>postgres</code> here, the superuser: you can read and change every app's data.</Alert>
  <Terminal>
    {#snippet bar()}<span class="inline-flex items-center gap-2.5"><span class="light light-live"></span>psql on {db.name}, {primary(db)?.node}</span>{/snippet}
{`psql (${db.version} (Debian ${db.version}-1.pgdg13+1))
Type "help" for help.

postgres=# \\c ${dbname}
You are now connected to database "${dbname}" as user "postgres".
${dbname}=# `}
  </Terminal>
  <p class="hint">The console ends when you leave this tab, and after 30 minutes without input. From a terminal: <code>docktrine db console {db.name}</code></p>
{/if}
