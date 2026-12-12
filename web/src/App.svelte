<script lang="ts">
  import AppList from "./lib/components/AppList.svelte";
  import EnvironmentDetail from "./lib/components/EnvironmentDetail.svelte";
  import ContainerList from "./lib/components/ContainerList.svelte";
  import ServerList from "./lib/components/ServerList.svelte";
  import Launch from "./lib/components/Launch.svelte";
  import Import from "./lib/components/Import.svelte";
  import Access from "./lib/components/Access.svelte";
  import Registry from "./lib/components/Registry.svelte";
  import Dashboard from "./lib/components/Dashboard.svelte";
  import Account from "./lib/components/Account.svelte";
  import Login from "./lib/components/Login.svelte";
  import Invite from "./lib/components/Invite.svelte";
  import GoTo from "./lib/components/GoTo.svelte";
  import Shell from "./lib/components/Shell.svelte";
  import Docs from "./lib/components/Docs.svelte";
  import Routes from "./lib/components/Routes.svelte";
  import Migrate from "./lib/components/Migrate.svelte";
  import Logo from "./lib/components/ui/Logo.svelte";
  import ConfirmDialog from "./lib/components/ui/ConfirmDialog.svelte";
  import Toaster from "./lib/components/ui/Toaster.svelte";
  import { me, can, canEverywhere, loadMe, signOut, displayName } from "./lib/session";
  import { theme, type Theme } from "./lib/theme";
  import { onMount } from "svelte";
  import { get } from "svelte/store";
  import { Sun, Moon, Monitor, LogOut, Search, BookOpen } from "lucide-svelte";

  // Routes: #/dashboard, #/apps, #/apps/<app>/<env>[/<tab>], #/apps/<app>/<env>/configure,
  // #/launch[/<catalog entry>], #/launch/image/<image>, #/import,
  // #/containers, #/nodes, #/registry[/<repository>], #/routes[/migrate],
  // #/access[/<tab>[/<item>]], #/account, #/shell/<node>[/<container>],
  // #/invite/<token>, #/docs[/<guide>[/<heading>]], #/docs/api[/<endpoint>]
  type Route =
    | { page: "dashboard" | "apps" | "import" | "containers" | "nodes" | "account" }
    | { page: "access"; tab?: string; item?: string }
    | { page: "launch"; preset?: string; image?: string }
    | { page: "registry"; repo?: string }
    | { page: "routes"; tab?: string }
    | { page: "environment"; app: string; env: string; tab?: string }
    | { page: "configure"; app: string; env: string }
    | { page: "shell"; server: string; container?: string }
    | { page: "invite"; token: string }
    | { page: "docs"; doc: string; anchor?: string };

  const simplePages = ["dashboard", "apps", "launch", "import", "containers", "nodes", "account"] as const;

  let route = $state<Route>(parse(location.hash));
  // Unknown until the first /me answers, so the sign-in page doesn't flash
  let checked = $state(false);
  let goTo = $state(false);

  const nav = [
    { id: "apps", label: "Apps" },
    { id: "containers", label: "Containers" },
    { id: "nodes", label: "Nodes" },
  ];

  const themes: { id: Theme; label: string }[] = [
    { id: "system", label: "Match system theme" },
    { id: "light", label: "Light theme" },
    { id: "dark", label: "Dark theme" },
  ];

  const titles: Record<string, string> = {
    dashboard: "Dashboard",
    apps: "Apps",
    launch: "Launch an app",
    import: "Import from Portainer",
    containers: "Containers",
    nodes: "Nodes",
    registry: "Registry",
    routes: "Routes",
    access: "Access",
    account: "Account",
    invite: "Welcome aboard",
  };

  let active = $derived(
    route.page === "environment" || route.page === "configure" || route.page === "launch" || route.page === "import"
      ? "apps"
      : route.page === "shell"
        ? route.container ? "containers" : "nodes"
        : route.page
  );
  let themeLabel = $derived(themes.find((t) => t.id === $theme)?.label);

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
            : route.page === "routes" && route.tab === "migrate"
              ? "Migrate from NPM · Docktrine"
            : `${titles[route.page]} · Docktrine`;
  });

  function parse(hash: string): Route {
    const parts = hash.replace(/^#\/?/, "").split("/").map(decodeURIComponent);
    if (parts[0] === "apps" && parts.length >= 4 && parts[3] === "configure") {
      return { page: "configure", app: parts[1], env: parts[2] };
    }
    if (parts[0] === "apps" && parts.length >= 3) {
      return { page: "environment", app: parts[1], env: parts[2], tab: parts[3] };
    }
    if (parts[0] === "invite" && parts[1]) return { page: "invite", token: parts[1] };
    // #/servers was the old address of the node list
    if (parts[0] === "servers") return { page: "nodes" };
    // #/users was the old address of the people list
    if (parts[0] === "users") return { page: "access", tab: "people", item: parts[1] || undefined };
    if (parts[0] === "access") return { page: "access", tab: parts[1] || undefined, item: parts.slice(2).join("/") || undefined };
    if (parts[0] === "launch" && parts[1] === "image" && parts[2]) return { page: "launch", image: parts.slice(2).join("/") };
    if (parts[0] === "launch") return { page: "launch", preset: parts[1] || undefined };
    if (parts[0] === "routes") return { page: "routes", tab: parts[1] || undefined };
    if (parts[0] === "registry") return { page: "registry", repo: parts.slice(1).join("/") || undefined };
    if (parts[0] === "docs") return { page: "docs", doc: parts[1] || "gateway", anchor: parts.slice(2).join("/") || undefined };
    if (parts[0] === "shell" && parts[1]) return { page: "shell", server: parts[1], container: parts[2] || undefined };
    const page = simplePages.find((p) => p === parts[0]);
    return { page: page ?? "apps" };
  }

  function cycleTheme() {
    const i = themes.findIndex((t) => t.id === $theme);
    theme.set(themes[(i + 1) % themes.length].id);
  }

  function initials(name: string) {
    const words = name.trim().split(/[\s._-]+/).filter(Boolean);
    return ((words[0]?.[0] ?? "?") + (words[1]?.[0] ?? "")).toUpperCase();
  }

  onMount(() => {
    loadMe().finally(() => {
      checked = true;
      // Admins land on the dashboard
      if (location.hash.replace(/^#\/?/, "") === "" && get(canEverywhere)("dashboard.view")) route = { page: "dashboard" };
    });
    const onUnauthorized = () => me.set(null);
    const onHashChange = () => (route = parse(location.hash));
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
  <header class="bg-iron text-iron-foreground">
    <div class="max-w-7xl mx-auto px-4 sm:px-6 flex flex-wrap items-center gap-x-3 sm:gap-x-6">
      <a href="#/apps" class="flex items-center gap-2.5 h-16 shrink-0" aria-label="Docktrine home">
        <Logo class="w-8 h-8 sm:w-9 sm:h-9" />
        <span class="font-slab text-xl sm:text-2xl font-bold tracking-[0.01em]">Docktrine</span>
      </a>

      <nav
        class="order-last md:order-none basis-full md:basis-auto flex gap-1 overflow-x-auto pb-3 md:pb-0"
        aria-label="Main"
      >
        {#if $canEverywhere("dashboard.view")}
          {@render navLink("dashboard", "Dashboard")}
        {/if}
        {#each nav as item}
          {@render navLink(item.id, item.label)}
        {/each}
        {#if $can("registry.pull")}
          {@render navLink("registry", "Registry")}
        {/if}
        {#if $canEverywhere("routes.manage")}
          {@render navLink("routes", "Routes")}
        {/if}
        {#if $canEverywhere("users.manage") || $canEverywhere("audit.view")}
          {@render navLink("access", "Access")}
        {/if}
      </nav>

      <div class="ml-auto flex items-center sm:gap-1">
        <button
          class="h-9 px-2 sm:px-2.5 flex items-center gap-2 rounded-md text-sm text-iron-muted hover:text-iron-foreground hover:bg-white/10"
          onclick={() => (goTo = true)}
          aria-label="Go to an app or page"
        >
          <Search class="w-4 h-4" />
          <kbd class="hidden lg:inline font-sans text-xs border border-white/20 rounded px-1">⌘K</kbd>
        </button>
        <a
          href="#/docs"
          class="h-9 w-8 sm:w-9 grid place-items-center rounded-md hover:text-iron-foreground hover:bg-white/10
            {active === 'docs' ? 'text-iron-foreground bg-white/10' : 'text-iron-muted'}"
          title="Docs and API reference"
          aria-label="Docs and API reference"
        >
          <BookOpen class="w-4 h-4" />
        </a>
        <button
          class="h-9 w-8 sm:w-9 grid place-items-center rounded-md text-iron-muted hover:text-iron-foreground hover:bg-white/10"
          onclick={cycleTheme}
          title={themeLabel}
          aria-label="{themeLabel}, click to change"
        >
          {#if $theme === "light"}
            <Sun class="w-4 h-4" />
          {:else if $theme === "dark"}
            <Moon class="w-4 h-4" />
          {:else}
            <Monitor class="w-4 h-4" />
          {/if}
        </button>
        <a
          href="#/account"
          class="flex items-center gap-2 h-10 px-1 sm:pr-2.5 rounded-full hover:bg-white/10
            {active === 'account' ? 'bg-white/10' : ''}"
          title="Your account"
        >
          <span class="w-8 h-8 rounded-full brass-fill grid place-items-center text-xs font-bold">
            {initials(displayName($me))}
          </span>
          <span class="hidden sm:block text-sm leading-tight">
            {displayName($me)}
            <span class="block text-[11px] text-iron-muted">{$me.role === "none" ? "no access" : $me.role}{$me.via === "key" ? ", API key" : ""}</span>
          </span>
        </a>
        <button
          class="h-9 w-8 sm:w-9 grid place-items-center rounded-md text-iron-muted hover:text-iron-foreground hover:bg-white/10"
          onclick={signOut}
          title="Sign out"
          aria-label="Sign out"
        >
          <LogOut class="w-4 h-4" />
        </button>
      </div>
    </div>
  </header>
  <div class="brass-trim" aria-hidden="true"></div>

  <main class="max-w-7xl mx-auto px-4 sm:px-6 py-8 lg:py-10">
    {#if $me.via === "key" && !$me.user}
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
        <EnvironmentDetail app={route.app} env={route.env} tab={route.tab} />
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
    {:else if route.page === "registry"}
      <Registry repo={route.repo} />
    {:else if route.page === "routes"}
      {#if route.tab === "migrate"}<Migrate />{:else}<Routes />{/if}
    {:else if route.page === "access"}
      <Access tab={route.tab} item={route.item} />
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

  <GoTo bind:open={goTo} />
{/if}

{#snippet navLink(id: string, label: string)}
  <a
    href="#/{id}"
    aria-current={active === id ? "page" : undefined}
    class="h-9 px-2 sm:px-3 flex-1 md:flex-none flex items-center justify-center rounded-md text-sm whitespace-nowrap
      {active === id ? 'brass-fill font-semibold' : 'text-iron-muted hover:text-iron-foreground hover:bg-white/10'}"
  >
    {label}
  </a>
{/snippet}

<ConfirmDialog />
<Toaster />
