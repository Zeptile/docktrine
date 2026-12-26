<script lang="ts">
  import { onMount } from "svelte";
  import { api, type ShellTarget } from "$lib/api";
  import { can } from "$lib/session";
  import { envHref, quarantineOf } from "$lib/security";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import { ArrowLeft } from "lucide-svelte";

  // xterm is big; load it only once a shell opens
  const loadConsole = import("./Console.svelte");

  // From the URL: #/shell/<server>/<container>
  let { server, container }: { server: string; container: string } = $props();

  let target = $derived<ShellTarget>({ server, id: container });
  let name = $state<string | null>(null);
  // Its environment, when that's in quarantine
  let held = $state<string | undefined>();

  onMount(() => {
    // The shell opens either way: in quarantine the server says no too
    api.containers.get(container, server).then(async (c) => {
      name = c.name.replace(/^\//, "");
      held = quarantineOf(await api.apps.list(), c.app || c.labels?.["docktrine.app"], c.app ? c.env : c.labels?.["docktrine.env"]);
    }).catch(() => {});
  });

  // The server checks the container's app too; offer it if held anywhere on this server or app
  let allowed = $derived($can("containers.shell"));
  let label = $derived(`${name ?? container.slice(0, 12)} on ${server}`);
</script>

<div class="flex flex-wrap items-end justify-between gap-4 mb-5">
  <div class="min-w-0">
    <a href="#/containers" class="text-sm text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5">
      <ArrowLeft class="w-3.5 h-3.5" /> Containers
    </a>
    <h1 class="page-title mt-1 truncate">
      Shell in <span class="engraved">{name ?? container.slice(0, 12)}</span>
    </h1>
    <p class="text-muted-foreground mt-1">
      A shell inside the container on {server}, as its default user. Changes outside its volumes are lost when it's recreated.
    </p>
  </div>
</div>

{#if !allowed}
  <Alert>Opening a shell in a container needs the deployer role.</Alert>
{:else if held}
  {@const [app, env] = held.split("/")}
  <Alert kind="warning">{held} is in quarantine, so there's no shell in its containers. <a class="underline underline-offset-2 font-medium" href={envHref(app, env)}>Its quarantine</a></Alert>
{:else}
  {#await loadConsole}
    <Loading label="Loading the terminal" />
  {:then { default: Console }}
    <Console {target} {label} class="h-[calc(100dvh-18.5rem)] min-h-[22rem]" />
  {/await}
  <p class="hint">
    Copy with {navigator.platform.toUpperCase().includes("MAC") ? "⌘C" : "Ctrl+Shift+C"}, paste with
    {navigator.platform.toUpperCase().includes("MAC") ? "⌘V" : "Ctrl+Shift+V"}. The shell ends when you leave this page, and
    after 30 minutes without input.
  </p>
{/if}
