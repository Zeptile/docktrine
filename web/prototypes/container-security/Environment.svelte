<script lang="ts">
  // An environment's page as it is, with a Security tab, quarantine over the
  // tabs and at the end. Its header and other tabs are only sketched here.
  import Gauge from "$lib/components/Gauge.svelte";
  import Alert from "$lib/components/ui/Alert.svelte";
  import AppIcon from "$lib/components/ui/AppIcon.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Loading from "$lib/components/ui/Loading.svelte";
  import Progress from "$lib/components/ui/Progress.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import Tabs from "$lib/components/ui/Tabs.svelte";
  import type { Running } from "$lib/components/ui/state";
  import { timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { OctagonPause, RotateCcw, SlidersHorizontal, Trash2 } from "lucide-svelte";
  import { ENVS, MACHINES, envHref, machineHref } from "./data";
  import LiftDrawer from "./drawers/Lift.svelte";
  import QuarantineDrawer from "./drawers/Quarantine.svelte";
  import TryDrawer from "./drawers/Try.svelte";
  import Lines from "./parts/Lines.svelte";
  import Quarantined from "./parts/Quarantined.svelte";
  import { capital, limits, list, looserOf, minimumState, ofService, trialActive, trialState, yaml } from "./security";

  let { app, env, tab = "history", item = "", view }: { app: string; env: string; tab?: string; item?: string; view: string } = $props();
  let e = $derived(ENVS.find((x) => x.app === app && x.env === env));
  let name = $derived(`${app}/${env}`);
  let here = $derived(envHref(name));
  let base = $derived(envHref(name, ""));
  let may = $derived(view !== "viewer");
  const close = () => (location.hash = here);

  let q = $derived(e?.quarantine);
  let t = $derived(e?.trial);
  let trying = $derived(trialActive(t));
  let looser = $derived(e && looserOf(e));
  // While it's watched, another deploy only ends the try
  let off = $derived(!!q || (trying && t!.state !== "watching"));

  let running = $derived.by<Running | undefined>(() => {
    if (!t || !trying) return;
    const p = t.security.profile;
    return {
      title: trialState(t).text, since: t.created_at, at: { deploying: 0, watching: 1, going_back: 2 }[t.state as "watching"] ?? 1,
      phases: [`Deploy with ${p}`, `Watch it for ${t.minutes} minutes`, t.state === "going_back" ? `Put ${t.previous.profile} back` : `Keep ${p}`],
      note: `If it's unhealthy or restarts, ${t.previous.profile} comes back by itself. Another deploy ends the try.`,
    };
  });

  // A secret counts as changed when it was after the quarantine began
  const changed = (at: string) => !!q && at > q.at;
  let reads = $derived(e ? [
    ...e.reads.secrets.map((s) => ({ id: s.key, what: "Secret", name: s.key, at: s.updated_at, label: "Change", href: `${base}/secrets` })),
    ...e.reads.databases.map((d) => ({ id: d.database, what: "Database", name: `${d.database}, by ${d.secret}`, at: d.updated_at, label: "New password", href: `#/databases/${d.database}` })),
    ...e.reads.links.map((l) => ({ id: l, what: "Private service", name: l, at: "", label: "The link", href: `#/network/links/${l}` })),
  ] : []);
  let unchanged = $derived(reads.filter((r) => r.at && !changed(r.at)).map((r) => r.id));
  let differs = $derived(!!e?.running && !trying && JSON.stringify(e.running) !== JSON.stringify(e.security));
  // Changed here, the file in the repository still says the old one
  let kept = $derived(!!e?.manifest && t?.state === "kept");
</script>

{#if !e}
  <Empty title="There's no {name}">It may have been destroyed.</Empty>
{:else}
  <header class="riveted px-6 py-6 sm:px-8 flex flex-wrap items-center gap-x-7 gap-y-4 mb-8">
    <Gauge status={q ? "none" : trying ? "running" : "succeeded"} size={124} class="shrink-0" />
    <div class="min-w-0 flex-1 basis-60">
      <a href="#/security/apps" class="engraved text-lg text-muted-foreground hover:text-brass inline-flex items-center gap-2"><AppIcon {app} class="size-5 text-brass" />{app} /</a>
      <h1 class="font-slab font-bold text-[2.25rem] sm:text-[3rem] leading-none mt-0.5 [overflow-wrap:anywhere]">{env}</h1>
      <p class="text-sm text-muted-foreground mt-3">on {list(e.nodes.map((n) => n.node))}</p>
    </div>
    {#if may}
      <div class="flex items-center gap-2 shrink-0">
        <Button variant="outline" href={off ? undefined : `${base}/configure`} disabled={off}><SlidersHorizontal /> Configure</Button>
        <Button variant="outline" disabled={off} title={q ? "It's in quarantine" : off ? "A profile is being tried" : undefined} onclick={() => toast(`Redeploying ${name}`)}><RotateCcw /> Redeploy</Button>
      </div>
    {/if}
  </header>

  <div class="space-y-6 mb-8 empty:hidden">
    {#if q}<Quarantined env={e} {may} {tab} />{/if}
    {#if running}<Progress {running} log={base} />{/if}
    {#if looser && !q}
      <Alert kind={looser.critical ? "error" : "warning"}>
        <span class="font-medium">{looser.name} runs with more than it was deployed with: it {list(looser.more)}.</span>
        {#if looser.critical}If nobody here changed it, put it in quarantine before you do anything else.{:else}Deploy it again to put that right.{/if}
        <a class="underline underline-offset-2 font-medium" href={machineHref("tor-1", `container-${looser.name}`)}>Look at it</a>
      </Alert>
    {/if}
  </div>

  <Tabs label="Environment" active={tab} tabs={[["history", "Deployments"], ["logs", "Logs"], ["secrets", "Secrets"], ["backups", "Backups"], ["security", "Security"], ["vulnerabilities", "Vulnerabilities"], ["shell", "Shell"]].map(([id, label]) => ({ id, label, href: id === "history" ? base : `${base}/${id}` }))} />

  {#if tab !== "security"}
    <Empty>As it is now.</Empty>
  {:else if view === "loading"}
    <Loading label="Loading its security" />
  {:else if view === "error"}
    <Alert>Couldn't load its security: the server didn't answer</Alert>
  {:else}
    <div class="space-y-8" data-testid="security">
      {#if q}
        <Section title="What it could read" data-testid="reads">
          {#snippet lead()}Whoever took it over may have these. Change them before you lift the quarantine: that works meanwhile.{/snippet}
          {#if reads.length}
            <Table columns={[{ id: "name", label: "Name" }, { id: "what", label: "What" }, { id: "state", label: "Since the quarantine", card: "corner" }, { id: "actions", label: "Actions", quiet: true }]}>
              {#each reads as r (r.id)}
                <tr>
                  <Cell col="name" class="font-mono [overflow-wrap:anywhere]">{r.name}</Cell>
                  <Cell col="what">{r.what}</Cell>
                  <Cell col="state">{#if r.at}<State level={changed(r.at) ? "ok" : "warn"} text={changed(r.at) ? "Changed" : "Not changed"} />{/if}</Cell>
                  <Cell col="actions">{#if may}<div class="row-actions"><Button size="sm" variant="outline" href={r.href}>{r.label}</Button></div>{/if}</Cell>
                </tr>
              {/each}
            </Table>
          {:else}<Empty>No secrets, databases or links.</Empty>{/if}
          {#each e.reads.node as n (n)}<Alert kind="warning" class="mt-3">It also reached its node: {n}. Look at the node itself too.</Alert>{/each}
          {#if !e.reads.node.length && q.nodes.every((n) => n.done)}<p class="hint">It had no way to its node besides the network.</p>
          {:else if !q.nodes.every((n) => n.done)}<p class="hint">Whether it had other ways to {list(q.nodes.filter((n) => !n.done).map((n) => n.server))} isn't known until that can be reached.</p>{/if}
        </Section>
      {/if}

      {#if t && !trying}
        {@const s = trialState(t)}
        <Section title="The last try" data-testid="trial">
          <Setting title={s.text}>
            {#snippet badge()}<span class="font-normal text-muted-foreground">{timeAgo(t!.ended_at)}, by {t!.by}</span>{/snippet}
            {#snippet action()}{#if may && !q}
              {#if t!.state === "failed"}<Button size="sm" onclick={() => toast(`Deploying ${name} with ${t!.previous.profile}`)}>Deploy with {t!.previous.profile}</Button>
              {:else if t!.reasons.some((r) => r.add)}<Button size="sm" variant="outline" href="{here}/try-again">Add it and try again</Button>
              {:else if t!.state === "unsure"}<Button size="sm" variant="outline" href="{here}/try">Try again</Button>{/if}
            {/if}{/snippet}
            {#if t.message}<p>{t.message}</p>{/if}
            {#each t.reasons as r (r.text)}<p class="text-foreground">{r.service ? `${r.service}: ` : ""}{#each capital(r.text).split("`") as part, i}{#if i % 2}<code>{part}</code>{:else}{part}{/if}{/each}.{#if r.add}<code class="block w-fit mt-1">{r.add}</code>{/if}</p>{/each}
          </Setting>
        </Section>
      {/if}

      <Section title="Profile" data-testid="profile">
        {#snippet actions()}{#if may && !q && !trying}<Button size="sm" variant="outline" href="{here}/try">{e!.security.profile === "strict" ? "Try other settings" : "Try a stricter one"}</Button>{/if}{/snippet}
        <div class="space-y-3">
          {#if e.services}
            <Table columns={[{ id: "service", label: "Service" }, { id: "profile", label: "Profile", card: "corner" }, { id: "may", label: "What it may do", card: "plain" }]}>
              {#each e.services as sv (sv)}
                {@const p = ofService(e.security, sv)}
                <tr>
                  <Cell col="service" class="font-medium">{sv}</Cell>
                  <Cell col="profile">{p.profile}</Cell>
                  <Cell col="may" class="text-muted-foreground">{limits(p).join(". ")}.</Cell>
                </tr>
              {/each}
            </Table>
          {:else}
            <div class="riveted px-4 sm:px-6 py-4 text-sm">
              <p class="font-semibold">{capital(e.security.profile)}{#if trying}<span class="font-normal text-muted-foreground">, until {t!.security.profile} is kept</span>{/if}</p>
              <ul class="mt-1.5 text-[13px] text-muted-foreground grid sm:grid-cols-2 gap-x-6 gap-y-1">{#each limits(e.security) as l (l)}<li>{l}</li>{/each}</ul>
            </div>
          {/if}
          {#if differs}<Alert kind="warning">What runs now has the {e.running!.profile} profile. The next deploy goes back to {e.security.profile}.</Alert>{/if}
          {#if kept || e.manifest && e.security.profile !== "docker"}<details class="group text-sm"><summary class="cursor-pointer text-link hover:underline w-fit">As lines of docktrine.yaml</summary><div class="mt-2"><Lines text={yaml(e.security, env)} label="A line left out changes nothing. One that says something else does, at the next deploy:" /></div></details>{/if}
        </div>
      </Section>

      <Section title="On its nodes" data-testid="nodes">
        <Table columns={[{ id: "node", label: "Node" }, { id: "minimum", label: "Minimum" }, { id: "state", label: "This app", card: "corner" }, { id: "ports", label: "Node's ports" }]}>
          {#each e.nodes as n (n.node)}
            {@const min = MACHINES.find((m) => m.name === n.node)!.minimum}
            <tr>
              <Cell col="node"><a class="font-medium text-link hover:underline" href={machineHref(n.node)}>{n.node}</a></Cell>
              <Cell col="minimum">{min === "docker" ? "None" : min}</Cell>
              <Cell col="state"><State {...minimumState(n, min)} /></Cell>
              <Cell col="ports" class={e.host_ports ? "font-mono" : "text-muted-foreground"}>{e.host_ports?.join(", ") ?? "None"}</Cell>
            </tr>
          {/each}
        </Table>
        {#if e.nodes.some((n) => n.below.length)}<p class="hint">It keeps running. Its next deploy needs the right to reach the node, or a stricter profile.</p>{/if}
      </Section>
    </div>
  {/if}

  {#if may}
    <section class="mt-16 pt-6 border-t space-y-4">
      {#if !q}
        <div class="flex flex-wrap items-center justify-between gap-4">
          <p class="text-sm text-muted-foreground max-w-xl">If {name} may have been taken over: quarantine stops it at once, and keeps what tells what happened.</p>
          <Button variant="ghost" class="text-destructive hover:text-destructive hover:bg-destructive/10" href="{here}/quarantine"><OctagonPause /> Quarantine {env}</Button>
        </div>
      {/if}
      <div class="flex flex-wrap items-center justify-between gap-4">
        <p class="text-sm text-muted-foreground max-w-xl">Destroying {env} removes its containers and hostnames and deletes its deployment history.{q ? " What tells how it was taken over goes with them." : ""}</p>
        <Button variant="ghost" class="text-destructive hover:text-destructive hover:bg-destructive/10" disabled={trying} onclick={() => toast("As it is now")}><Trash2 /> Destroy {env}</Button>
      </div>
    </section>
    <TryDrawer env={e} open={!q && !trying && (item === "try" || item === "try-again")} advice={item === "try-again"} {close} />
    <QuarantineDrawer env={e} open={!q && item === "quarantine"} {close} />
    {#if q}<LiftDrawer env={e} open={item === "lift"} {unchanged} {close} />{/if}
  {/if}
{/if}
