<script lang="ts">
  // #/ lists every screen; #/security is the page itself. The product's
  // App.svelte parses its addresses the same way.
  import Header from "$lib/components/Header.svelte";
  import Sidebar from "$lib/components/Sidebar.svelte";
  import ConfirmDialog from "$lib/components/ui/ConfirmDialog.svelte";
  import Toaster from "$lib/components/ui/Toaster.svelte";
  import { folded } from "$lib/layout";
  import { tick } from "svelte";
  import Configure from "./Configure.svelte";
  import Elsewhere from "./Elsewhere.svelte";
  import Environment from "./Environment.svelte";
  import Machine from "./Machine.svelte";
  import Overview from "./Overview.svelte";
  import Screens from "./Screens.svelte";

  const parse = () => {
    const [path, query] = location.hash.split("?");
    const parts = path.replace(/^#\/?/, "").split("/").map(decodeURIComponent);
    return { parts, view: new URLSearchParams(query).get("view") ?? "" };
  };
  let route = $state(parse());
  let p = $derived(route.parts);
  let page = $derived(p[0]);

  async function change() {
    const before = route.parts.slice(0, 3).join("/");
    route = parse();
    if (route.parts.slice(0, 3).join("/") === before) return;
    await tick();
    window.scrollTo(0, 0);
  }
  let active = $derived(page === "elsewhere" ? "dashboard" : page);
</script>

<svelte:window onhashchange={change} />

<Header {active} ongoto={() => {}} />
<Sidebar {active} ongoto={() => {}} />
<div class="md:pl-[4.5rem] {$folded ? '' : 'xl:pl-60'}">
  <main class="max-w-7xl mx-auto px-4 sm:px-6 py-8 lg:py-10">
    {#if page === "security" && p[1] === "nodes" && p[2]}
      {#key p[2]}<Machine name={p[2]} item={p[3]} view={route.view} />{/key}
    {:else if page === "security" && p[1] === "gateway"}<Machine name="" view={route.view} />
    {:else if page === "security"}<Overview tab={p[1]} view={route.view} />
    {:else if page === "apps" && p[2] && p[3] === "configure"}
      {#key p[1]}<Configure app={p[1]} env={p[2]} />{/key}
    {:else if page === "apps" && p[2]}
      {#key p[1]}<Environment app={p[1]} env={p[2]} tab={p[3]} item={p[4]} view={route.view} />{/key}
    {:else if page === "elsewhere"}<Elsewhere />
    {:else}<Screens />{/if}
  </main>
</div>

<ConfirmDialog />
<Toaster />
{#if page && !navigator.webdriver}
  <a href="#/" class="fixed bottom-3 right-3 z-40 rounded-md border border-dashed bg-card px-2.5 py-1.5 text-[12px] text-muted-foreground hover:text-foreground">Prototype: all screens</a>
{/if}
