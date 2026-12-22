<script lang="ts">
  // Every link the caller can see, one side or the other, with approve and
  // revoke where they may deploy the provider.
  import { onMount } from "svelte";
  import { api, ApiError, type AppLink, type LinkRef, type LinksView } from "$lib/api";
  import { can } from "$lib/session";
  import Loading from "../ui/Loading.svelte";
  import LinkActions from "./LinkActions.svelte";
  import { decisionText, portsText, ref, serviceName, stateText, unusedDecisions } from "./util";

  let view = $state<LinksView | null>(null);
  let error = $state<string | null>(null);
  // Each environment's node, for grants on a node
  let servers = $state<Record<string, string>>({});

  onMount(() => {
    load();
    api.apps
      .list()
      .then((all) => (servers = Object.fromEntries(all.map((a) => [`${a.environment.app}/${a.environment.name}`, a.environment.server]))))
      .catch(() => {});
  });

  async function load() {
    try {
      view = await api.links.list();
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the links";
    }
  }

  let links = $derived(view?.links ?? []);
  let waiting = $derived(unusedDecisions(view?.decisions ?? [], links));
  const canDecide = (p: LinkRef) => $can("apps.deploy", { app: p.app, env: p.environment, server: servers[ref(p)] });
  let anyDecide = $derived(links.some((l) => canDecide(l.provider)) || waiting.some((d) => canDecide(d.provider)));
  let counts = $derived(
    (["allowed", "pending", "revoked"] as const).map((s) => [s, links.filter((l) => l.state === s).length] as const).filter(([, n]) => n > 0)
  );

  function tone(l: AppLink) {
    return l.state === "allowed" ? "text-success" : l.state === "revoked" ? "text-destructive" : "text-warning";
  }
  const envHref = (r: LinkRef) => `#/apps/${encodeURIComponent(r.app)}/${encodeURIComponent(r.environment)}`;
</script>

<section class="mt-10" aria-labelledby="links">
  <div class="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 mb-3">
    <h2 id="links" class="section-title">Links</h2>
    {#if counts.length}<span class="text-[13px] text-muted-foreground" data-testid="links-count">{counts.map(([s, n]) => `${n} ${s}`).join(", ")}</span>{/if}
  </div>
  {#if error}
    <p class="text-sm text-destructive">Couldn't load the links: {error}</p>
  {:else if !view}
    <Loading label="Loading the links" />
  {:else if links.length === 0 && waiting.length === 0}
    <div class="riveted px-6 sm:px-8 py-5" data-testid="links-empty">
      <p class="font-medium">No links yet.</p>
      <p class="text-sm text-muted-foreground mt-1">
        An app offers a port with <code class="font-mono text-[13px]">private:</code> in its docktrine.yaml, and another connects to it by
        name once it lists it under <code class="font-mono text-[13px]">uses:</code>. <a href="#/docs/manifest/private-services" class="text-link hover:underline">How</a>
      </p>
    </div>
  {:else}
    <div class="riveted relative overflow-x-auto">
      <table class="w-full text-sm" data-testid="links-table">
        <thead>
          <tr class="text-left text-[12px] uppercase tracking-[0.1em] text-muted-foreground">
            <th class="px-4 py-2.5 font-medium">App</th>
            <th class="px-4 py-2.5 font-medium hidden sm:table-cell">Uses</th>
            <th class="px-4 py-2.5 font-medium hidden md:table-cell">Ports</th>
            <th class="px-4 py-2.5 font-medium">State</th>
            {#if anyDecide}<th class="px-4 py-2.5 font-medium"><span class="sr-only">Actions</span></th>{/if}
          </tr>
        </thead>
        <tbody>
          {#each links as l (`${ref(l.consumer)}>${ref(l.provider)}`)}
            <tr class="border-t align-top" data-link="{ref(l.consumer)}>{ref(l.provider)}">
              <td class="px-4 py-3">
                <a href={envHref(l.consumer)} class="hover:underline whitespace-nowrap">{ref(l.consumer)}</a>
                <!-- Narrow screens: what it uses, under it -->
                <a href={envHref(l.provider)} class="sm:hidden block font-mono text-[12.5px] text-muted-foreground hover:underline">→ {serviceName(l.provider)}</a>
                {#if l.ports.length}<span class="md:hidden block font-mono text-[12px] text-muted-foreground">{portsText(l)}</span>{/if}
              </td>
              <td class="px-4 py-3 hidden sm:table-cell">
                <a href={envHref(l.provider)} class="font-mono text-[13px] hover:underline whitespace-nowrap">{serviceName(l.provider)}</a>
              </td>
              <td class="px-4 py-3 font-mono text-[13px] whitespace-nowrap hidden md:table-cell">{portsText(l) || "—"}</td>
              <td class="px-4 py-3">
                <span class={tone(l)} data-testid="link-state">{stateText(l)}</span>
                {#if l.decision}<span class="block text-[12px] text-muted-foreground">{decisionText(l.decision, l.consumer)}</span>{/if}
              </td>
              {#if anyDecide}
                <td class="px-4 py-2.5">{#if canDecide(l.provider)}<LinkActions link={l} onchange={load} />{/if}</td>
              {/if}
            </tr>
          {/each}
          {#each waiting as d (`${ref(d.consumer)}>${ref(d.provider)}`)}
            <tr class="border-t align-top" data-decision="{ref(d.consumer)}>{ref(d.provider)}">
              <td class="px-4 py-3">
                <span class="whitespace-nowrap">{ref(d.consumer)}</span>
                <a href={envHref(d.provider)} class="sm:hidden block font-mono text-[12.5px] text-muted-foreground hover:underline">→ {serviceName(d.provider)}</a>
              </td>
              <td class="px-4 py-3 hidden sm:table-cell"><a href={envHref(d.provider)} class="font-mono text-[13px] hover:underline whitespace-nowrap">{serviceName(d.provider)}</a></td>
              <td class="px-4 py-3 text-muted-foreground hidden md:table-cell">—</td>
              <td class="px-4 py-3">
                <span class={d.revoked ? "text-destructive" : "text-muted-foreground"}>{d.revoked ? "revoked" : "granted, not used yet"}</span>
                <span class="block text-[12px] text-muted-foreground">{decisionText(d)}</span>
              </td>
              {#if anyDecide}
                <td class="px-4 py-2.5">{#if canDecide(d.provider)}<LinkActions decision={d} onchange={load} />{/if}</td>
              {/if}
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    <p class="mt-3 text-[13px] text-muted-foreground">
      Both sides agree: the provider's docktrine.yaml allows, the app's declares it under <code class="font-mono">uses:</code>. Whoever may deploy the
      provider can approve or revoke at once, with no deploy{anyDecide ? "" : "; you can't on any of these"}.
    </p>
  {/if}
</section>
