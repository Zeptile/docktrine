<script lang="ts">
  import { onMount } from "svelte";
  import { nodeHref } from "./network/util";
  import { api, type AlertRow, type Server, type ServerHealth, type NodeJoin, type NetworkView, ApiError } from "$lib/api";
  import { bytes } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { can, canEverywhere } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import State from "./ui/State.svelte";
  import { machineHref, nodeLine } from "$lib/security";
  import AddNode from "./servers/AddNode.svelte";
  import { Plus, Trash2, Activity, Network, Eraser, Pencil, RefreshCw, Cable } from "lucide-svelte";

  type Panel = "edit" | "ingress" | "prune" | null;

  let servers: Server[] = [];
  let loading = false;
  let loaded = false;
  let error: string | null = null;
  let showCreateForm = false;
  // Adding a node with the install command; the manual form is the other way
  let showJoin = false;
  // Install commands that haven't been used yet
  let pendingJoins: NodeJoin[] = [];
  let newServer: Server = blankServer();

  // Per-server UI state, keyed by name
  let health: Record<string, ServerHealth | "loading"> = {};
  let panel: Record<string, Panel> = {};
  let busy: Record<string, boolean> = {};
  let edits: Record<string, Server> = {};
  let ingress: Record<string, { port: number; bind: string }> = {};
  let pruneAll: Record<string, boolean> = {};
  // The WireGuard network, for those who may see it; null while it's off
  let network: NetworkView | null = null;
  // The open ones, for each node's Security line; null when they can't be read
  let alerts: AlertRow[] | null = null;
  let moving: Record<string, boolean> = {};

  onMount(async () => {
    await loadServers();
  });

  function blankServer(): Server {
    return { name: "", host: "", description: "", ingress_host: "", ingress_port: undefined };
  }

  async function loadServers() {
    try {
      loading = true;
      error = null;
      servers = await api.servers.list();
      api.alerts().then((a) => (alerts = a), () => (alerts = null));
      loaded = true;
      servers.forEach((s) => checkHealth(s.name));
      loadJoins();
      loadNetwork();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load nodes";
    } finally {
      loading = false;
    }
  }

  async function loadJoins() {
    if (!$canEverywhere("servers.manage")) return;
    try {
      pendingJoins = (await api.joins.list()).filter(
        (j) => j.status !== "joined" && new Date(j.expires_at).getTime() > Date.now()
      );
    } catch {
      pendingJoins = [];
    }
  }

  async function revokeJoin(j: NodeJoin) {
    try {
      await api.joins.revoke(j.id);
      toast("Install command revoked");
      await loadJoins();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't revoke the install command";
    }
  }

  function startAdding() {
    showCreateForm = false;
    showJoin = true;
  }

  async function nodeJoined(name: string) {
    toast(`${name} joined`);
    await loadServers();
  }

  async function checkHealth(name: string) {
    health[name] = "loading";
    try {
      health[name] = await api.servers.health(name);
    } catch (e) {
      health[name] = {
        reachable: false,
        error: e instanceof ApiError ? e.message : "Health check failed",
      };
    }
  }

  async function createServer() {
    error = null;
    try {
      await api.servers.create({
        ...newServer,
        ingress_port: newServer.ingress_port ? Number(newServer.ingress_port) : undefined,
      });
      toast(`${newServer.name} added`);
      showCreateForm = false;
      newServer = blankServer();
      await loadServers();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't add the node";
    }
  }

  async function loadNetwork() {
    if (!$canEverywhere("network.view")) return;
    try {
      const v = await api.network.get();
      network = v.enabled ? v : null;
    } catch {
      network = null;
    }
  }

  // Takes the network, so the template redraws when it loads
  function memberOf(net: NetworkView | null, name: string) {
    return net?.members.find((m) => m.kind === "node" && m.server === name);
  }

  async function moveToNetwork(name: string) {
    const ok = await confirmAction({
      title: `Move ${name} onto the network?`,
      message: `Docktrine starts docktrine-wg on ${name}, gives it a private address, checks SSH and Docker over the tunnel, then reaches it there. Its ingress and its apps' routes follow. If any check fails, everything is undone; its public SSH stays as it is.`,
      confirmLabel: "Move to the network",
    });
    if (!ok) return;
    moving[name] = true;
    try {
      await api.network.join(name);
      toast(`${name} is on the network`);
      await loadServers();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't move the node", "error");
    } finally {
      moving[name] = false;
      loadNetwork();
    }
  }

  async function deleteServer(name: string) {
    const ok = await confirmAction({
      title: `Remove ${name}?`,
      message: `Docktrine forgets ${name}. Nothing on the node itself is stopped or deleted, and you can add it back later.`,
      confirmLabel: "Remove node",
      danger: true,
    });
    if (!ok) return;
    error = null;
    try {
      await api.servers.delete(name);
      toast(`${name} removed`);
      await loadServers();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't remove the node";
    }
  }

  function toggle(server: Server, which: Panel) {
    const name = server.name;
    panel[name] = panel[name] === which ? null : which;
    if (which === "edit") edits[name] = { ...server };
    if (which === "ingress") {
      const h = health[name];
      const now = h && h !== "loading" && h.ingress_port ? h : null;
      ingress[name] ??= now
        ? // As it's published now
          { port: now.ingress_port ?? 8880, bind: now.ingress_bind ?? "" }
        : {
            port: server.ingress_port || 8880,
            // Nodes reached through an SSH tunnel only need the ingress on loopback
            bind: server.ingress_host === "127.0.0.1" || server.ingress_host === "localhost" ? "127.0.0.1" : "",
          };
    }
  }

  async function run(name: string, action: () => Promise<string>) {
    busy[name] = true;
    error = null;
    try {
      toast(await action());
      panel[name] = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Request failed";
    } finally {
      busy[name] = false;
    }
  }

  function saveEdit(name: string) {
    const s = edits[name];
    run(name, async () => {
      await api.servers.update(name, {
        host: s.host,
        description: s.description,
        ingress_host: s.ingress_host,
        ingress_port: s.ingress_port ? Number(s.ingress_port) : 0,
      });
      await loadServers();
      return `${name} saved`;
    });
  }

  function installIngress(name: string) {
    const opts = ingress[name];
    run(name, async () => {
      const res = await api.servers.installIngress(name, {
        port: Number(opts.port),
        bind: opts.bind || undefined,
      });
      await checkHealth(name);
      return res.message;
    });
  }

  async function prune(name: string) {
    const all = !!pruneAll[name];
    if (all) {
      const ok = await confirmAction({
        title: `Remove every unused image on ${name}?`,
        message: "Includes images Docktrine didn't create. They'll have to be pulled or rebuilt to be used again.",
        confirmLabel: "Remove images",
        danger: true,
      });
      if (!ok) return;
    }
    run(name, async () => {
      const res = await api.servers.prune(name, all);
      await checkHealth(name);
      return `Removed ${res.images_deleted} image(s) from ${name}, freeing ${bytes(res.space_reclaimed)}`;
    });
  }

  function healthTone(h: ServerHealth | "loading" | undefined) {
    if (!h || h === "loading") return "text-muted-foreground";
    return h.reachable ? "text-success" : "text-destructive";
  }

  function healthLight(h: ServerHealth | "loading" | undefined) {
    if (!h || h === "loading") return "light-deploying";
    return h.reachable ? "light-live" : "light-failed";
  }
