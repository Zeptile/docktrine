<script lang="ts">
  import { api, ApiError, type NodeMinimum, type ProfileName } from "$lib/api";
  import { capital, count, envHref, list, rank } from "$lib/security";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Choice from "../ui/Choice.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Empty from "../ui/Empty.svelte";
  import Loading from "../ui/Loading.svelte";
  import Section from "../ui/Section.svelte";
  import Table from "../ui/Table.svelte";

  let { node, minimum, open, close, onchange }: { node: string; minimum: ProfileName; open: boolean; close: () => void; onchange: () => Promise<void> } = $props();
  let picked = $state<ProfileName>("docker");
  let working = $state(false);
  let error = $state("");
  // What runs below the picked one, as the API compares it
  let found = $state.raw<NodeMinimum | null>(null);
  let unread = $state("");
  let was = false;
  $effect(() => {
    if (open && !was) { picked = minimum === "docker" ? "default" : minimum; error = ""; }
    was = open;
  });
  $effect(() => {
    if (!open || picked === "docker") return;
    const [n, p] = [node, picked];
    let current = true;
    found = null;
    unread = "";
    api.servers.minimum(n, p).then((r) => current && (found = r), (e) => current && (unread = e instanceof ApiError ? e.message : "no answer"));
    return () => (current = false);
  });

  let lower = $derived(rank(picked) < rank(minimum));
  let below = $derived(found?.profile === picked ? found.below : undefined);

  async function save() {
    working = true;
    error = "";
    const [raised, held] = [!lower, below?.length ?? 0];
    try {
      await api.servers.setMinimum(node, picked);
      toast(`The minimum of ${node} is ${picked === "docker" ? "off" : picked}${raised && held ? `. ${count(held, "app")} below it` : ""}`);
      close();
      await onchange();
    } catch (e) {
      error = e instanceof ApiError ? capital(e.message) : "No answer. It may have changed: look again";
    } finally {
      working = false;
    }
  }
</script>

<Drawer {open} title="Minimum profile" subtitle={node} onclose={close}>
  <div class="space-y-6">
    <p class="text-sm text-muted-foreground">Who deploys an app here with more than the minimum needs the right to reach the node, and is asked to confirm.</p>
    <Choice legend="Minimum" bind:value={picked} options={[
      { id: "docker", label: "None", text: "Anyone who deploys may use every profile." },
      { id: "default", label: "Default", text: "What new nodes have. Nearly every image runs within it." },
      { id: "strict", label: "Strict", text: "For a node with little on it: many images need settings first." },
    ]} />
    {#if picked !== "docker"}
      <Section level={3} title="Below {picked} now" data-testid="below">
        {#if unread}<Alert kind="warning">What runs below it isn't known: {unread}</Alert>
        {:else if !below}<Loading label="Looking at what runs there" />
        {:else if below.length}
          <p class="text-sm text-muted-foreground mb-3">They keep running, and are held to it at their next deploy.</p>
          <Table columns={[{ id: "app", label: "App" }, { id: "what", label: "What it has", card: "plain" }]}>
            {#each below as b (`${b.app}/${b.environment}`)}
              <tr>
                <Cell col="app"><a class="font-medium text-link hover:underline" href={envHref(b.app, b.environment)}>{b.app}/{b.environment}</a></Cell>
                <Cell col="what" class="text-muted-foreground">{b.unknown ? "Not known until its next deploy" : capital(list(b.what))}</Cell>
              </tr>
            {/each}
          </Table>
        {:else}<Empty>Nothing on {node}.</Empty>{/if}
      </Section>
    {/if}
    {#if lower}<Alert kind="warning">This lets everyone who deploys to {node} go below the {minimum} profile. You need the right to reach the node, and confirm it.</Alert>{/if}
    {#if error}<Alert>{error}</Alert>{/if}
  </div>
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Cancel</Button>
    <Button variant={lower ? "destructive" : "default"} disabled={working || picked === minimum} onclick={save}>
      {working ? "Saving…" : lower ? (picked === "docker" ? "Remove the minimum" : "Lower the minimum") : "Set the minimum"}
    </Button>
  {/snippet}
</Drawer>
