<script lang="ts">
  // An environment's private services, what it uses and who uses it, with
  // approve and revoke for whoever may deploy it. Shown only when it has
  // any of those, so environments that don't use them look as before.
  // The managed databases it's linked to are beside what it uses.
  import { onMount } from "svelte";
  import { api, ApiError, type AppLink, type LinkDecision, type LinksView, type SecretInfo, type Spec } from "$lib/api";
  import { can } from "$lib/session";
  import { toast } from "$lib/toast";
  import { Database } from "lucide-svelte";
  import Button from "../ui/Button.svelte";
  import LinkActions from "./LinkActions.svelte";
  import { decisionText, portsText, ref, sameRef, serviceName, stateText, unusedDecisions } from "./util";
  import AppIcon from "../ui/AppIcon.svelte";

  let { app, env, spec, canDecide }: { app: string; env: string; spec?: Spec | null; canDecide: boolean } = $props();

  let me = $derived({ app, environment: env });
  let view = $state<LinksView | null>(null);
  let error = $state<string | null>(null);
  let databases = $state<SecretInfo[]>([]);
  let consumer = $state("");
  let granting = $state(false);

  onMount(() => {
    load();
  });

  async function load() {
    try {
      // A link to a database shows as the secret it keeps
      const [links, secrets] = await Promise.all([api.links.list(app, env), api.apps.secrets.list(app, env).catch(() => [])]);
      databases = secrets.filter((s) => s.database);
      view = links;
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the links";
    }
  }

  let services = $derived(spec?.private ?? []);
  let uses = $derived((view?.links ?? []).filter((l) => sameRef(l.consumer, me)));
  let usedBy = $derived((view?.links ?? []).filter((l) => sameRef(l.provider, me)));
  let waiting = $derived(unusedDecisions((view?.decisions ?? []).filter((d) => sameRef(d.provider, me)), usedBy));
  let shown = $derived(services.length > 0 || (spec?.uses?.length ?? 0) > 0 || uses.length > 0 || databases.length > 0 || usedBy.length > 0 || waiting.length > 0);

  function tone(l: AppLink) {
    return l.state === "allowed" ? "text-success" : l.state === "revoked" ? "text-destructive" : "text-warning";
  }

  function decided(d: LinkDecision) {
    return `${d.revoked ? "Revoked" : "Granted"} for ${ref(d.consumer)}${d.by ? ` by ${d.by}` : ""}`;
  }

  async function grant(e: SubmitEvent) {
    e.preventDefault();
    const c = consumer.trim();
    if (!c) return;
    granting = true;
    try {
      const change = await api.links.approve(me, c);
      toast(`${c} may open ${serviceName(me)}`);
      // That no environment uses it yet shows under the table
      for (const w of change.warnings) if (change.links.length || !w.startsWith("no environment of")) toast(w, "error");
      consumer = "";
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Couldn't approve it", "error");
    } finally {
      granting = false;
      load();
    }
  }
</script>

