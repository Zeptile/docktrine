<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type LBSettings, type NPMImportPlan, type NPMImportHost } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { canEverywhere } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import { LoaderCircle, ArrowRight, ArrowLeft, Download } from "lucide-svelte";
  import AppIcon from "./ui/AppIcon.svelte";

  let settings = $state<LBSettings | null>(null);
  let preview = $state<NPMImportPlan | null>(null);
  let previewError = $state<string | null>(null);
  let error = $state<string | null>(null);
  let npmHTTP = $state("127.0.0.1:8080");
  let npmHTTPS = $state("127.0.0.1:8443");
  let busy = $state<string | null>(null);

  let behind = $derived(!!settings?.npm_https);
  let toImport = $derived(preview?.hosts.filter((h) => h.status === "import").length ?? 0);

  let manage = $derived($canEverywhere("routes.manage"));

  onMount(() => {
    if (manage) load();
  });

  async function load() {
    try {
      settings = await api.lb.settings();
      if (settings.npm_http) npmHTTP = settings.npm_http;
      if (settings.npm_https) npmHTTPS = settings.npm_https;
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the settings";
      return;
    }
    try {
      preview = await api.lb.importPreview();
      previewError = null;
    } catch (e) {
      previewError = e instanceof ApiError ? e.message : "Couldn't read NPM";
    }
  }

  async function run(key: string, f: () => Promise<unknown>) {
    busy = key;
    try {
      await f();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "That didn't work", "error");
    } finally {
      busy = null;
    }
  }

  const putBehind = () =>
    run("behind", async () => {
      const ok = await confirmAction({
        title: "Put NPM behind the load balancer?",
        message: `The load balancer takes ports 80 and 443 and sends every hostname it has no route for to NPM at ${npmHTTP} and ${npmHTTPS}. Move NPM to those ports first, or nothing will answer.`,
        confirmLabel: "Start the migration",
      });
      if (!ok) return;
      settings = await api.lb.updateSettings({ npm_http: npmHTTP.trim(), npm_https: npmHTTPS.trim() });
      toast("NPM is behind the load balancer");
      await load();
    });

  const importAll = () =>
    run("import", async () => {
      const plan = await api.lb.import();
      toast(`Imported ${plan.created} proxy host${plan.created === 1 ? "" : "s"}, off until you move them`);
      await load();
    });

  const move = (host: string, to: "lb" | "npm") =>
    run(host, async () => {
      const plan = await api.routes.move(host, to, true);
      if (!plan.changed) {
        toast(`${host} is already there`);
        return;
      }
      const details = [
        plan.with?.length ? `${plan.with.join(", ")} move${plan.with.length === 1 ? "s" : ""} with it, on the same route.` : "",
        plan.certificates?.length ? `Caddy requests a certificate for ${plan.certificates.join(", ")}.` : "",
        plan.warning ? `Note: ${plan.warning}.` : "",
      ].filter(Boolean);
      const ok = await confirmAction({
        title: to === "lb" ? `Move ${host} to the load balancer?` : `Move ${host} back to NPM?`,
        message:
          (to === "lb"
            ? `Visitors to ${host} reach route ${plan.route} on the load balancer from the next connection. `
            : `Connections to ${host} fall through to NPM again. `) + details.join(" "),
        confirmLabel: to === "lb" ? "Move it" : "Move it back",
      });
      if (!ok) return;
      const m = await api.routes.move(host, to);
      toast(m.loaded ? `${host} is on ${to === "lb" ? "the load balancer" : "NPM"}` : `${host} moves once the load balancer answers`);
      await load();
    });

  const cutOver = () =>
    run("router", async () => {
      const ok = await confirmAction({
        title: "Send new deploys to the load balancer?",
        message: "Deploys write their routes on the load balancer instead of NPM's proxy hosts. Hostnames still on NPM stay there until you move them.",
        confirmLabel: "Switch deploys",
      });
      if (!ok) return;
      settings = await api.lb.updateSettings({ router: "lb" });
      toast("New deploys go through the load balancer");
    });

  const statusText: Record<NPMImportHost["status"], string> = {
    app: "Docktrine app",
    import: "to import",
    exists: "has a route",
    flagged: "stays on NPM",
    skipped: "disabled in NPM",
  };

  function movable(h: NPMImportHost) {
    return h.status === "app" || h.status === "exists";
  }
</script>

<header class="mb-8">
  <a href="#/routes" class="text-sm text-link hover:underline">Routes</a>
  <h1 class="page-title mt-1">Migrate from NPM</h1>
  <p class="text-muted-foreground mt-1.5 max-w-3xl">
    The load balancer takes over from Nginx Proxy Manager one hostname at a time. NPM keeps serving every hostname you haven't moved,
    and moving one back is instant.
  </p>
</header>

