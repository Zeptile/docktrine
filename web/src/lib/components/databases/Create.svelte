<script lang="ts">
  // One plate of fields that all have a good default but the name. What can
  // be changed afterwards isn't asked.
  import { onMount } from "svelte";
  import { api, ApiError, type Check, type DatabaseRequest } from "$lib/api";
  import { nameProblem, primary } from "$lib/databases";
  import { formatMB } from "$lib/launch";
  import { can } from "$lib/session";
  import Preflight from "../launch/Preflight.svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Checks from "../ui/Checks.svelte";
  import FormSection from "../ui/FormSection.svelte";
  import Loading from "../ui/Loading.svelte";
  import PageHeader from "../ui/PageHeader.svelte";
  import Segments from "../ui/Segments.svelte";

  // One that couldn't be created, to try again
  let { like }: { like?: string } = $props();

  let options = $state<Awaited<ReturnType<typeof api.databases.options>> | null>(null);
  let nodes = $state<string[]>([]);
  let loadError = $state<string | null>(null);
  let error = $state<string | null>(null);
  let creating = $state(false);

  let name = $state("");
  let node = $state("");
  let version = $state("");
  let memory = $state("2048");
  let cpus = $state("2");

  let allowed = $derived($can("databases.manage"));

  onMount(async () => {
    if (!allowed) return;
    try {
      const [o, servers, again] = await Promise.all([
        api.databases.options(), api.servers.list(), like ? api.databases.get(like).catch(() => null) : null,
      ]);
      // With a grant on a node only that one; with one on a name, any
      const mine = servers.filter((s) => $can("databases.manage", { server: s.name }));
      const list = mine.length ? mine : servers;
      nodes = list.map((s) => s.name);
      node = (list.find((s) => s.is_default) ?? list[0])?.name ?? "";
      version = (o.versions.find((v) => v.default) ?? o.versions[0]).major;
      if (again) {
        name = again.name;
        version = again.version;
        cpus = String(again.cpus);
        memory = String(again.memory_mb);
        if (nodes.includes(primary(again)?.server ?? "")) node = primary(again)!.server;
      }
      options = o;
    } catch (e) {
      loadError = e instanceof ApiError ? e.message : "the server didn't answer";
    }
  });

  const YEAR = 365 * 24 * 3600_000;
  function versionLabel(v: { minor: string; end_of_life: string; default?: boolean }, i: number) {
    const end = new Date(v.end_of_life);
    if (v.default) return `${v.minor}, recommended`;
    if (end.getTime() - Date.now() < YEAR) return `${v.minor}, supported until ${end.toLocaleDateString("en", { month: "long", year: "numeric" })}`;
    return i === 0 ? `${v.minor}, the newest` : v.minor;
  }

  // The usual ones, and one it was asked with before
  const withValue = (list: string[], value: string) => (list.includes(value) ? list : [...list, value].sort((a, b) => Number(a) - Number(b)));
  let sizes = $derived(withValue((options?.memory_mb ?? []).filter((mb) => mb <= 8192).map(String), memory).map((id) => ({ id, label: formatMB(Number(id)) })));
  let cores = $derived([...withValue(["1", "2", "4"], cpus === "0" ? "1" : cpus).map((id) => ({ id, label: id })), { id: "0", label: "No limit" }]);

  let wrong = $derived(name ? nameProblem(name) : "");
  let request = $derived<DatabaseRequest | null>(name && !wrong && node && version ? { name, node, version, memory_mb: Number(memory), cpus: Number(cpus) } : null);
  let checks = $state<Check[]>([]);
  let checking = $state(false);
  let ready = $derived(!!request && !checking && checks.length > 0 && !checks.some((c) => c.status === "failed"));

  async function create() {
    if (!request || !ready || creating) return;
    creating = true;
    error = null;
    try {
      await api.databases.create(request);
      location.hash = `#/databases/${request.name}`;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't create it: the server didn't answer";
      creating = false;
    }
  }
</script>

<PageHeader title="Create a database" back={{ href: "#/databases", label: "Databases" }}>
  A PostgreSQL server of its own, on one node. Apps are linked to it afterwards, each with its own database and user.
</PageHeader>

{#if !allowed}
  <Alert>Creating a database needs the deployer role.</Alert>
{:else if loadError}
  <Alert>Couldn't load what a database can have: {loadError}</Alert>
{:else if !options}
  <Loading />
{:else}
  <div class="space-y-8 max-w-4xl">
    <FormSection title="The database" onsubmit={create} {error}>
      <div class="sm:col-span-2">
        <label class="label" for="name">Name</label>
        <input id="name" class="input font-mono" placeholder="shop-db" autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={name} aria-invalid={!!wrong} aria-describedby="name-hint" />
        <p class="hint {wrong ? 'text-destructive' : ''}" id="name-hint">{#if wrong}{wrong}{:else}Apps reach it at <span class="font-mono text-foreground">{name || "shop-db"}.internal</span>. The name can't be changed later.{/if}</p>
      </div>
      <div>
        <label class="label" for="node">Node</label>
        <select id="node" class="input" bind:value={node}>{#each nodes as n}<option value={n}>{n}</option>{/each}</select>
        <p class="hint">Its data stays on this node's disk. Pick the one its apps are on.</p>
      </div>
      <div>
        <label class="label" for="version">PostgreSQL</label>
        <select id="version" class="input" bind:value={version}>{#each options.versions as v, i (v.major)}<option value={v.major}>{versionLabel(v, i)}</option>{/each}</select>
        <p class="hint">Docktrine can't move a database to another major version yet.</p>
      </div>
      <div>
        <span class="label" id="memory">Memory</span>
        <Segments labelledby="memory" bind:value={memory} options={sizes} />
        <p class="hint">PostgreSQL's own settings follow from it. The CLI takes any other size.</p>
      </div>
      <div>
        <span class="label" id="cpus">CPUs, at most</span>
        <Segments labelledby="cpus" bind:value={cpus} options={cores} />
      </div>
      <div class="sm:col-span-2" data-testid="checks">
        {#if request}
          <Preflight {request} check={api.databases.preflight} bind:checks bind:checking />
        {:else}
          <div class="mt-5 pt-5 border-t"><Checks checks={[{ status: "info", title: wrong ? "Give it another name first" : "Give it a name, and the node is checked for room" }]} /></div>
        {/if}
      </div>
      {#snippet actions()}
        <Button variant="outline" href="#/databases">Cancel</Button>
        <Button type="submit" disabled={!ready || creating}>{creating ? "Creating" : "Create"} {wrong ? "it" : name || "it"}</Button>
      {/snippet}
    </FormSection>
  </div>
{/if}