</script>

<div class="space-y-8">
  <div class="flex flex-wrap items-end justify-between gap-4">
    <div>
      <h1 class="page-title">Nodes</h1>
      <p class="text-muted-foreground mt-1.5">The compute nodes your apps run on: the machines that host their containers, reached over SSH.</p>
    </div>
    <div class="flex items-center gap-2">
      <Button variant="ghost" size="icon" onclick={loadServers} disabled={loading} title="Refresh" aria-label="Refresh">
        <RefreshCw class={loading ? "animate-spin" : ""} />
      </Button>
      {#if !showCreateForm && !showJoin && $canEverywhere("servers.manage")}
        <Button onclick={startAdding}>
          <Plus /> Add node
        </Button>
      {/if}
    </div>
  </div>

  {#if error}
    <Alert>{error}</Alert>
  {/if}

  {#if showJoin}
    <AddNode
      onjoined={nodeJoined}
      onclose={() => {
        showJoin = false;
        loadJoins();
      }}
      onmanual={() => {
        showJoin = false;
        showCreateForm = true;
      }}
    />
  {/if}

  {#if pendingJoins.length && !showJoin}
    <ul class="space-y-2">
      {#each pendingJoins as j (j.id)}
        {@const left = Math.max(0, Math.round((new Date(j.expires_at).getTime() - Date.now()) / 60000))}
        <li class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-dashed px-4 py-2.5 text-sm">
          <span class="flex items-center gap-2.5 min-w-0">
            <span class="light {j.status === 'failed' ? 'light-failed' : 'light-deploying'}"></span>
            <span class="min-w-0">
              {#if j.status === "failed"}
                {j.name || "A new node"} failed to join: <span class="text-muted-foreground">{j.error}</span>
              {:else if j.status === "joining"}
                {j.name || "A new node"} is joining…
              {:else}
                Waiting for {j.name || "a new node"} to run its install command
              {/if}
              <span class="text-muted-foreground"> · expires in {left} min</span>
            </span>
          </span>
          {#if j.status !== "joining"}
            <Button size="sm" variant="ghost" onclick={() => revokeJoin(j)}>Revoke</Button>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}

  {#if showCreateForm}
    <div class="rounded-lg bg-plate/70">
      <form
        onsubmit={(e) => {
          e.preventDefault();
          createServer();
        }}
        class="p-6 flex-1 min-w-0 space-y-5"
      >
        <div>
          <h2 class="text-lg font-semibold">Add a node by its Docker host</h2>
          <p class="text-sm text-muted-foreground mt-1 max-w-2xl">
            For a machine that already has Docker and an SSH user that accepts Docktrine's key, listed
            in Docktrine's known_hosts.
            <button type="button" class="underline underline-offset-2 hover:text-foreground" onclick={startAdding}>Use an install command instead</button>
          </p>
        </div>
        <div class="grid sm:grid-cols-[minmax(0,1fr)_minmax(0,2fr)] gap-4">
          <div>
            <label for="name" class="label">Name</label>
            <input id="name" bind:value={newServer.name} required class="input" placeholder="prod-1" autocomplete="off" />
            <p class="hint">What docktrine.yaml calls it in <code>node:</code></p>
          </div>
          <div>
            <label for="host" class="label">Docker host</label>
            <input id="host" bind:value={newServer.host} required class="input font-mono" placeholder="ssh://deploy@server.example.com" autocomplete="off" />
          </div>
        </div>

        <div>
          <label for="description" class="label">Description <span class="text-muted-foreground font-normal">(optional)</span></label>
          <input id="description" bind:value={newServer.description} class="input" />
        </div>

        <fieldset>
          <legend class="label">Where the gateway reaches this node's ingress</legend>
          <div class="grid grid-cols-[minmax(0,2fr)_minmax(0,1fr)] gap-4">
            <div>
              <label for="ingress-host" class="block text-[13px] text-muted-foreground mb-1">Address</label>
              <input id="ingress-host" bind:value={newServer.ingress_host} class="input font-mono" placeholder="127.0.0.1" />
            </div>
            <div>
              <label for="ingress-port" class="block text-[13px] text-muted-foreground mb-1">Port</label>
              <input id="ingress-port" bind:value={newServer.ingress_port} type="number" class="input font-mono" placeholder="8880" />
            </div>
          </div>
          <p class="hint">
            The gateway forwards this node's hostnames here, e.g. its end of an SSH tunnel.
            Hostnames don't work without it.
          </p>
        </fieldset>

        <div class="flex justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            onclick={() => {
              showCreateForm = false;
              newServer = blankServer();
            }}
          >
            Cancel
          </Button>
          <Button type="submit">Add node</Button>
        </div>
      </form>
    </div>
  {/if}

  {#if !loaded && loading}
    <Loading label="Loading nodes" />
  {:else if loaded && servers.length === 0 && !showCreateForm && !showJoin}
    <div>
      <p class="text-muted-foreground mb-4">No nodes yet. Add the first compute node your apps will run on.</p>
      {#if $canEverywhere("servers.manage")}<Button onclick={startAdding}><Plus /> Add node</Button>{/if}
    </div>
  {:else}
    <div class="space-y-6">
      {#each servers as server (server.id)}
        {@const h = health[server.name]}
        <section class="riveted px-6 sm:px-8 pb-6">
          <div class="pt-5">
            <div class="flex flex-wrap items-start justify-between gap-4">
              <div class="min-w-0">
                <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <span class="light {healthLight(h)}"></span>
                  <h2 class="engraved text-[1.4rem] leading-none min-w-0 [overflow-wrap:anywhere]">{server.name}</h2>
                  {#if server.is_default}
                    <span class="text-xs px-1.5 h-5 inline-flex items-center rounded-sm border text-muted-foreground" title="Used when docktrine.yaml doesn't name a node">default</span>
                  {/if}
                  <span class="text-sm {healthTone(h)}">
                    {#if h === "loading" || !h}checking…{:else if h.reachable}online{:else}unreachable{/if}
                  </span>
                </div>
                {#if server.description}
                  <p class="text-sm text-muted-foreground mt-1">{server.description}</p>
                {/if}
              </div>

              <div class="flex flex-wrap items-center gap-1.5">
                <Button size="sm" variant="ghost" onclick={() => checkHealth(server.name)} title="Check again" aria-label="Check {server.name} again">
                  <Activity />
                </Button>
                {#if $can("servers.manage", { server: server.name })}
                <Button size="sm" variant={panel[server.name] === "edit" ? "secondary" : "outline"} onclick={() => toggle(server, "edit")} aria-expanded={panel[server.name] === "edit"}>
                  <Pencil /> Edit
                </Button>
                <Button size="sm" variant={panel[server.name] === "ingress" ? "secondary" : "outline"} onclick={() => toggle(server, "ingress")} aria-expanded={panel[server.name] === "ingress"}>
                  <Network /> Ingress
                </Button>
                <Button size="sm" variant={panel[server.name] === "prune" ? "secondary" : "outline"} onclick={() => toggle(server, "prune")} aria-expanded={panel[server.name] === "prune"}>
                  <Eraser /> Prune
                </Button>
                {#if network && !memberOf(network, server.name) && $canEverywhere("network.manage") && server.host.startsWith("ssh://")}
                  <Button size="sm" variant="outline" disabled={moving[server.name]} onclick={() => moveToNetwork(server.name)}>
                    <Cable /> {moving[server.name] ? "Moving…" : "Move to the network"}
                  </Button>
                {/if}
                {/if}
              </div>
            </div>

            {#if h && h !== "loading" && h.warnings?.length}
              <div class="mt-4">
                <Alert>
                  Docker on {server.name} answers on the network without a password, so anyone who reaches it is root there. Close that port; Docktrine can reach the node over ssh://.
                  {#each h.warnings as w}<span class="block mt-1 font-mono text-[12px] break-words">{w}</span>{/each}
                </Alert>
              </div>
            {/if}

            <dl class="mt-5 grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-x-6 gap-y-4 text-sm">
              <div class="min-w-0 sm:col-span-2">
                <dt class="text-[13px] text-muted-foreground">Docker host</dt>
                <dd class="font-mono text-[13px] truncate mt-0.5" title={server.host}>{server.host}</dd>
              </div>
              <div class="min-w-0 sm:col-span-2">
                <dt class="text-[13px] text-muted-foreground">Ingress</dt>
                <dd class="mt-0.5">
                  {#if h && h !== "loading" && h.reachable}
                    <span class={h.ingress === "running" ? "text-success" : "text-warning"}>{h.ingress === "running" ? "Running" : h.ingress}</span>,
                  {/if}
                  {#if server.ingress_host && server.ingress_port}
                    gateway forwards to <span class="font-mono text-[13px]">{server.ingress_host}:{server.ingress_port}</span>
                  {:else}
                    <span class="text-warning">no gateway target set, so hostnames won't work</span>
                  {/if}
                  {#if h && h !== "loading" && h.reachable}
                    {#if h.ingress_socket === "direct"}
                      <span class="block mt-0.5 text-warning" data-testid="ingress-socket">Update due: it still uses Docker's own socket. Install it again under Ingress.</span>
                    {:else if h.ingress_socket === "stopped"}
                      <span class="block mt-0.5 text-warning" data-testid="ingress-socket">docktrine-socket isn't running, so new containers get no routes. Install it again under Ingress.</span>
                    {:else if h.ingress_socket === "unknown"}
                      <span class="block mt-0.5 text-warning" data-testid="ingress-socket">Couldn't tell how it reaches Docker.</span>
                    {/if}
                  {/if}
                </dd>
              </div>
              {#if network}
                {@const nm = memberOf(network, server.name)}
                <div class="min-w-0 sm:col-span-2" data-testid="node-network">
                  <dt class="text-[13px] text-muted-foreground">Network</dt>
                  <dd class="mt-0.5">
                    {#if nm}
                      <span class={nm.status === "up" ? "text-success" : nm.status === "down" ? "text-destructive" : nm.status === "asleep" ? "text-muted-foreground" : "text-warning"}>{nm.status}</span>
                      at <span class="font-mono text-[13px]">{nm.address}</span>{#if nm.intermittent}, intermittent{/if}
                      · <a href={nodeHref(server.name)} class="text-link hover:underline">Network</a>
                    {:else}
                      <span class="text-muted-foreground">not on the network</span>
                    {/if}
                  </dd>
                </div>
              {/if}
              {#if alerts && $can("servers.manage", { server: server.name })}
                <div class="min-w-0 sm:col-span-2" data-testid="node-security">
                  <dt class="text-[13px] text-muted-foreground">Security</dt>
                  <dd class="mt-0.5 flex flex-wrap items-baseline gap-x-2"><State {...nodeLine(server, alerts)} /> <a href={machineHref(server.name)} class="text-link hover:underline">Checks</a></dd>
                </div>
              {/if}
              {#if h && h !== "loading" && h.reachable}
                <div>
                  <dt class="text-[13px] text-muted-foreground">Docker</dt>
                  <dd class="mt-0.5">{h.server_version} on {h.os}</dd>
                </div>
                <div>
                  <dt class="text-[13px] text-muted-foreground">Capacity</dt>
                  <dd class="mt-0.5">{h.cpus} CPUs, {bytes(h.memory_bytes)}</dd>
                </div>
                <div>
                  <dt class="text-[13px] text-muted-foreground">Containers</dt>
                  <dd class="mt-0.5">{h.containers_running} running of {h.containers}</dd>
                </div>
                <div>
                  <dt class="text-[13px] text-muted-foreground">Images</dt>
                  <dd class="mt-0.5">{h.images}</dd>
                </div>
              {:else if h && h !== "loading"}
                <div class="sm:col-span-2 lg:col-span-4">
                  <dt class="text-[13px] text-muted-foreground">Error</dt>
                  <dd class="mt-0.5 text-destructive break-words">{h.error}</dd>
                </div>
              {/if}
            </dl>
          </div>

          {#if panel[server.name] === "edit" && edits[server.name]}
            <form
              class="mt-5 rounded-lg bg-plate/70 p-5 sm:p-6 grid sm:grid-cols-2 gap-4"
              onsubmit={(e) => {
                e.preventDefault();
                saveEdit(server.name);
              }}
            >
              <label class="text-sm">
                <span class="label">Docker host</span>
                <input bind:value={edits[server.name].host} required class="input font-mono" />
              </label>
              <label class="text-sm">
                <span class="label">Description</span>
                <input bind:value={edits[server.name].description} class="input" />
              </label>
              <label class="text-sm">
                <span class="label">Gateway ingress host</span>
                <input bind:value={edits[server.name].ingress_host} class="input font-mono" placeholder="127.0.0.1" />
              </label>
              <label class="text-sm">
                <span class="label">Gateway ingress port</span>
                <input bind:value={edits[server.name].ingress_port} type="number" class="input font-mono" placeholder="8880" />
              </label>
              <p class="sm:col-span-2 hint mt-0">
                A new gateway target applies to hostnames as their apps are next deployed.
              </p>
              <div class="sm:col-span-2 flex flex-wrap justify-between gap-2">
                <Button
                  type="button"
                  variant="ghost"
                  class="text-destructive hover:text-destructive hover:bg-destructive/10"
                  onclick={() => deleteServer(server.name)}
                >
                  <Trash2 /> Remove node
                </Button>
                <div class="flex gap-2">
                  <Button type="button" variant="outline" onclick={() => (panel[server.name] = null)}>Cancel</Button>
                  <Button type="submit" disabled={busy[server.name]}>Save changes</Button>
                </div>
              </div>
            </form>
          {:else if panel[server.name] === "ingress" && ingress[server.name]}
            <form
              class="mt-5 rounded-lg bg-plate/70 p-5 sm:p-6 space-y-4"
              onsubmit={(e) => {
                e.preventDefault();
                installIngress(server.name);
              }}
            >
              <p class="text-sm text-muted-foreground max-w-2xl">
                Installs or replaces the Traefik container on {server.name} that routes requests
                to app containers by hostname, and the filter it reads containers through instead
                of Docker's own socket. Apps keep running, but their hostnames stop answering for
                about a second while it restarts.
              </p>
              <div class="grid sm:grid-cols-2 gap-4">
                <label class="text-sm">
                  <span class="label">Port on the node</span>
                  <input bind:value={ingress[server.name].port} type="number" required min="1" max="65535" class="input font-mono" />
                </label>
                <label class="text-sm">
                  <span class="label">Bind address</span>
                  <input bind:value={ingress[server.name].bind} class="input font-mono" placeholder="All interfaces" />
                  <span class="hint block">Use 127.0.0.1 when the gateway reaches the node through an SSH tunnel.</span>
                </label>
              </div>
              <div class="flex justify-end gap-2">
                <Button type="button" variant="outline" onclick={() => (panel[server.name] = null)}>Cancel</Button>
                <Button type="submit" disabled={busy[server.name]}>
                  {busy[server.name] ? "Installing…" : "Install ingress"}
                </Button>
              </div>
            </form>
          {:else if panel[server.name] === "prune"}
            <div class="mt-5 rounded-lg bg-plate/70 p-5 sm:p-6 space-y-4">
              <p class="text-sm text-muted-foreground max-w-2xl">
                Removes dangling images: old layers that no tag points to anymore, left behind by
                deploys.
              </p>
              <label class="flex items-start gap-2.5 text-sm">
                <input type="checkbox" bind:checked={pruneAll[server.name]} class="w-4 h-4 mt-0.5 accent-[rgb(var(--danger))]" />
                <span>
                  Also remove every image no container uses
                  <span class="block hint mt-0.5 text-warning">
                    Includes images that aren't Docktrine's. They'll have to be pulled or rebuilt to be used again.
                  </span>
                </span>
              </label>
              <div class="flex justify-end gap-2">
                <Button variant="outline" onclick={() => (panel[server.name] = null)}>Cancel</Button>
                <Button
                  variant={pruneAll[server.name] ? "destructive" : "default"}
                  disabled={busy[server.name]}
                  onclick={() => prune(server.name)}
                >
                  {busy[server.name] ? "Pruning…" : pruneAll[server.name] ? "Prune all unused images" : "Prune dangling images"}
                </Button>
              </div>
            </div>
          {/if}
        </section>
      {/each}
    </div>
  {/if}
</div>
