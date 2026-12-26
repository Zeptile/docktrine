<script lang="ts">
  // The lines other pages get
  import Alert from "$lib/components/ui/Alert.svelte";
  import AppIcon from "$lib/components/ui/AppIcon.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Items from "./parts/Items.svelte";
  import { ENVS, MACHINES, envHref, machineHref } from "./data";
  import { attention, machineState } from "./security";
  let alerts = attention(MACHINES, ENVS).now.filter((i) => i.id.startsWith("looser") || i.id === "tor-2 runc");
</script>

<PageHeader title="On other pages">What the pages there are now say about security: a line and a link each, never the whole thing twice.</PageHeader>
<div class="space-y-8">
  <Section title="Dashboard: Alerts">
    {#snippet lead()}The two kinds there are, in words, with a button to where it's solved.{/snippet}
    <Items items={alerts} />
  </Section>
  <Section title="Apps: a row in quarantine">
    <div class="riveted px-4 sm:px-6 py-3 flex flex-wrap items-center justify-between gap-3 text-sm">
      <a href={envHref("wiki/production")} class="inline-flex items-center gap-2 font-medium hover:text-link"><AppIcon app="wiki" class="size-4 text-brass" />wiki/production</a>
      <State level="bad" text="In quarantine, not everywhere" />
    </div>
  </Section>
  <Section title="Nodes: a line on each node's card">
    <dl class="riveted px-4 sm:px-6 py-4 text-sm space-y-3">
      {#each MACHINES.filter((m) => m.name) as m (m.name)}
        <div><dt class="text-[13px] text-muted-foreground">Security of {m.name}</dt><dd class="mt-0.5 flex flex-wrap items-baseline gap-x-2"><State level={machineState(m).level} text={machineState(m).text} /> <a href={machineHref(m)} class="text-link hover:underline">Checks</a></dd></div>
      {/each}
    </dl>
  </Section>
  <Section title="Network: a node's drawer">
    {#snippet lead()}Isolation stays there. The node's own ports move to its security page, and leave this line.{/snippet}
    <p class="riveted px-4 sm:px-6 py-4 text-sm">The node's own ports are <span class="text-warning font-medium">open</span> to its containers. <a href={machineHref("tor-1")} class="text-link hover:underline">Security of tor-1</a></p>
  </Section>
  <Section title="Containers, and a shell of one in quarantine">
    <Alert kind="warning">wiki/production is in quarantine, so its containers can't be started, stopped or opened. <a class="underline underline-offset-2 font-medium" href={envHref("wiki/production")}>Its quarantine</a></Alert>
  </Section>
</div>
