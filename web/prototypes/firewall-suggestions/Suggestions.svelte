<script lang="ts">
  // What the firewall refused, or would have, that looks like an app's own
  // requests: of every route on the Firewall page, of one on an
  // environment's Firewall tab. The open one is in the address.
  import { ApiError, type LBRoute } from "$lib/api";
  import { can, canEverywhere } from "$lib/session";
  import { count } from "$lib/components/routes/util";
  import { timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import ExclusionForm from "$lib/components/firewall/ExclusionForm.svelte";
  import { settable } from "$lib/components/firewall/util";
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Lines from "$lib/components/ui/Lines.svelte";
  import Loading from "$lib/components/ui/Loading.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import type { Column } from "$lib/components/ui/table";
  import { ShieldCheck, X } from "lucide-svelte";
  import PutAwayForm from "./PutAwayForm.svelte";
  import SuggestionDrawer from "./SuggestionDrawer.svelte";
  import { itemOf, plural, section, snippet, undoPutAway, type Loaded, type PutAway, type RouteSuggestions, type Suggestion } from "./suggestions";

  let { loaded, routes = [], base, query = "", one = false, file = true, off = false, onchange }: {
    // Null while it loads
    loaded: Loaded | null;
    routes?: LBRoute[];
    // The page's address, without its query: route (only that one's) and item
    base: string;
    query?: string;
    // An environment's own
    one?: boolean;
    // Whether the app has a docktrine.yaml, or was launched from the UI
    file?: boolean;
    // Nothing is inspected
    off?: boolean;
    onchange: () => void;
  } = $props();

  type Row = Suggestion & { view: RouteSuggestions; key: string };
  let q = $derived(new URLSearchParams(query));
  let only = $derived(Number(q.get("route")) || undefined);
  let item = $derived(q.get("item"));
  let views = $derived((loaded?.views ?? []).filter((v) => !only || v.route_id === only));
  let rows = $derived<Row[]>(views.flatMap((v) => v.suggestions.map((s) => ({ ...s, view: v, key: itemOf(v.route_id, s) }))));
  let likely = $derived(rows.filter((r) => r.answer === "likely"));
  let unclear = $derived(rows.filter((r) => r.answer === "unclear"));
  let away = $derived(views.flatMap((v) => v.put_away.map((p) => ({ ...p, view: v, key: itemOf(v.route_id, p) }))));
  let sum = (k: "left_alone" | "unknown" | "over_limit") => views.reduce((n, v) => n + v[k], 0);
  let open = $derived(rows.find((r) => r.key === item));
  let route = $derived(routes.find((r) => r.id === open?.view.route_id));
  let onlyName = $derived(only && (routes.find((r) => r.id === only)?.name ?? views[0]?.route_name ?? `route ${only}`));

  const address = (to?: string) => {
    const p = new URLSearchParams();
    if (only) p.set("route", String(only));
    if (to) p.set("item", to);
    return p.size ? `${base}?${p}` : base;
  };
  const events = (v: RouteSuggestions) => `#/firewall/events?route=${v.route_id}&window=7d&by=rule`;

  // Over the open one: why it isn't ours, or allowing it
  let step = $state<"" | "away" | "allow">("");
  $effect(() => { void item; step = ""; });
  const close = () => (location.hash = address());
  const done = () => { close(); onchange(); };

  let manage = $derived($canEverywhere("routes.manage"));
  const mayPutAway = (v: RouteSuggestions) => manage || (!!v.app && $can("apps.deploy", { app: v.app, env: v.env }));

  let undoing = $state("");
  async function undo(p: PutAway & { view: RouteSuggestions; key: string }) {
    undoing = p.key;
    try {
      await undoPutAway(p.view.route_id, p);
      toast(`Rule ${p.rule} is suggested again`);
      onchange();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't undo it", "error");
    } finally {
      undoing = "";
    }
  }

  let columns = $derived<Column[]>([
    { id: "rule", label: "Rule" },
    ...(one ? [] : [{ id: "route", label: "Route" }]),
    { id: "requests", label: "Requests", align: "right" as const, class: "w-24" },
    { id: "visitors", label: "Visitors", class: "w-52" },
    { id: "last", label: "Last", card: "corner" as const, class: "w-28" },
  ]);
  let awayColumns = $derived<Column[]>([
    { id: "rule", label: "Rule" },
    ...(one ? [] : [{ id: "route", label: "Route" }]),
    { id: "reason", label: "Why" },
    { id: "by", label: "By" },
    { id: "actions", label: "Undo", quiet: true },
  ]);
</script>

{#snippet where(s: { rule: number; path: string })}<span class="font-mono">{s.rule}</span> <span class="font-normal text-muted-foreground">{s.path ? "under" : "all over the route"}</span>{#if s.path}{" "}<span class="font-mono [overflow-wrap:anywhere]">{s.path}</span>{/if}{/snippet}

{#snippet list(rows: Row[], id: string)}
  <Table {columns} data-testid="suggestions-{id}">
    {#each rows as r (r.key)}
      <tr class="group relative" data-testid="suggestion">
        <Cell col="rule">
          <a href={address(r.key)} class="font-medium group-hover:text-link after:absolute after:inset-0">{@render where(r)}</a>
          <span class="block text-[12px] text-muted-foreground">{r.message}</span>
        </Cell>
        {#if !one}<Cell col="route">{r.view.route_name}<span class="block text-[12px] text-muted-foreground">{r.view.mode === "block" ? "refused now" : r.view.mode === "detect" ? "only logged" : "firewall off"}</span></Cell>{/if}
        <Cell col="requests">{r.requests.toLocaleString()}</Cell>
        <Cell col="visitors">{r.visitors.toLocaleString()}<span class="block text-[12px] text-muted-foreground">{#if r.customers}{r.customers.toLocaleString()} used the app before{:else if r.unknown}not known if they use the app{:else}none used the app before{/if}</span></Cell>
        <Cell col="last" class="whitespace-nowrap text-muted-foreground" title={r.last}>{timeAgo(r.last)}</Cell>
      </tr>
    {/each}
  </Table>
{/snippet}

{#if !loaded}
  <Loading />
{:else}
  <div class="space-y-8">
    {#if only || loaded.failed.length || sum("unknown") || views.some((v) => v.cut) || (item && !open)}
      <div class="space-y-4">
        {#if only && !one}
          <a href={base} class="inline-flex items-center gap-1 rounded-full border bg-background pl-2.5 pr-1.5 py-0.5 text-[12px] hover:border-brass" aria-label="Show every route's">Route {onlyName}<X class="size-3.5 text-muted-foreground" /></a>
        {/if}
        {#each loaded.failed as f (f.name)}<Alert>Couldn't look at {f.name}: {f.error}</Alert>{/each}
        {#if item && !open}
          <Alert kind="warning">That one isn't suggested any more: it was allowed or put away, or its events are over 7 days old.</Alert>
        {/if}
        {#if sum("unknown")}
          <Alert kind="warning"><strong>{plural(sum("unknown"), "request")} can't be judged.</strong> The load balancer's image was too old to say how visitors used the app before. If it's still that one, update it: suggestions follow once visitors come back. <a href="#/docs/firewall/reading-events" class="text-link hover:underline whitespace-nowrap">What's needed</a></Alert>
        {/if}
        {#each views.filter((v) => v.cut) as v (v.route_id)}<Alert kind="warning">{v.route_name} has more events than are looked at: only its newest {v.events.toLocaleString()} count here.</Alert>{/each}
      </div>
    {/if}

    {#if likely.length}
      <Section title={one ? "Likely the app's own" : "Likely your apps' own"}>
        {#snippet lead()}Visitors who used the app normally ran into these. Look at each: only you know whether the app sends such requests.{/snippet}
        {@render list(likely, "likely")}
        {#if one}
          <div class="mt-4">
            <Lines text={snippet(likely)} label="Once you've looked at {likely.length > 1 ? 'each' : 'it'}, add under {section(views[0].env ?? '')} in docktrine.yaml, then deploy.{file ? '' : ' The app was launched here and has none yet: it needs one for this.'}" />
          </div>
        {/if}
      </Section>
    {/if}

    {#if unclear.length}
      <Section title="Unclear">
        {#snippet lead()}Something is missing to call these the app's own. A customer's search and an attack can look alike, so look at them before you turn on block.{/snippet}
        {@render list(unclear, "unclear")}
      </Section>
    {/if}

    {#if !rows.length && !loaded.failed.length}
      {#if off}
        <Empty title="The firewall is off" icon={ShieldCheck}>Nothing is inspected, so there's nothing to suggest. In detect it only logs what it would refuse: start there.</Empty>
      {:else}
        <Empty title="Nothing to suggest" icon={ShieldCheck}>
          In the last 7 days, the firewall {sum("left_alone") ? "matched nothing that looks like" : "refused none of"} {one ? "the app's" : "your apps'"} own requests.
          {#snippet action()}<Button variant="outline" href={one && views[0] ? events(views[0]) : "#/firewall/events?window=7d&by=rule"}>What it matched</Button>{/snippet}
        </Empty>
      {/if}
    {/if}

    {#if away.length}
      <Section title="Not ours">
        {#snippet lead()}Put away by someone, until they cover a new path. The firewall treats these requests as before.{/snippet}
        <Table columns={awayColumns} data-testid="put-away">
          {#each away as p (p.key)}
            <tr>
              <Cell col="rule">{@render where(p)}</Cell>
              {#if !one}<Cell col="route">{p.view.route_name}</Cell>{/if}
              <Cell col="reason" class="[overflow-wrap:anywhere]">{p.reason}</Cell>
              <Cell col="by" class="text-muted-foreground">{p.put_away_by}, {timeAgo(p.put_away_at)}</Cell>
              <Cell col="actions">{#if mayPutAway(p.view)}<div class="row-actions"><Button size="sm" variant="ghost" disabled={undoing === p.key} onclick={() => undo(p)} aria-label="Suggest rule {p.rule} again">Undo</Button></div>{/if}</Cell>
            </tr>
          {/each}
        </Table>
      </Section>
    {/if}

    {#if !off && (sum("left_alone") || sum("over_limit"))}
      <p class="text-[13px] text-muted-foreground" data-testid="left-alone">
        {#if sum("left_alone")}{count(sum("left_alone"))}{rows.length ? " more" : ""} left alone: nothing says they're {one ? "the app's" : "your apps'"}. They're among the <a href={one && views[0] ? events(views[0]) : `#/firewall/events?${only ? `route=${only}&` : ""}window=7d&by=rule`} class="text-link hover:underline">events by rule</a>.{/if}
        {#if sum("over_limit")}{plural(sum("over_limit"), "request")} had a body over the limit: that's the body limit's, not a rule's.{/if}
      </p>
    {/if}
  </div>
{/if}

{#if open}
  <SuggestionDrawer open={step === ""} suggestion={open} view={open.view} {file} mayPutAway={mayPutAway(open.view)} mayAllow={manage && !!route && settable(route)}
    onclose={close} onaway={() => (step = "away")} onallow={() => (step = "allow")} />
  <PutAwayForm open={step === "away"} suggestion={open} view={open.view} onclose={() => (step = "")} onsaved={done} />
  {#if route && step === "allow"}
    <!-- The form takes an event: step 10 gives it the rule, message and path -->
    <ExclusionForm open {route} onclose={() => (step = "")} onsaved={done}
      event={{ rule_id: open.rule, message: open.message, method: open.methods.join(", "), host: route.hostnames[0] ?? "", path: open.exclusion?.path ?? open.path, variable: open.variables[0] } as never} />
  {/if}
{/if}