{#if !manage}
  <Alert>Migrating needs the <code>routes.manage</code> permission, which you don't have.</Alert>
{:else if error}
  <Alert>{error}</Alert>
{:else if !settings}
  <Loading />
{:else}
  <ol class="space-y-10">
    <li>
      <h2 class="section-title mb-2">1. Put NPM behind the load balancer</h2>
      {#if behind}
        <p class="text-sm" data-testid="behind">NPM is behind the load balancer at <span class="font-mono">{settings.npm_http}</span> and <span class="font-mono">{settings.npm_https}</span>.</p>
      {:else}
        <p class="text-sm text-muted-foreground mb-3 max-w-3xl">
          Move NPM's ports to 8080 and 8443 on the gateway first. Then the load balancer takes 80 and 443, and passes every hostname it has no
          route for to NPM, still encrypted.
        </p>
        <form class="flex flex-wrap items-end gap-3" onsubmit={(e) => { e.preventDefault(); putBehind(); }}>
          <div>
            <label class="label" for="npm-http">NPM's HTTP</label>
            <input id="npm-http" bind:value={npmHTTP} class="input font-mono w-48" />
          </div>
          <div>
            <label class="label" for="npm-https">NPM's HTTPS</label>
            <input id="npm-https" bind:value={npmHTTPS} class="input font-mono w-48" />
          </div>
          <Button type="submit" disabled={busy === "behind"}>{#if busy === "behind"}<LoaderCircle class="animate-spin" />{/if} Start the migration</Button>
        </form>
      {/if}
    </li>

    <li>
      <h2 class="section-title mb-2">2. Import NPM's proxy hosts</h2>
      <p class="text-sm text-muted-foreground mb-3 max-w-3xl">
        Proxy hosts that aren't Docktrine apps become imported routes, switched off. Hosts with advanced nginx configuration, custom
        locations, access lists, HTTPS upstreams or a container's name as the destination can't be translated and stay on NPM. Certificates aren't copied: Caddy gets new ones
        as each hostname moves.
      </p>
      {#if previewError}
        <Alert>{previewError}</Alert>
      {:else if !preview}
        <Loading />
      {:else}
        {#if toImport > 0}
          <Button class="mb-4" onclick={importAll} disabled={busy === "import"}>
            {#if busy === "import"}<LoaderCircle class="animate-spin" />{:else}<Download />{/if} Import {toImport} proxy host{toImport === 1 ? "" : "s"}
          </Button>
        {/if}
        <h2 class="section-title mb-2 mt-6">3. Move hostnames, a few at a time</h2>
        <p class="text-sm text-muted-foreground mb-3 max-w-3xl">
          Move one, check it in a browser, then the next. Let's Encrypt limits how many certificates you can get a week, so don't move
          everything at once.
        </p>
        <div class="riveted overflow-x-auto relative">
          <table class="w-full text-sm" data-testid="hosts">
            <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
              <tr class="border-b">
                <th class="font-medium px-4 py-2.5">Hostname</th>
                <th class="font-medium px-3 py-2.5">NPM forwards to</th>
                <th class="font-medium px-3 py-2.5">Import</th>
                <th class="font-medium px-3 py-2.5">Served by</th>
                <th class="px-3 py-2.5"><span class="sr-only">Move</span></th>
              </tr>
            </thead>
            <tbody>
              {#each preview.hosts as h (h.npm_id)}
                {#each h.hostnames as host, i}
                  {@const onLB = h.on_lb.includes(host)}
                  <tr class="align-top {i === h.hostnames.length - 1 ? 'border-b last:border-0' : ''}">
                    <td class="px-4 py-2.5 font-mono text-[13px]">{host}</td>
                    <td class="px-3 py-2.5 font-mono text-[13px]">{i === 0 ? h.forward : ""}</td>
                    <td class="px-3 py-2.5 text-[13px]">
                      {#if i === 0}
                        {#if h.status === "app"}app <a class="text-link hover:underline" href="#/apps/{encodeURIComponent(h.app ?? '')}/{encodeURIComponent(h.env ?? '')}"><AppIcon app="{h.app}/{h.env}" class="inline size-3.5 -mt-0.5 mr-1" />{h.app}/{h.env}</a>
                        {:else if h.status === "exists"}route {h.route}
                        {:else}{statusText[h.status]}{/if}
                        {#each h.flags ?? [] as f}<span class="block text-warning">{f}</span>{/each}
                        {#each h.notes ?? [] as n}<span class="block text-muted-foreground">{n}</span>{/each}
                      {/if}
                    </td>
                    <td class="px-3 py-2.5 text-[13px] whitespace-nowrap">
                      {#if onLB}<span class="text-success">load balancer</span>{:else}NPM{/if}
                    </td>
                    <td class="px-3 py-2">
                      {#if behind && movable(h)}
                        <div class="flex justify-end">
                          {#if onLB}
                            <Button size="sm" variant="outline" onclick={() => move(host, "npm")} disabled={busy === host}><ArrowLeft /> Back to NPM</Button>
                          {:else}
                            <Button size="sm" onclick={() => move(host, "lb")} disabled={busy === host}>Move <ArrowRight /></Button>
                          {/if}
                        </div>
                      {/if}
                    </td>
                  </tr>
                {/each}
              {:else}
                <tr><td colspan="5" class="px-4 py-3 text-muted-foreground">NPM has no proxy hosts.</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </li>

    <li>
      <h2 class="section-title mb-2">4. Send new deploys to the load balancer</h2>
      {#if settings.router === "lb"}
        <p class="text-sm" data-testid="router">New deploys write their routes on the load balancer.</p>
      {:else}
        <p class="text-sm text-muted-foreground mb-3 max-w-3xl">
          Once your apps' hostnames work on the load balancer, deploys can write their routes there instead of NPM's proxy hosts.
        </p>
        <Button variant="outline" onclick={cutOver} disabled={!behind || busy === "router"}>Send new deploys to the load balancer</Button>
      {/if}
    </li>
  </ol>
{/if}
