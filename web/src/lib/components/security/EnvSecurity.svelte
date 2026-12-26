<script lang="ts">
  // The Security tab of an environment: what it could read when it's in
  // quarantine, its last try, its profile, and its nodes' minimum
  import type { QuarantineView, SecurityProfile, SecurityView } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { capital, envHref, limits, list, machineHref, minimumState, ofService, sameProfile, trialActive, trialState, tryAgain, yaml, type Read } from "$lib/security";
  import { can, canEverywhere } from "$lib/session";
  import { ChevronRight } from "lucide-svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Lines from "../ui/Lines.svelte";
  import Loading from "../ui/Loading.svelte";
  import Section from "../ui/Section.svelte";
  import Setting from "../ui/Setting.svelte";
  import State from "../ui/State.svelte";
  import Table from "../ui/Table.svelte";

  interface Props {
    app: string;
    env: string;
    // What docktrine.yaml calls it: preview for every preview
    section: string;
    view: SecurityView | null;
    error: string | null;
    // While it's in force
    quarantine?: QuarantineView;
    reads: Read[];
    // A stack's; none for a single image
    services?: string[];
    // It comes from docktrine.yaml, not the web UI
    manifest: boolean;
    hostPorts?: string[];
    // May try a profile, or deploy
    mayTry: boolean;
    // Deploys it with this one, the way back that didn't work
    ondeploy: (s: SecurityProfile) => void;
    busy: boolean;
  }
  let { app, env, section, view: v, error, quarantine, reads, services, manifest, hostPorts, mayTry, ondeploy, busy }: Props = $props();

  let here = $derived(envHref(app, env));
  let q = $derived(quarantine?.quarantine);
  let t = $derived(v?.trial);
  let trying = $derived(trialActive(t));
  let profile = $derived<SecurityProfile>(v?.security ?? v?.running ?? { profile: "docker" });
  let differs = $derived(!!v?.running && !trying && !sameProfile(v.running, profile));
  // Changed here: the file in the repository still says the old one
  let kept = $derived(manifest && t?.state === "kept");
  let again = $derived(t && !trying ? tryAgain(t) : undefined);
  let away = $derived(q?.nodes.filter((n) => !n.done).map((n) => n.server) ?? []);

  // Whether a read's button leads somewhere for this person
  function reachable(r: Read) {
    if (r.what === "Secret") return $can("secrets.write", { app, env });
    if (r.what === "Database") return $can("databases.manage");
    return $canEverywhere("network.view");
  }
</script>

