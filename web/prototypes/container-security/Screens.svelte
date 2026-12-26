<script lang="ts">
  // The way in: every screen and situation, by address
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import { SCREENS } from "./screens";
</script>

<PageHeader title="Security screens">A prototype with made-up data. Nothing here talks to a server, and buttons only say what they would do.</PageHeader>
<div class="space-y-8">
  {#each SCREENS as g (g.title)}
    <Section title={g.title}>
      <ul class="riveted px-4 sm:px-6 py-2 text-sm divide-y">
        {#each g.screens as s (s.to)}
          <li class="py-2 flex flex-wrap gap-x-4"><a href={s.to} class="text-link hover:underline">{s.label}</a><span class="text-muted-foreground">{s.note ?? ""}</span></li>
        {/each}
      </ul>
    </Section>
  {/each}
</div>
