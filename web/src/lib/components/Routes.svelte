<script lang="ts">
  // The Routes page: a compact load balancer line, then tabs with their own
  // addresses (#/routes, /certificates, /history, /settings), and a view per
  // route (#/routes/<id>). The pieces are in components/routes/.
  import { onMount } from "svelte";
  import { api, ApiError, type LBRoute, type LBStatus, type LBCertificates, type LBSettings, type RoutesState, type RouteSparklines } from "$lib/api";
  import { canEverywhere } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import PageHeader from "./ui/PageHeader.svelte";
  import Tabs from "./ui/Tabs.svelte";
  import { Plus, ArrowRightLeft } from "lucide-svelte";
  import StatusLine from "./routes/StatusLine.svelte";
  import RouteList from "./routes/RouteList.svelte";
  import RouteView from "./routes/RouteView.svelte";
  import RouteForm from "./routes/RouteForm.svelte";
  import Certificates from "./routes/Certificates.svelte";
  import History from "./routes/History.svelte";
  import Settings from "./routes/Settings.svelte";

  let { tab, id, query }: { tab?: string; id?: number; query?: string } = $props();

  let routes = $state<LBRoute[] | null>(null);
  let status = $state<LBStatus | null>(null);
  let certs = $state<LBCertificates | null>(null);
  let settings = $state<LBSettings | null>(null);
  let live = $state<RoutesState | null>(null);
  let sparks = $state<RouteSparklines | null>(null);
  let error = $state<string | null>(null);
  // Every route and the other tabs; without it, the routes of one's apps
  let view = $derived($canEverywhere("routes.view"));
  let manage = $derived($canEverywhere("routes.manage"));
  // Addresses this person can't route to
  let closed = $derived($canEverywhere("network.route") ? "" : (status?.network ?? ""));
  // The add form; editing happens from a route's view
  let adding = $state(false);

  const tabs = [
    { id: "", label: "Routes", href: "#/routes" },
    { id: "certificates", label: "Certificates", href: "#/routes/certificates" },
    { id: "history", label: "History", href: "#/routes/history" },
    { id: "settings", label: "Settings", href: "#/routes/settings" },
  ];
  let active = $derived(id ? "" : tabs.some((t) => t.id === tab) ? tab! : "");
  let route = $derived(id ? routes?.find((r) => r.id === id) : undefined);

  async function load() {
    try {
      const [list, st, c, s] = await Promise.all([
        api.routes.list(),
        view ? api.lb.status() : Promise.resolve(null),
        view ? api.lb.certificates() : Promise.resolve(null),
        view ? api.lb.settings() : Promise.resolve(null),
      ]);
      routes = list;
      [status, certs, settings] = [st, c, s];
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the routes";
    }
  }

  // Health and traffic now, every 5 s while the tab is in view
  let missed = 0;
  async function poll() {
    if (document.hidden) return;
    try {
      live = await api.routes.state();
      missed = 0;
    } catch {
      // The list still works without it. One missed answer is nothing, but
      // old health mustn't pass for live: after three it reads "unknown"
      if (++missed >= 3) live = null;
    }
  }

  async function loadSparks() {
    if (document.hidden) return;
    try {
      sparks = await api.routes.sparklines();
    } catch {
      sparks = null;
    }
  }

  onMount(() => {
    load();
    poll();
    loadSparks();
    const fast = setInterval(poll, 5000);
    const slow = setInterval(loadSparks, 300_000);
    const onVisible = () => !document.hidden && poll();
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      clearInterval(fast);
      clearInterval(slow);
      document.removeEventListener("visibilitychange", onVisible);
    };
  });

  async function created(r?: LBRoute) {
    adding = false;
    await load();
    poll();
    if (r?.id) location.hash = `#/routes/${r.id}`;
  }
</script>

{#if id}
  {#if error}
    <Alert>{error}</Alert>
  {:else if !routes}
    <Loading />
  {:else if !route}
    <PageHeader title="Route {id}" back={{ href: "#/routes", label: "Routes" }} />
    <Alert>Route {id} doesn't exist, or you can't see it.</Alert>
  {:else}
    {#key id}
      <RouteView {route} {routes} {settings} {status} {certs} {manage} {closed} live={live?.routes.find((s) => s.id === id)} stateError={live?.error ?? null} onchange={async () => { await load(); poll(); }} />
    {/key}
  {/if}
{:else}
  <PageHeader title="Routes">
    {#if view}Which hostnames and gateway ports the load balancer sends where: apps' routes from their deploys, Docktrine's own, and custom routes to anything else.
    {:else}Which hostnames and gateway ports the load balancer sends to your apps. They come from deploys.{/if}
    {#snippet actions()}
      {#if manage}
        <Button href="#/routes/migrate" variant="outline"><ArrowRightLeft /> Migrate from NPM</Button>
        <Button onclick={() => (adding = true)}><Plus /> Add a route</Button>
      {/if}
    {/snippet}
  </PageHeader>

  {#if status}<StatusLine {status} {manage} onchange={load} />{/if}

  {#if view}
    <Tabs {tabs} {active} label="Routes" />
  {/if}

  {#if error}
    <Alert>{error}</Alert>
  {:else if !routes}
    <Loading />
  {:else if active === "certificates" && view}
    {#if certs && settings}<Certificates {certs} {manage} onchange={load} />{:else}<Loading />{/if}
  {:else if active === "history" && view}
    <History {status} {manage} query={query ?? ""} onchange={load} />
  {:else if active === "settings" && view}
    {#if certs && settings}<Settings {certs} {settings} {manage} onchange={load} />{:else}<Loading />{/if}
  {:else}
    <RouteList {routes} {status} {certs} {live} {sparks} query={query ?? ""} />
  {/if}
{/if}

<RouteForm open={adding} {certs} {closed} onclose={() => (adding = false)} onsaved={created} />