{#if error}
  <Alert>{error}</Alert>
{:else if !v}
  <Loading label="Loading its security" />
{:else}
  <div class="space-y-8" data-testid="security">
    {#if quarantine && q}
      <Section title="What it could read" data-testid="reads">
        {#snippet lead()}Whoever took it over may have these. Change them before you lift the quarantine: that works meanwhile.{/snippet}
        {#if reads.length}
          <Table columns={[{ id: "name", label: "Name" }, { id: "what", label: "What" }, { id: "state", label: "Since the quarantine", card: "corner" }, { id: "actions", label: "Actions", quiet: true }]}>
            {#each reads as r (r.id)}
              <tr>
                <Cell col="name" class="font-mono [overflow-wrap:anywhere]">{r.name}</Cell>
                <Cell col="what">{r.what}</Cell>
                <Cell col="state">{#if r.what !== "Private service"}<State level={r.changed ? "ok" : r.changed === false ? "warn" : "off"} text={r.changed ? "Changed" : r.changed === false ? "Not changed" : "Not known"} />{/if}</Cell>
                <Cell col="actions">{#if r.action && reachable(r)}<div class="row-actions"><Button size="sm" variant="outline" href={r.action.href}>{r.action.label}</Button></div>{/if}</Cell>
              </tr>
            {/each}
          </Table>
        {:else}<Empty>No secrets, databases or links.</Empty>{/if}
        {#each quarantine.reads.node as n (n)}<Alert kind="warning" class="mt-3">It also reached its node: {n}. Look at the node itself too.</Alert>{/each}
        {#if !quarantine.reads.node_known}
          <p class="hint">{away.length ? `Whether it had other ways to ${list(away)} isn't known until that can be reached.` : "Whether it had other ways to its node isn't known."}</p>
        {:else if !quarantine.reads.node.length}<p class="hint">It had no way to its node besides the network.</p>{/if}
      </Section>
    {/if}

    {#if t && !trying}
      <Section title="The last try" data-testid="trial">
        <Setting title={trialState(t).text}>
          {#snippet badge()}<span class="font-normal text-muted-foreground">{timeAgo(t!.ended_at)}, by {t!.created_by}</span>{/snippet}
          {#snippet action()}{#if mayTry}
            {#if t!.state === "failed"}<Button size="sm" disabled={busy} onclick={() => ondeploy(t!.previous)}>Deploy with {t!.previous.profile}</Button>
            {:else if again && t!.state === "put_back"}<Button size="sm" variant="outline" href="{here}/try-again">Add it and try again</Button>
            {:else if t!.state === "unsure" && differs === false}<Button size="sm" variant="outline" href="{here}/try">Try again</Button>{/if}
          {/if}{/snippet}
          {#if t.message}<p>{t.message}</p>{/if}
          {#each t.reasons as r, i (i)}<p class="text-foreground">{r.service ? `${r.service}: ` : ""}{#each capital(r.text).split("`") as part, j}{#if j % 2}<code>{part}</code>{:else}{part}{/if}{/each}.{#if r.add}<code class="block w-fit mt-1">{r.add}</code>{/if}</p>{/each}
        </Setting>
      </Section>
    {/if}

    <Section title="Profile" data-testid="profile">
      {#snippet actions()}{#if mayTry && !trying && v!.running}<Button size="sm" variant="outline" href="{here}/try">{v!.running.profile === "strict" ? "Try other settings" : "Try a stricter one"}</Button>{/if}{/snippet}
      <div class="space-y-3">
        {#if services?.length}
          <Table columns={[{ id: "service", label: "Service" }, { id: "profile", label: "Profile", card: "corner" }, { id: "may", label: "What it may do", card: "plain" }]}>
            {#each services as sv (sv)}
              {@const p = ofService(profile, sv)}
              <tr>
                <Cell col="service" class="font-medium">{sv}</Cell>
                <Cell col="profile">{p.profile}</Cell>
                <Cell col="may" class="text-muted-foreground">{limits(p).join(". ")}.</Cell>
              </tr>
            {/each}
          </Table>
          <p class="hint">What the compose file itself gives a service comes on top of this.</p>
        {:else}
          <div class="riveted px-4 sm:px-6 py-4 text-sm">
            <p class="font-semibold">{capital(profile.profile)}{#if trying}<span class="font-normal text-muted-foreground">, until {t!.security.profile} is kept</span>{/if}</p>
            <ul class="mt-1.5 text-[13px] text-muted-foreground grid sm:grid-cols-2 gap-x-6 gap-y-1">{#each limits(profile) as l (l)}<li>{l}</li>{/each}</ul>
          </div>
        {/if}
        {#if !v.running}<p class="hint">Nothing runs yet. Its first deploy gets this.</p>{/if}
        {#if differs}
          <Alert kind="warning">
            {#if v.running!.profile === profile.profile}What runs now has other settings than these. The next deploy that names none gets these.
            {:else}What runs now has the {v.running!.profile} profile. The next deploy that names none goes back to {profile.profile}.{/if}
          </Alert>
        {/if}
        {#if kept || (manifest && profile.profile !== "docker")}
          <details class="group" open={kept}>
            <summary class="cursor-pointer select-none text-sm text-muted-foreground hover:text-foreground inline-flex items-center gap-1 list-none">
              <ChevronRight class="size-4 transition-transform group-open:rotate-90" /> As lines of docktrine.yaml
            </summary>
            <div class="mt-2"><Lines text={yaml(profile, section)} label="A line left out changes nothing. One that says something else does, at the next deploy:" /></div>
          </details>
        {/if}
      </div>
    </Section>

    {#if v.nodes.length}
      <Section title="On its nodes" data-testid="nodes">
        <Table columns={[{ id: "node", label: "Node" }, { id: "minimum", label: "Minimum" }, { id: "state", label: "This app", card: "corner" }, { id: "ports", label: "Node's ports it declares" }]}>
          {#each v.nodes as n (n.node)}
            <tr>
              <Cell col="node">{#if $can("servers.manage", { server: n.node })}<a class="font-medium text-link hover:underline" href={machineHref(n.node)}>{n.node}</a>{:else}<span class="font-medium">{n.node}</span>{/if}</Cell>
              <Cell col="minimum">{n.minimum === "docker" ? "None" : n.minimum}</Cell>
              <Cell col="state"><State {...minimumState(n)} /></Cell>
              <Cell col="ports" class={hostPorts?.length ? "font-mono" : "text-muted-foreground"}>{hostPorts?.length ? hostPorts.join(", ") : "None"}</Cell>
            </tr>
          {/each}
        </Table>
        {#if v.nodes.some((n) => n.below.length)}<p class="hint">It keeps running. Its next deploy needs the right to reach the node, or a stricter profile.</p>{/if}
      </Section>
    {/if}
  </div>
{/if}
