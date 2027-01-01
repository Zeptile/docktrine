<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import { api, ApiError, type NodeJoin } from "$lib/api";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { Copy, Check, ChevronRight, SquareTerminal, TriangleAlert } from "lucide-svelte";

  interface Props {
    // A node joined; the list should reload
    onjoined: (name: string) => void;
    onclose: () => void;
    // Switch to adding a server by its Docker host
    onmanual: () => void;
  }
  let { onjoined, onclose, onmanual }: Props = $props();

  let name = $state("");
  let ingressPort = $state(8880);
  let address = $state("");
  // Where the node reaches Docktrine: DOCKTRINE_URL, else this page's address
  let baseUrl = $state(window.location.origin);
  // DOCKTRINE_URL, when the server has one
  let publicUrl = $state("");
  let suggestions = $state<string[]>([]);
  let inContainer = $state(true);

  onMount(async () => {
    try {
      const d = await api.joins.defaults();
      if (d.public_url) {
        baseUrl = d.public_url;
        publicUrl = d.public_url;
      }
      suggestions = d.suggestions ?? [];
      inContainer = d.in_container;
    } catch {
      // Keep this page's address
    }
  });

  // Only this machine can open localhost; a node never could
  function isLoopback(u: string): boolean {
    try {
      const host = new URL(u).hostname.replace(/^\[|\]$/g, "");
      return host === "localhost" || host.endsWith(".localhost") || /^127\./.test(host) || host === "::1";
    } catch {
      return false;
    }
  }
  const loopback = $derived(isLoopback(baseUrl.trim()));
  let creating = $state(false);
  let error = $state<string | null>(null);

  let join = $state<NodeJoin | null>(null);
  let command = $state("");
  let copied = $state(false);
  let timer: ReturnType<typeof setInterval> | undefined;

  async function create(e: SubmitEvent) {
    e.preventDefault();
    creating = true;
    error = null;
    try {
      const created = await api.joins.create({
        name: name.trim() || undefined,
        ingress_port: Number(ingressPort) || undefined,
        address: address.trim() || undefined,
        base_url: baseUrl.trim().replace(/\/+$/, ""),
      });
      join = created;
      command = created.command ?? "";
      timer = setInterval(poll, 2000);
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't create the install command";
    } finally {
      creating = false;
    }
  }

  async function poll() {
    if (!join) return;
    try {
      const next = await api.joins.get(join.id);
      const wasJoined = join.status === "joined";
      join = next;
      if (next.status === "joined" && !wasJoined) {
        clearInterval(timer);
        onjoined(next.server_name);
      }
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) {
        // Revoked elsewhere
        clearInterval(timer);
        error = "This command was revoked.";
        join = null;
      }
    }
  }

  onDestroy(() => clearInterval(timer));

  async function copy() {
    try {
      await navigator.clipboard.writeText(command);
      copied = true;
      setTimeout(() => (copied = false), 2000);
    } catch {
      // Clipboard blocked; the command stays selectable
    }
  }

  async function revoke() {
    if (!join) return;
    try {
      await api.joins.revoke(join.id);
      onclose();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't revoke the command";
    }
  }

  const minutesLeft = $derived(
    join ? Math.max(0, Math.round((new Date(join.expires_at).getTime() - Date.now()) / 60000)) : 0
  );
</script>