{#if error}
  <p class="mt-8 text-sm text-destructive" data-testid="env-links-error">Couldn't load the links: {error}</p>
{:else if view && shown}
  <section class="mt-8 riveted px-6 sm:px-8 py-5" aria-labelledby="env-links" data-testid="env-links">
    <h2 id="env-links" class="section-title">Private network</h2>

    {#if services.length}
      <div class="mt-3" data-testid="env-services">
        <p class="text-[13px] text-muted-foreground mb-1">Private services, for apps that use {app}/{env}</p>
        <ul class="space-y-1.5 text-sm">
          {#each services as s}
            <li class="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 min-w-0">
              <span class="font-mono text-[13px] break-all">{serviceName(me)}:{s.port}{s.protocol === "udp" ? "/udp" : ""}</span>
              {#if s.service || (s.target && s.target !== s.port)}
                <span class="text-[13px] text-muted-foreground">→ {s.service ?? ""}{s.service && s.target ? ":" : ""}{s.target && s.target !== s.port ? s.target : ""}</span>
              {/if}
              <span class="text-[13px] text-muted-foreground">
                {#if s.allow?.length}allows {s.allow.join(", ")}{:else}allows no one in docktrine.yaml{/if}
              </span>
            </li>
          {/each}
        </ul>
      </div>
    {/if}

    {#if uses.length}
      <div class="mt-5" data-testid="env-uses">
        <p class="text-[13px] text-muted-foreground mb-1">Uses</p>
        <ul class="space-y-1.5 text-sm">
          {#each uses as l (ref(l.provider))}
            <li class="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 min-w-0" data-link={ref(l.provider)}>
              <a href="#/apps/{encodeURIComponent(l.provider.app)}/{encodeURIComponent(l.provider.environment)}" class="font-mono text-[13px] hover:underline break-all"><AppIcon app={ref(l.provider)} class="inline size-4 -mt-0.5 mr-1.5 text-brass" />{serviceName(l.provider)}</a>
              {#if l.ports.length}<span class="text-[13px] text-muted-foreground">{portsText(l)}</span>{/if}
              <span class="text-[13px] {tone(l)}" data-testid="link-state">{stateText(l)}</span>
              {#if l.state === "pending" && l.reason === "not_allowed"}
                <span class="text-[13px] text-muted-foreground">Someone who may deploy {ref(l.provider)} can approve it.</span>
              {/if}
            </li>
          {/each}
        </ul>
      </div>
    {/if}

    {#if databases.length}
      <div class="mt-5" data-testid="env-databases">
        <p class="text-[13px] text-muted-foreground mb-1">Databases</p>
        <ul class="space-y-1.5 text-sm">
          {#each databases as d (d.key)}
            <li class="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 min-w-0">
              <svelte:element this={$can("databases.view") ? "a" : "span"} href={$can("databases.view") ? `#/databases/${encodeURIComponent(d.database!)}` : undefined} class="font-mono text-[13px] break-all {$can('databases.view') ? 'hover:underline' : ''}"><Database class="inline size-4 -mt-0.5 mr-1.5 text-brass" />{d.database}.internal</svelte:element>
              <span class="text-[13px] text-muted-foreground">its connection string is the secret {d.key}</span>
            </li>
          {/each}
        </ul>
      </div>
    {/if}

    {#if services.length || usedBy.length || waiting.length}
      <div class="mt-5" data-testid="env-used-by">
        <p class="text-[13px] text-muted-foreground mb-1">Used by</p>
        {#if usedBy.length === 0}
          <p class="text-sm text-muted-foreground">
            No app uses it yet. One that should adds <code class="font-mono text-[13px]">uses: [{ref(me)}]</code> to its docktrine.yaml.
          </p>
        {:else}
          <div class="relative overflow-x-auto">
            <table class="w-full text-[13px]">
              <thead class="text-muted-foreground text-left">
                <tr>
                  <th class="font-normal py-1 pr-4">App</th>
                  <th class="font-normal py-1 pr-4 hidden sm:table-cell">Ports</th>
                  <th class="font-normal py-1 pr-4">State</th>
                  {#if canDecide}<th class="font-normal py-1"><span class="sr-only">Actions</span></th>{/if}
                </tr>
              </thead>
              <tbody>
                {#each usedBy as l (ref(l.consumer))}
                  <tr class="border-t align-top" data-link={ref(l.consumer)}>
                    <td class="py-2 pr-4">
                      <a href="#/apps/{encodeURIComponent(l.consumer.app)}/{encodeURIComponent(l.consumer.environment)}" class="hover:underline whitespace-nowrap"><AppIcon app={ref(l.consumer)} class="inline size-4 -mt-0.5 mr-1.5 text-brass" />{ref(l.consumer)}</a>
                      <span class="sm:hidden block font-mono text-[12px] text-muted-foreground">{portsText(l)}</span>
                    </td>
                    <td class="py-2 pr-4 font-mono whitespace-nowrap hidden sm:table-cell">{portsText(l)}</td>
                    <td class="py-2 pr-4">
                      <span class={tone(l)} data-testid="link-state">{stateText(l)}</span>
                      {#if l.decision}<span class="block text-muted-foreground">{decisionText(l.decision, l.consumer)}</span>{/if}
                    </td>
                    {#if canDecide}<td class="py-1.5"><LinkActions link={l} onchange={load} /></td>{/if}
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
        {#if waiting.length}
          <ul class="mt-3 space-y-1.5 text-[13px]" data-testid="env-waiting">
            {#each waiting as d (ref(d.consumer))}
              <li class="flex flex-wrap items-center gap-x-3 gap-y-1">
                <span class={d.revoked ? "text-destructive" : "text-muted-foreground"}>{decided(d)}</span>
                <span class="text-muted-foreground">{d.revoked ? "" : "no environment uses it yet"}</span>
                {#if canDecide}<span class="ml-auto"><LinkActions decision={d} onchange={load} /></span>{/if}
              </li>
            {/each}
          </ul>
        {/if}
        {#if canDecide && services.length}
          <form class="mt-4 flex flex-wrap items-center gap-2" onsubmit={grant} data-testid="env-grant">
            <label for="grant-consumer" class="text-[13px] text-muted-foreground">Allow another app</label>
            <input id="grant-consumer" class="input h-8 w-56 max-w-full font-mono text-[13px]" placeholder="shop/prod, shop/preview, shop/*" bind:value={consumer} />
            <Button size="sm" variant="secondary" type="submit" disabled={granting || !consumer.trim()}>Approve</Button>
          </form>
        {:else if !canDecide && (usedBy.length || waiting.length)}
          <p class="mt-3 text-[13px] text-muted-foreground" data-testid="env-links-readonly">Approving and revoking takes deploy access to {ref(me)}.</p>
        {/if}
      </div>
    {/if}
  </section>
{/if}
