<script lang="ts">
  // One plate of fields that all have a good default but the name. What can
  // be changed afterwards isn't asked: the text at the end says where it is.
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import FormSection from "$lib/components/ui/FormSection.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Segments from "$lib/components/ui/Segments.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";

  let { view }: { view: string } = $props();
  let failing = $derived(view === "failing");

  let name = $state("");
  let node = $state("tor-1");
  let version = $state("18");
  let memory = $state("2");
  let cpus = $state("2");
  $effect(() => { if (failing) { name = "forum-db"; memory = "8"; } });

  // As the API's: lowercase, digits and dashes, not the replicas' -ro
  let wrong = $derived(
    !name ? "" : !/^[a-z][a-z0-9-]{0,39}$/.test(name) ? "Lowercase letters, digits and dashes, up to 40, starting with a letter"
    : name.endsWith("-ro") ? "Names ending in -ro are for replicas" : name === "shop-db" ? "There is a shop-db already" : ""
  );
  let room = $derived(Number(memory) <= 4);
</script>

<PageHeader title="Create a database" back={{ href: "#/databases", label: "Databases" }}>
  A PostgreSQL server of its own, on one node. Apps are linked to it afterwards, each with its own database and user.
</PageHeader>

{#if view === "viewer"}
  <Alert>Creating a database needs the deployer role.</Alert>
{:else}
  <div class="space-y-8 max-w-4xl">
    <FormSection title="The database" onsubmit={() => name && !wrong && room && (location.hash = "#/databases/status-db")}>
      <div class="sm:col-span-2">
        <label class="label" for="name">Name</label>
        <input id="name" class="input font-mono" placeholder="shop-db" autocomplete="off" spellcheck="false" bind:value={name} aria-invalid={!!wrong} aria-describedby="name-hint" />
        <p class="hint {wrong ? 'text-destructive' : ''}" id="name-hint">{#if wrong}{wrong}{:else}Apps reach it at <span class="font-mono text-foreground">{name || "shop-db"}.internal</span>. The name can't be changed later.{/if}</p>
      </div>
      <div>
        <label class="label" for="node">Node</label>
        <select id="node" class="input" bind:value={node}><option>tor-1</option><option>tor-2</option><option>mtl-1</option></select>
        <p class="hint">Its data stays on this node's disk. Pick the one its apps are on.</p>
      </div>
      <div>
        <label class="label" for="version">PostgreSQL</label>
        <select id="version" class="input" bind:value={version}><option value="18">18.7, recommended</option><option value="19">19.1, the newest</option><option value="17">17.9</option><option value="16">16.12</option><option value="15">15.16, supported until November 2027</option></select>
        <p class="hint">Docktrine can't move a database to another major version yet.</p>
      </div>
      <div>
        <span class="label" id="memory">Memory</span>
        <Segments labelledby="memory" bind:value={memory} options={[{ id: "0.5", label: "512 MB" }, { id: "1", label: "1 GB" }, { id: "2", label: "2 GB" }, { id: "4", label: "4 GB" }, { id: "8", label: "8 GB" }]} />
        <p class="hint">PostgreSQL's own settings follow from it. You can change it later, with a restart.</p>
      </div>
      <div>
        <span class="label" id="cpus">CPUs, at most</span>
        <Segments labelledby="cpus" bind:value={cpus} options={[{ id: "1", label: "1" }, { id: "2", label: "2" }, { id: "4", label: "4" }, { id: "0", label: "No limit" }]} />
      </div>
      <div class="sm:col-span-2 border-t pt-4">
        <h3 class="text-sm font-semibold mb-2.5">Checks on {node}</h3>
        <Checks
          checks={[
            name && !wrong ? { status: "ok", title: `The name ${name} is free` } : { status: "info", title: "Give it a name first" },
            room
              ? { status: "ok", title: `Enough memory: ${memory === "0.5" ? "512 MB" : memory + " GB"} of the 5.2 GiB that is free` }
              : { status: "failed", title: `Not enough memory: ${node} has 5.2 GiB free, and this needs 8 GB`, detail: "Choose 4 GB or less, or another node: mtl-1 has 9.8 GiB free." },
            { status: "ok", title: "Enough disk: 180 GiB free" },
            { status: "info", title: "Snapshots every night, kept on the node for 7 days", detail: "Add S3 on its Snapshots tab, so they survive losing the node." },
          ]}
        />
      </div>
      {#snippet actions()}
        <Button variant="outline" href="#/databases">Cancel</Button>
        <Button type="submit" disabled={!name || !!wrong || !room}>Create {name || "it"}</Button>
      {/snippet}
    </FormSection>
  </div>
{/if}
