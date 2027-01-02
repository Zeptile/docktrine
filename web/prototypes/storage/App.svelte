<script lang="ts">
  // The product's frame around the prototype's pages
  import { onMount, tick } from "svelte";
  import GoTo from "$lib/components/GoTo.svelte";
  import Header from "$lib/components/Header.svelte";
  import Sidebar from "$lib/components/Sidebar.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import ConfirmDialog from "$lib/components/ui/ConfirmDialog.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Toaster from "$lib/components/ui/Toaster.svelte";
  import { folded } from "$lib/layout";
  import { Map } from "lucide-svelte";
  import Bar from "./Bar.svelte";
  import Environment from "./pages/Environment.svelte";
  import Storage from "./pages/Storage.svelte";
  import { framed, go, s } from "./store.svelte";

  const read = () => {
    const [path, query = ""] = location.hash.split("?");
    return { path, query, parts: path.replace(/^#\/?/, "").split("/").filter(Boolean).map(decodeURIComponent) };
  };
  let at = $state(read());
  let goTo = $state(false);
  // Another page, not a drawer or tab of this one
  const screen = (p: string[]) => p.slice(0, p[0] === "apps" ? 3 : 2).join("/");

  onMount(() => {
    const changed = async () => {
      const before = screen(at.parts);
      at = read();
      if (screen(at.parts) === before) return;
      await tick();
      scrollTo(0, 0);
    };
    addEventListener("hashchange", changed);
    return () => removeEventListener("hashchange", changed);
  });

  let op = $derived(at.query.startsWith("log=") ? s.ops[decodeURIComponent(at.query.slice(4))] : undefined);
</script>

<Header active={at.parts[0]} ongoto={() => (goTo = true)} />
<Sidebar active={at.parts[0]} ongoto={() => (goTo = true)} />
<div class="md:pl-[4.5rem] {$folded ? '' : 'xl:pl-60'}">
  <main class="max-w-7xl mx-auto px-4 sm:px-6 py-8 lg:py-10 {framed ? '' : 'pb-24 lg:pb-24'}">
    {#if at.parts[0] === "storage"}<Storage tab={at.parts[1]} item={at.parts.slice(2)} />
    {:else if at.parts[0] === "apps" && at.parts[2]}
      {#key at.parts[1]}<Environment app={at.parts[1]} env={at.parts[2]} tab={at.parts[3]} item={at.parts[4]} />{/key}
    {:else}
      <Empty title="Not in this prototype" icon={Map}>It has Storage, and the Backups and SQLite tabs of an app.
        {#snippet action()}<Button href="#/storage">Go to Storage</Button>{/snippet}</Empty>
    {/if}
  </main>
</div>
<Drawer open={!!op} title={op?.title ?? ""} subtitle="Log" onclose={() => go(at.path)}>
  <pre class="terminal rounded-md p-4 whitespace-pre-wrap">{op?.log.join("\n")}</pre>
</Drawer>
{#if !framed}<Bar hash={location.hash} />{/if}
<GoTo bind:open={goTo} />
<ConfirmDialog />
<Toaster />
