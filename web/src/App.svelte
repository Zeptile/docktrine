<script lang="ts">
  import AppList from "./lib/components/AppList.svelte";
  import EnvironmentDetail from "./lib/components/EnvironmentDetail.svelte";
  import ContainerList from "./lib/components/ContainerList.svelte";
  import ServerList from "./lib/components/ServerList.svelte";
  import Launch from "./lib/components/Launch.svelte";
  import Import from "./lib/components/Import.svelte";
  import Access from "./lib/components/Access.svelte";
  import Databases from "./lib/components/Databases.svelte";
  import Registry from "./lib/components/Registry.svelte";
  import Dashboard from "./lib/components/Dashboard.svelte";
  import AlertChannels from "./lib/components/AlertChannels.svelte";
  import Account from "./lib/components/Account.svelte";
  import Login from "./lib/components/Login.svelte";
  import Invite from "./lib/components/Invite.svelte";
  import GoTo from "./lib/components/GoTo.svelte";
  import Shell from "./lib/components/Shell.svelte";
  import Approve from "./lib/components/Approve.svelte";
  import Docs from "./lib/components/Docs.svelte";
  import Routes from "./lib/components/Routes.svelte";
  import Network from "./lib/components/Network.svelte";
  import MyDevices from "./lib/components/MyDevices.svelte";
  import Migrate from "./lib/components/Migrate.svelte";
  import Security from "./lib/components/Security.svelte";
  import Firewall from "./lib/components/Firewall.svelte";
  import Header from "./lib/components/Header.svelte";
  import ViewingAs from "$lib/components/ViewingAs.svelte";
  import UpdateNotice from "$lib/components/UpdateNotice.svelte";
  import Sidebar from "./lib/components/Sidebar.svelte";
  import ConfirmDialog from "./lib/components/ui/ConfirmDialog.svelte";
  import ConfirmIdentity from "./lib/components/account/ConfirmIdentity.svelte";
  import Toaster from "./lib/components/ui/Toaster.svelte";
  import { me, canEverywhere, loadMe } from "./lib/session";
  import { folded } from "./lib/layout";
  import { onMount, tick } from "svelte";
  import { get } from "svelte/store";

  // Routes: #/dashboard, #/apps, #/apps/<app>/<env>[/<tab>], #/apps/<app>/<env>/configure,
  // #/launch[/<catalog entry>], #/launch/image/<image>, #/import,
  // #/containers, #/nodes, #/security[/nodes[/<node>[/<drawer>]]|/apps|/gateway], #/network[/links[/<app>/<env>]|/devices|/nodes/<node>], #/registry[/<repository>],
  // #/databases[/new[/<like this one>]|/<name>[/<tab>[/<item>]]],
  // #/routes[/migrate|certificates|history|settings|<id>][?search and filters],
  // #/firewall[?filters], #/apps/<app>/<env>/logs?since=&until=,
  // #/apps/<app>/<env>/security/<try|try-again|quarantine|lift>,
  // #/access[/<tab>[/<item>]], #/alerts, #/account, #/devices, #/shell/<node>/<container>,
  // #/approve/<id>, #/invite/<token>, #/docs[/<guide>[/<heading>]], #/docs/api[/<endpoint>]
  type Route =
    | { page: "dashboard" | "apps" | "import" | "containers" | "nodes" | "devices" | "account" | "alerts" }
    | { page: "network"; tab?: string; item?: string }
    | { page: "security"; tab?: string; item?: string }
    | { page: "access"; tab?: string; item?: string }
    | { page: "launch"; preset?: string; image?: string }
    | { page: "databases"; name?: string; tab?: string; item?: string }
    | { page: "registry"; repo?: string }
    | { page: "routes"; tab?: string; id?: number; query?: string }
    | { page: "firewall"; tab?: string; query?: string }
    | { page: "environment"; app: string; env: string; tab?: string; item?: string; query?: string }
    | { page: "configure"; app: string; env: string }
    | { page: "shell"; server: string; container: string }
    | { page: "approve"; id: string }
    | { page: "invite"; token: string }
    | { page: "docs"; doc: string; anchor?: string };

  const simplePages = ["dashboard", "apps", "launch", "import", "containers", "nodes", "devices", "account", "alerts"] as const;

  let route = $state<Route>(parse(location.hash));
  // Unknown until the first /me answers, so the sign-in page doesn't flash
  let checked = $state(false);
  let goTo = $state(false);

  const titles: Record<string, string> = {
    dashboard: "Dashboard",
    apps: "Apps",
    launch: "Launch an app",
    import: "Import from Portainer",
    containers: "Containers",
    nodes: "Nodes",
    network: "Network",
    security: "Security",
    devices: "My devices",
    databases: "Databases",
    registry: "Registry",
    routes: "Routes",
    firewall: "Firewall",
    access: "Access",
    account: "Account",
    alerts: "Alert channels",
    approve: "Approve a request",
    invite: "Welcome aboard",
  };

  let active = $derived(
    route.page === "environment" || route.page === "configure" || route.page === "launch" || route.page === "import"
      ? "apps"
      : route.page === "shell"
        ? "containers"
        : route.page === "approve"
          ? "account"
          : route.page
  );

  $effect(() => {
    // The docs set their own title, per guide
    if (route.page === "docs") return;
    document.title =
      route.page === "environment"
        ? `${route.app}/${route.env} · Docktrine`
        : route.page === "configure"
          ? `Configure ${route.app}/${route.env} · Docktrine`
          : route.page === "shell"
            ? `Shell on ${route.server} · Docktrine`
            : route.page === "databases" && route.name
              ? `${route.name === "new" ? "Create a database" : route.name} · Docktrine`
            : route.page === "routes" && route.tab === "migrate"
              ? "Migrate from NPM · Docktrine"
            : `${titles[route.page]} · Docktrine`;
  });

  function parse(hash: string): Route {
    // Only the Routes page keeps a query (its search, filters and page)
    if (/^#\/?routes(\/|\?|$)/.test(hash)) {
      const [path, query] = hash.split("?");
      const sub = path.replace(/^#\/?routes\/?/, "").split("/")[0];
      if (/^\d+$/.test(sub)) return { page: "routes", id: Number(sub) };
      return { page: "routes", tab: sub || undefined, query: query || undefined };
    }
    // #/firewall[/events|/bans|/images][?filters]
    if (/^#\/?firewall(\/|\?|$)/.test(hash)) {
      const [path, query] = hash.split("?");
      return { page: "firewall", tab: path.replace(/^#\/?firewall\/?/, "").split("/")[0] || undefined, query: query || undefined };
    }
    // An environment's logs can take a time (since, until)
    const [path, query] = hash.split("?");
    const parts = path.replace(/^#\/?/, "").split("/").map(decodeURIComponent);
    if (parts[0] === "apps" && parts.length >= 4 && parts[3] === "configure") {
      return { page: "configure", app: parts[1], env: parts[2] };
    }
    if (parts[0] === "apps" && parts.length >= 3) {
      return { page: "environment", app: parts[1], env: parts[2], tab: parts[3], item: parts.slice(4).join("/") || undefined, query: query || undefined };
    }
    if (parts[0] === "approve" && parts[1]) return { page: "approve", id: parts[1] };
    if (parts[0] === "invite" && parts[1]) return { page: "invite", token: parts[1] };
    // #/servers was the old address of the node list
    if (parts[0] === "servers") return { page: "nodes" };
    // #/users was the old address of the people list
    if (parts[0] === "users") return { page: "access", tab: "people", item: parts[1] || undefined };
    if (parts[0] === "access") return { page: "access", tab: parts[1] || undefined, item: parts.slice(2).join("/") || undefined };
    if (parts[0] === "security") return { page: "security", tab: parts[1] || undefined, item: parts.slice(2).join("/") || undefined };
    if (parts[0] === "network") return { page: "network", tab: parts[1] || undefined, item: parts.slice(2).join("/") || undefined };
    if (parts[0] === "launch" && parts[1] === "image" && parts[2]) return { page: "launch", image: parts.slice(2).join("/") };
    if (parts[0] === "launch") return { page: "launch", preset: parts[1] || undefined };
    if (parts[0] === "registry") return { page: "registry", repo: parts.slice(1).join("/") || undefined };
    if (parts[0] === "databases") {
      return { page: "databases", name: parts[1] || undefined, tab: parts[2] || undefined, item: parts.slice(3).join("/") || undefined };
    }
    if (parts[0] === "docs") return { page: "docs", doc: parts[1] || "gateway", anchor: parts.slice(2).join("/") || undefined };
    if (parts[0] === "shell" && parts[1] && parts[2]) return { page: "shell", server: parts[1], container: parts[2] };
    // #/shell/<node> was a root shell on the node, which is gone
    if (parts[0] === "shell") return { page: "nodes" };
    const page = simplePages.find((p) => p === parts[0]);
    return { page: page ?? "apps" };
  }

  // What's on screen, leaving out tabs, drawers and headings within it
  function screen(r: Route): string {
    const { tab, item, anchor, query, repo, ...rest } = r as Route & { tab?: string; item?: string; anchor?: string; query?: string; repo?: string };
    return JSON.stringify(rest);
  }

  // The top bar is in reach however far down you are, so another page has to
  // start at its top. Back and Forward keep the browser's scroll position:
  // their history entries were marked on the first visit.
  async function onHashChange() {
    const before = screen(route);
    route = parse(location.hash);
    const visited = history.state?.visited;
    if (!visited) history.replaceState({ visited: true }, "");
    if (visited || screen(route) === before) return;
    await tick();
    window.scrollTo(0, 0);
  }

  onMount(() => {
    history.replaceState({ visited: true }, "");
    loadMe().finally(() => {
      checked = true;
      // Admins land on the dashboard
      if (location.hash.replace(/^#\/?/, "") === "" && get(canEverywhere)("dashboard.view")) route = { page: "dashboard" };
    });
    const onUnauthorized = () => me.set(null);
    const onKey = (e: KeyboardEvent) => {
      // In a terminal, Ctrl+K belongs to the shell (kill to end of line)
      const inTerminal = e.target instanceof Element && e.target.closest(".xterm");
      if ((e.metaKey || (e.ctrlKey && !inTerminal)) && e.key.toLowerCase() === "k" && $me) {
        e.preventDefault();
        goTo = !goTo;
      }
    };
    window.addEventListener("docktrine:unauthorized", onUnauthorized);
    window.addEventListener("hashchange", onHashChange);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("docktrine:unauthorized", onUnauthorized);
      window.removeEventListener("hashchange", onHashChange);
      window.removeEventListener("keydown", onKey);
    };
  });
</script>

{#if route.page === "invite"}
  <Invite token={route.token} />
{:else if !checked}
  <!-- Waiting for the first /me -->
{:else if !$me}
  <Login />
{:else}
  <Header {active} ongoto={() => (goTo = true)} />
  <Sidebar {active} ongoto={() => (goTo = true)} />

  <!-- Beside the sidebar: as wide as it is, icons or names (Sidebar) -->
  <div class="md:pl-[4.5rem] {$folded ? '' : 'xl:pl-60'}">
  <UpdateNotice />
  {#if $me.viewing_as}<ViewingAs view={$me.viewing_as} />{/if}
  <main class="max-w-7xl mx-auto px-4 sm:px-6 py-8 lg:py-10">
    {#if $me.via === "key" && !$me.user && !$me.viewing_as}
      <p class="mb-8 text-sm text-muted-foreground border-l-[3px] border-brass pl-3">
        You're signed in with the API key {$me.key_name}.
        {#if route.page !== "access"}<a href="#/access/people" class="text-link hover:underline">Invite yourself</a>{:else}Invite yourself{/if}
        to sign in with a password instead.
      </p>
    {/if}

    {#if route.page === "dashboard"}
      <Dashboard />
    {:else if route.page === "apps"}
      <AppList />
    {:else if route.page === "environment"}
      {#key `${route.app}/${route.env}`}
        <EnvironmentDetail app={route.app} env={route.env} tab={route.tab} item={route.item} query={route.query} />
      {/key}
    {:else if route.page === "launch"}
      {#key `launch/${route.preset ?? ""}/${route.image ?? ""}`}<Launch preset={route.preset} initialImage={route.image} />{/key}
    {:else if route.page === "import"}
      <Import />
    {:else if route.page === "configure"}
      {#key `${route.app}/${route.env}`}
        <Launch app={route.app} env={route.env} />
      {/key}
    {:else if route.page === "containers"}
      <ContainerList />
    {:else if route.page === "nodes"}
      <ServerList />
    {:else if route.page === "network"}
      <Network tab={route.tab} item={route.item} />
    {:else if route.page === "security"}
      <Security tab={route.tab} item={route.item} />
    {:else if route.page === "databases"}
      <Databases name={route.name} tab={route.tab} item={route.item} />
    {:else if route.page === "registry"}
      <Registry repo={route.repo} />
    {:else if route.page === "routes"}
      {#if route.tab === "migrate"}<Migrate />{:else}<Routes tab={route.tab} id={route.id} query={route.query} />{/if}
    {:else if route.page === "firewall"}
      <Firewall tab={route.tab} query={route.query} />
    {:else if route.page === "access"}
      <Access tab={route.tab} item={route.item} />
    {:else if route.page === "alerts"}
      <AlertChannels />
    {:else if route.page === "devices"}
      <MyDevices />
    {:else if route.page === "approve"}
      {#key route.id}<Approve id={route.id} />{/key}
    {:else if route.page === "account"}
      <Account />
    {:else if route.page === "docs"}
      <Docs page={route.doc} anchor={route.anchor} />
    {:else if route.page === "shell"}
      {#key `${route.server}/${route.container ?? ""}`}
        <Shell server={route.server} container={route.container} />
      {/key}
    {/if}
  </main>
  </div>

  <GoTo bind:open={goTo} />
{/if}

<ConfirmDialog />
<ConfirmIdentity />
<Toaster />
