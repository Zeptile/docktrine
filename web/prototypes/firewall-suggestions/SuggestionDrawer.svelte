<script lang="ts">
  // One suggestion: what speaks for it and against, what it covers, and how
  // to add it
  import { timeAgo } from "$lib/format";
  import Button from "$lib/components/ui/Button.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import Lines from "$lib/components/ui/Lines.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import State from "$lib/components/ui/State.svelte";
  import { plural, section, sentence, snippet, type RouteSuggestions, type Suggestion } from "./suggestions";

  let { open, suggestion: s, view, file, mayPutAway, mayAllow, onclose, onaway, onallow }: {
    open: boolean;
    suggestion: Suggestion;
    view: RouteSuggestions;
    // Whether the app has a docktrine.yaml
    file: boolean;
    mayPutAway: boolean;
    // A route that isn't an app's, and one may change it
    mayAllow: boolean;
    onclose: () => void;
    onaway: () => void;
    onallow: () => void;
  } = $props();

  let events = $derived(`#/firewall/events?route=${view.route_id}&rule=${s.rule}&window=7d`);
  let reasons = $derived([
    ...s.for.map((t) => ({ status: "ok" as const, title: sentence(t) })),
    ...s.against.map((t) => ({ status: "warning" as const, title: sentence(t) })),
  ]);
  let covers = $derived([
    ...(s.joined ? ["It covers everything under it, also what nobody asked for yet"] : []),
    ...(s.also_count ? [`It covers ${s.also.join(", ")}${s.also_count > s.also.length ? ` and ${s.also_count - s.also.length} more` : ""}`] : []),
  ]);
</script>

<Drawer {open} title="Rule {s.rule} {s.path ? `under ${s.path}` : 'all over the route'}" subtitle="On {view.route_name}" {onclose}>
  <div class="space-y-8" data-testid="suggestion-detail">
    <div class="space-y-4">
      <p class="text-sm">{s.message}</p>
      <Facts bare>
        <Fact label="Answer"><State level={s.answer === "likely" ? "ok" : "warn"} text={s.answer === "likely" ? "Likely the app's own" : "Unclear"} /></Fact>
        <Fact label={view.mode === "block" ? "Refused" : "Would refuse"}>{plural(s.requests, "request")}</Fact>
        <Fact label="Visitors">{s.visitors.toLocaleString()}<span class="block text-[12px] text-muted-foreground">{#if s.customers}{s.customers} used the app before, {s.sessions} with a session{:else if s.unknown}Not known if they use the app{:else}None used the app before{/if}</span></Fact>
        <Fact label="Last"><span title={s.last}>{timeAgo(s.last)}</span><span class="block text-[12px] text-muted-foreground" title={s.first}>First {timeAgo(s.first)}</span></Fact>
      </Facts>
    </div>

    <Section title={s.answer === "likely" ? "Why it's likely" : "Why it's unclear"} level={3}>
      <Checks checks={reasons} />
    </Section>

    <Section title="What it matched" level={3}>
      <dl class="text-[13px] space-y-2">
        {#each [["In", s.variables, s.variables.length], ["Methods", s.methods, s.methods.length], ["Paths", s.paths.slice(0, 5), s.path_count]] as const as [label, list, n] (label)}
          {#if list.length}
            <div class="grid grid-cols-[5rem_minmax(0,1fr)] gap-x-3">
              <dt class="text-muted-foreground">{label}</dt>
              <dd class="font-mono [overflow-wrap:anywhere]">{#each list as x (x)}<span class="block">{x}</span>{/each}{#if n > list.length}<span class="block font-sans text-muted-foreground">and {n - list.length} more</span>{/if}</dd>
            </div>
          {/if}
        {/each}
      </dl>
    </Section>

    {#if s.exclusion}
      <Section title="Allow it" level={3}>
        <div class="space-y-3">
          <p class="text-sm">This turns rule {s.rule} off under <span class="font-mono [overflow-wrap:anywhere]">{s.exclusion.path}</span>. Every other rule stays on there.</p>
          {#each covers as c (c)}<p class="text-[13px] text-muted-foreground [overflow-wrap:anywhere]">{c}.</p>{/each}
          {#if view.app}
            <Lines text={snippet([s])} label="Add under {section(view.env ?? '')} in {view.app}'s docktrine.yaml, then deploy" />
            {#if !file}<p class="text-[13px] text-muted-foreground">The app was launched here and has no docktrine.yaml yet: it needs one for this.</p>{/if}
          {:else if !mayAllow}
            <p class="text-[13px] text-muted-foreground">Changing this route takes the <code>routes.manage</code> permission.</p>
          {/if}
        </div>
      </Section>
    {:else}
      <p class="footnote">Look at its events. If the requests are yours, {#if view.app}add the exclusion to docktrine.yaml by hand{:else}an event has <strong>Allow this rule</strong>{/if}: <a href="#/docs/firewall/allowing-them" class="text-link hover:underline">how to</a>.</p>
    {/if}
  </div>
  {#snippet actions()}
    {#if mayPutAway}<Button variant="outline" onclick={onaway}>Not ours…</Button>{/if}
    <Button variant={s.exclusion ? "outline" : "default"} href={events}>Its events</Button>
    {#if s.exclusion && mayAllow}<Button onclick={onallow}>Allow this rule…</Button>{/if}
  {/snippet}
</Drawer>
