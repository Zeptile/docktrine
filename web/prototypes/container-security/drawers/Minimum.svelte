<script lang="ts">
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { toast } from "$lib/toast";
  import { ENVS, envHref, nameOf, type Machine, type Profile } from "../data";
  import { capital, count, limits, list, ofService, rank } from "../security";

  let { machine: m, open, close }: { machine: Machine; open: boolean; close: () => void } = $props();
  let picked = $state<Profile>("docker");
  $effect(() => { if (open) picked = m.minimum === "docker" ? "default" : m.minimum; });
  let lower = $derived(rank(picked) < rank(m.minimum));
  let raise = $derived(rank(picked) > rank(m.minimum));

  // The API says it for any profile: GET /nodes/:name/minimum?profile=
  let below = $derived(ENVS.filter((e) => e.nodes.some((n) => n.node === m.name)).flatMap((e) => {
    const n = e.nodes.find((x) => x.node === m.name)!;
    if (n.unknown) return [{ name: nameOf(e), profile: e.security.profile, what: "", unknown: true }];
    const parts = e.services ?? [""];
    const what = parts.filter((s) => rank(ofService(e.security, s).profile) < rank(picked))
      .map((s) => (s ? `runs ${s} with the ${ofService(e.security, s).profile} profile` : `runs with the ${e.security.profile} profile: ${limits(e.security)[0].toLowerCase()}`));
    return what.length ? [{ name: nameOf(e), profile: e.security.profile, what: capital(list(what)), unknown: false }] : [];
  }));
</script>

<Drawer {open} title="Minimum profile" subtitle={m.name} onclose={close}>
  <div class="space-y-6">
    <p class="text-sm text-muted-foreground">Who deploys an app here with more than the minimum needs the right to reach the node, and is asked to confirm.</p>
    <Choice legend="Minimum" bind:value={picked} options={[
      { id: "docker", label: "None", text: "Anyone who deploys may use every profile." },
      { id: "default", label: "Default", text: "What new nodes have. Nearly every image runs within it." },
      { id: "strict", label: "Strict", text: "For a node with little on it: many images need settings first." },
    ]} />
    {#if picked !== "docker"}
      <Section level={3} title="Below {picked} now" data-testid="below">
        {#if below.length}
          <p class="text-sm text-muted-foreground mb-3">They keep running, and are held to it at their next deploy.</p>
          <Table columns={[{ id: "app", label: "App" }, { id: "what", label: "What it has", card: "plain" }]}>
            {#each below as b (b.name)}
              <tr>
                <Cell col="app"><a class="font-medium text-link hover:underline" href={envHref(b.name)}>{b.name}</a></Cell>
                <Cell col="what" class="text-muted-foreground">{b.unknown ? "Not known until its next deploy" : b.what}</Cell>
              </tr>
            {/each}
          </Table>
        {:else}<Empty>Nothing on {m.name}.</Empty>{/if}
      </Section>
    {/if}
    {#if lower}<Alert kind="warning">This lets everyone who deploys to {m.name} go below the {m.minimum} profile. You need the right to reach the node, and confirm it.</Alert>{/if}
  </div>
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Cancel</Button>
    <Button variant={lower ? "destructive" : "default"} disabled={!lower && !raise} onclick={() => { close(); toast(`The minimum of ${m.name} is ${picked === "docker" ? "off" : picked}${raise && below.length ? `. ${capital(count(below.length, "app"))} below it` : ""}`); }}>
      {lower ? (picked === "docker" ? "Remove the minimum" : "Lower the minimum") : "Set the minimum"}
    </Button>
  {/snippet}
</Drawer>