<div class="rounded-lg bg-plate/70 p-6 space-y-5">
  {#if error}
    <Alert>{error}</Alert>
  {/if}

  {#if !join}
    <form onsubmit={create} class="space-y-5">
      <div>
        <h2 class="text-lg font-semibold">Add a node</h2>
        <p class="text-sm text-muted-foreground mt-1 max-w-2xl">
          You get one command to run on the new machine. It installs Docker if needed, lets
          Docktrine sign in over SSH and starts the ingress. The node then shows up here, ready
          for deploys. NixOS needs <a class="underline" href="https://github.com/Zeptile/docktrine/blob/main/deploy/README.md#nixos" target="_blank" rel="noreferrer">Docktrine's module</a> first.
        </p>
      </div>

      <div class="grid sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)] gap-4">
        <div>
          <label for="join-name" class="label">Name <span class="text-muted-foreground font-normal">(optional)</span></label>
          <input id="join-name" bind:value={name} class="input" placeholder="The machine's hostname" autocomplete="off" />
          <p class="hint">What docktrine.yaml calls it in <code>node:</code></p>
        </div>
        <div>
          <label for="join-port" class="label">Ingress port</label>
          <input id="join-port" bind:value={ingressPort} type="number" min="1" max="65535" required class="input font-mono" />
          <p class="hint">Where the gateway sends the node's app traffic</p>
        </div>
      </div>

      <div>
        <label for="join-url" class="label">Docktrine address the node uses</label>
        <input id="join-url" bind:value={baseUrl} required class="input font-mono" autocomplete="off" spellcheck="false" />
        {#if loopback}
          <div class="mt-2 flex items-start gap-2 text-sm text-warning">
            <TriangleAlert class="size-4 mt-0.5 shrink-0" />
            <div>
              Other machines can't reach {new URL(baseUrl.trim()).hostname}. Use an address the node can open{suggestions.length ? ", such as one of this machine's:" : "."}
              {#if suggestions.length}
                <span class="flex flex-wrap gap-1.5 mt-1.5">
                  {#each suggestions as s (s)}
                    <button type="button" class="font-mono text-[12.5px] px-2 h-7 rounded-md border border-input bg-card text-foreground hover:bg-muted" onclick={() => (baseUrl = s)}>{s}</button>
                  {/each}
                </span>
              {/if}
              <span class="block hint mt-1.5">
                To set it once for every command, set <code>DOCKTRINE_URL</code>{inContainer ? " in Docktrine's .env" : ""}, e.g. <code>https://docktrine.example.com</code>.
              </span>
            </div>
          </div>
        {:else}
          <p class="hint">
            {#if publicUrl && baseUrl.trim() === publicUrl}From <code>DOCKTRINE_URL</code>.
            {:else if !publicUrl && baseUrl.trim() === window.location.origin}This page's address. Set <code>DOCKTRINE_URL</code> on the Docktrine server to fill it in for everyone.{/if}
            The node downloads the installer from here.
          </p>
        {/if}
      </div>

      <details class="group">
        <summary class="cursor-pointer select-none text-sm text-muted-foreground hover:text-foreground inline-flex items-center gap-1 list-none">
          <ChevronRight class="size-4 transition-transform group-open:rotate-90" /> Advanced
        </summary>
        <div class="mt-3 max-w-md">
          <label for="join-address" class="label">Address the gateway connects to</label>
          <input id="join-address" bind:value={address} class="input font-mono" placeholder="Found automatically" autocomplete="off" />
          <p class="hint">
            Docktrine tries the address the node calls from, then the node's own addresses. Set one
            if the gateway reaches the node some other way, like a VPN address.
          </p>
        </div>
      </details>

      <div class="flex flex-wrap items-center justify-between gap-3">
        <button type="button" class="text-sm text-muted-foreground hover:text-foreground underline underline-offset-2" onclick={onmanual}>
          Docker and SSH already set up? Add it by its Docker host
        </button>
        <div class="flex gap-2">
          <Button type="button" variant="outline" onclick={onclose}>Cancel</Button>
          <Button type="submit" disabled={creating}>
            <SquareTerminal /> {creating ? "Creating…" : "Get install command"}
          </Button>
        </div>
      </div>
    </form>
  {:else}
    <div>
      <h2 class="text-lg font-semibold">
        {#if join.status === "joined"}{join.server_name} joined{:else}Run this on the new machine{/if}
      </h2>
      {#if join.status !== "joined"}
        <p class="text-sm text-muted-foreground mt-1 max-w-2xl">
          In a terminal on the machine, as a user that can <code>sudo</code> (as root, leave out
          <code>sudo</code>). It works on Ubuntu, Debian, Fedora, CentOS, RHEL and Raspberry Pi OS,
          on NixOS once <a class="underline" href="https://github.com/Zeptile/docktrine/blob/main/deploy/README.md#nixos" target="_blank" rel="noreferrer">Docktrine's module</a> is on,
          and can be run again if something needs fixing.
        </p>
      {/if}
    </div>

    {#if join.status !== "joined"}
      <div class="flex flex-wrap gap-2">
        <input
          readonly
          value={command}
          aria-label="Install command"
          class="input h-10 font-mono text-[12.5px] flex-1 min-w-64"
          onfocus={(e) => e.currentTarget.select()}
        />
        <Button class="h-10" onclick={copy}>
          {#if copied}<Check /> Copied{:else}<Copy /> Copy{/if}
        </Button>
      </div>
    {/if}

    <div class="flex items-start gap-3 text-sm" role="status" aria-live="polite">
      {#if join.status === "waiting"}
        <span class="light light-deploying mt-1.5"></span>
        <p>
          Waiting for the machine to run it…
          <span class="block hint mt-0.5">
            The command works once, for the next {minutesLeft} minute{minutesLeft === 1 ? "" : "s"}, and isn't shown again.
          </span>
        </p>
      {:else if join.status === "joining"}
        <span class="light light-deploying mt-1.5"></span>
        <p>The machine is set up. Docktrine is connecting to it and starting its ingress…</p>
      {:else if join.status === "failed"}
        <span class="light light-failed mt-1.5"></span>
        <p>
          <span class="text-destructive">The last attempt failed:</span> {join.error}
          <span class="block hint mt-0.5">Fix that, then run the same command again.</span>
        </p>
      {:else}
        <span class="light light-live mt-1.5"></span>
        <p>
          <span class="font-medium">{join.server_name}</span> is ready. Deploy to it with
          <code>node: {join.server_name}</code> in docktrine.yaml, or launch an app on it.
        </p>
      {/if}
    </div>

    <div class="flex justify-end gap-2">
      {#if join.status === "joined"}
        <Button onclick={onclose}>Done</Button>
      {:else}
        <Button variant="ghost" class="text-destructive hover:text-destructive hover:bg-destructive/10" onclick={revoke}>
          Revoke command
        </Button>
        <Button variant="outline" onclick={onclose}>Close</Button>
      {/if}
    </div>
  {/if}
</div>
