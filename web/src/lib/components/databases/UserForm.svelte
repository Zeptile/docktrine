<script lang="ts">
  // A user for a person, or for something that isn't an app here
  import { api, ApiError, type DatabaseContents, type DatabaseDetails, type NewDatabasePassword } from "$lib/api";
  import { innerProblem } from "$lib/databases";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Choice from "../ui/Choice.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import NewPassword from "./NewPassword.svelte";

  let { db, inside, open, busy, onclose, onchange }: { db: DatabaseDetails; inside: DatabaseContents; open: boolean; busy: boolean; onclose: () => void; onchange: () => void } = $props();

  let name = $state("");
  let database = $state("");
  let rights = $state<"read" | "write">("read");
  let limit = $state<number | null>(5);
  let sending = $state(false);
  let refused = $state("");
  let made = $state<NewDatabasePassword | null>(null);

  let list = $derived(inside.databases.filter((d) => d.ours).map((d) => d.name));
  let chosen = $derived(list.includes(database) ? database : (list[0] ?? ""));
  let wrong = $derived(name ? innerProblem(name) || (inside.users.some((u) => u.name === name) ? `There is a user ${name} already` : "") : "");

  $effect(() => {
    if (open) {
      name = database = refused = "";
      rights = "read";
      limit = 5;
      sending = false;
    }
    // Not kept behind a closed drawer
    made = null;
  });

  async function add() {
    if (!name || wrong || !chosen || sending) return;
    sending = true;
    refused = "";
    try {
      made = await api.databases.addUser(db.name, { name, database: chosen, rights, limit: limit ?? 0 });
      onchange();
    } catch (e) {
      refused = e instanceof ApiError ? e.message : "Couldn't add it: the server didn't answer";
    }
    sending = false;
  }
</script>

<Drawer {open} title={made ? `${made.user} is added` : "Add a user"} subtitle="To {db.name}" {onclose}>
  {#if made}
    <NewPassword {made} server={db.name} />
  {:else}
    <form id="user-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); add(); }}>
      <div>
        <label class="label" for="user">Name</label>
        <input id="user" class="input font-mono" placeholder="maria" autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={name} aria-invalid={!!wrong} aria-describedby="user-hint" />
        <p class="hint {wrong ? 'text-destructive' : ''}" id="user-hint">{wrong || "One for each person, so that each can be taken away."}</p>
      </div>
      <div>
        <label class="label" for="user-db">Database</label>
        <select id="user-db" class="input font-mono" value={chosen} onchange={(e) => (database = e.currentTarget.value)}>{#each list as d}<option value={d}>{d}</option>{/each}</select>
        <p class="hint">It can't see the others.</p>
      </div>
      <Choice legend="May" bind:value={rights} options={[{ id: "read", label: "Read", text: "Every table, also ones made later." }, { id: "write", label: "Read and write", text: "Change rows, but not tables. Only the owner changes those." }]} />
      <div>
        <label class="label" for="limit">Connections, at most</label>
        <input id="limit" class="input" type="number" min="1" max={inside.max_connections} bind:value={limit} />
        <p class="hint">Of the {inside.max_connections} that {db.name} takes. Empty for no limit.</p>
      </div>
      {#if refused}<Alert>{refused}</Alert>{/if}
      <p class="text-[13px] text-muted-foreground border-t pt-4">Its password is made here and shown once.</p>
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      {#if made}<Button onclick={onclose}>I've copied it</Button>
      {:else}
        <Button variant="outline" onclick={onclose}>Cancel</Button>
        <Button type="submit" form="user-form" disabled={!name || !!wrong || !chosen || sending || busy}>Add {wrong ? "it" : name || "the user"}</Button>
      {/if}
    </div>
  {/snippet}
</Drawer>
