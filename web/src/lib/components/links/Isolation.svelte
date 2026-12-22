<script lang="ts">
  // Each node's isolation: whether its apps reach each other only by
  // declared links, a report of who talks to whom outside them, and the
  // switch. Both take servers.manage on the node.
  import { onMount } from "svelte";
  import { api, ApiError, type IsolationReport, type IsolationTalk, type Server } from "$lib/api";
  import { can } from "$lib/session";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Loading from "../ui/Loading.svelte";
  import { ref, serviceName } from "./util";

  const SECONDS = 10;

  let nodes = $state<Server[] | null>(null);
  let error = $state<string | null>(null);
  // What's running, by node: "sampling" or "switching"
  let busy = $state<Record<string, string>>({});
  // The open report, one node at a time
  let report = $state<IsolationReport | null>(null);
  let reportError = $state<{ node: string; message: string } | null>(null);

  onMount(() => {
    load();
  });

  async function load() {
    try {
      nodes = await api.servers.list();
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the nodes";
    }
  }

  const manage = (node: string) => $can("servers.manage", { server: node });
  let anyManage = $derived((nodes ?? []).some((n) => manage(n.name)));
  let readOnly = $derived((nodes ?? []).filter((n) => !manage(n.name)).length);

  async function sample(node: string) {
    busy[node] = "sampling";
    reportError = null;
    report = null;
    try {
      report = await api.servers.isolation(node, SECONDS);
    } catch (e) {
      reportError = { node, message: e instanceof ApiError ? e.message : "Couldn't make the report" };
    } finally {
      delete busy[node];
    }
  }

  async function toggle(n: Server) {
    const on = !n.isolated;
    const seen = report?.node === n.name ? report : null;
    const ok = await confirmAction({
      title: on ? `Isolate ${n.name}?` : `Turn isolation off on ${n.name}?`,
      message: on
        ? `Its apps leave the network they all share, with no restart, and reach other apps only by the links they declare. ${
            seen
              ? seen.talks.length
                ? `The report found ${seen.talks.length} connection${seen.talks.length === 1 ? "" : "s"} outside declared links: they're cut off.`
                : "The report found nothing that would break."
              : "Run the report first to see what would break."
          }`
        : `Its apps join the shared network again and can reach each other without declaring it. Declared links keep their rules.`,
      confirmLabel: on ? "Isolate" : "Turn off",
      danger: on,
    });
    if (!ok) return;
    busy[n.name] = "switching";
    try {
      const r = await api.servers.setIsolation(n.name, on);
      toast(`${n.name}: isolation ${r.isolated ? "on" : "off"}${r.moved.length ? `, ${r.moved.length} container${r.moved.length === 1 ? "" : "s"} moved` : ""}`);
      if (r.redeploy.length) toast(`Deploy again to isolate them too: ${r.redeploy.map(ref).join(", ")}`, "error");
      for (const w of r.warnings) toast(w, "error");
      if (report?.node === n.name) report = null;
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't switch it", "error");
    } finally {
      delete busy[n.name];
      load();
    }
  }

  function talkNote(t: IsolationTalk) {
    switch (t.link) {
      case "allowed":
        return `declared: connect by ${serviceName(t.provider)} to keep it`;
      case "pending":
        return "declared, pending";
      case "revoked":
        return "declared, revoked";
    }
    return "not declared";
  }
  const envHref = (r: { app: string; environment: string }) => `#/apps/${encodeURIComponent(r.app)}/${encodeURIComponent(r.environment)}`;
</script>

<section class="mt-10" aria-labelledby="isolation">
  <div class="mb-3">
    <h2 id="isolation" class="section-title">Isolation</h2>
    <p class="text-[13px] text-muted-foreground mt-1 max-w-3xl">
      On an isolated node, apps reach each other only by the links they declare, not over the network they all share. New nodes start isolated;
      nodes from before stay open until switched. The report samples {SECONDS} s of traffic and suggests the docktrine.yaml lines to add first.
    </p>
  </div>
  {#if error}
    <p class="text-sm text-destructive">Couldn't load the nodes: {error}</p>
  {:else if !nodes}
    <Loading label="Loading the nodes" />
  {:else if nodes.length === 0}
    <div class="riveted px-6 sm:px-8 py-5 text-sm text-muted-foreground" data-testid="isolation-empty">No nodes yet. <a href="#/nodes" class="text-link hover:underline">Add one</a></div>
  {:else}
    <div class="riveted relative overflow-x-auto">
      <table class="w-full text-sm" data-testid="isolation">
        <thead>
          <tr class="text-left text-[12px] uppercase tracking-[0.1em] text-muted-foreground">
            <th class="px-4 py-2.5 font-medium">Node</th>
            <th class="px-4 py-2.5 font-medium">Isolation</th>
            {#if anyManage}<th class="px-4 py-2.5 font-medium"><span class="sr-only">Actions</span></th>{/if}
          </tr>
        </thead>
        <tbody>
          {#each nodes as n (n.name)}
            {@const b = busy[n.name]}
            <tr class="border-t align-top" data-node={n.name}>
              <td class="px-4 py-3 font-medium whitespace-nowrap">{n.name}</td>
              <td class="px-4 py-3" data-testid="isolation-state">
                <span class="inline-flex items-center gap-2">
                  <span class="light {n.isolated ? 'light-live' : 'light-off'}"></span>
                  {n.isolated ? "on" : "off"}
                </span>
                <span class="block text-[12px] text-muted-foreground">{n.isolated ? "declared links only" : "apps share a network"}</span>
              </td>
              {#if anyManage}
                <td class="px-4 py-2.5">
                  {#if manage(n.name)}
                    <div class="flex flex-wrap justify-end gap-1.5">
                      <Button size="sm" variant="outline" disabled={!!b} onclick={() => sample(n.name)}>
                        {b === "sampling" ? `Sampling ${SECONDS} s…` : "Report"}
                      </Button>
                      <Button size="sm" variant={n.isolated ? "ghost" : "secondary"} disabled={!!b} onclick={() => toggle(n)}>
                        {b === "switching" ? "Switching…" : n.isolated ? "Turn off" : "Turn on"}
                      </Button>
                    </div>
                  {/if}
                </td>
              {/if}
            </tr>
            {#if reportError?.node === n.name}
              <tr><td colspan="3" class="px-4 pb-3 text-sm text-destructive">Couldn't make the report: {reportError.message}</td></tr>
            {/if}
            {#if report?.node === n.name}
              {@const r = report}
              <tr>
                <td colspan="3" class="px-4 pb-4" data-testid="isolation-report">
                  <div class="rounded-md bg-plate px-4 py-3.5 text-[13px] space-y-3">
                    <div class="flex flex-wrap items-baseline justify-between gap-2">
                      <p class="font-medium">
                        {#if r.seconds === 0}
                          Connections couldn't be sampled
                        {:else if r.talks.length === 0}
                          No app talked to another outside declared links in {r.seconds} s
                        {:else}
                          {r.talks.length} connection{r.talks.length === 1 ? "" : "s"} outside declared links in {r.seconds} s
                        {/if}
                      </p>
                      <button class="text-muted-foreground hover:text-foreground" onclick={() => (report = null)}>Close</button>
                    </div>
                    {#if r.talks.length}
                      <div class="relative overflow-x-auto">
                        <table class="w-full">
                          <thead class="text-muted-foreground text-left">
                            <tr>
                              <th class="font-normal py-1 pr-4">From</th>
                              <th class="font-normal py-1 pr-4">To</th>
                              <th class="font-normal py-1 pr-4">Port</th>
                              <th class="font-normal py-1 pr-4">Over</th>
                              <th class="font-normal py-1">Link</th>
                            </tr>
                          </thead>
                          <tbody>
                            {#each r.talks as t}
                              <tr class="border-t border-border/60">
                                <td class="py-1.5 pr-4"><a href={envHref(t.consumer)} class="hover:underline">{ref(t.consumer)}</a></td>
                                <td class="py-1.5 pr-4"><a href={envHref(t.provider)} class="hover:underline">{ref(t.provider)}</a>{#if t.service}{" "}<span class="text-muted-foreground">({t.service})</span>{/if}</td>
                                <td class="py-1.5 pr-4 font-mono">{t.port}/{t.protocol}</td>
                                <td class="py-1.5 pr-4">{t.via === "route" ? `route ${t.route ?? ""}` : "shared network"}</td>
                                <td class="py-1.5 {t.link === 'allowed' ? 'text-muted-foreground' : 'text-warning'}">{talkNote(t)}</td>
                              </tr>
                            {/each}
                          </tbody>
                        </table>
                      </div>
                    {/if}
                    {#if r.manifest.length}
                      <div>
                        <p class="text-muted-foreground mb-1.5">Add these to each docktrine.yaml, then deploy:</p>
                        <div class="grid gap-2 sm:grid-cols-2">
                          {#each r.manifest as m}
                            <div class="min-w-0">
                              <p class="font-medium">{ref(m.environment)}</p>
                              <pre class="mt-1 font-mono text-[12.5px] bg-card border rounded-md px-3 py-2 overflow-x-auto">{m.yaml}</pre>
                            </div>
                          {/each}
                        </div>
                      </div>
                    {/if}
                    {#if r.redeploy.length}
                      <p data-testid="isolation-redeploy">
                        <span class="text-warning">Deploy again {r.isolated ? "to isolate them" : "before turning it on"}:</span>
                        {#each r.redeploy as e, i}{i ? ", " : " "}<a href={envHref(e)} class="text-link hover:underline">{ref(e)}</a>{/each}
                        <span class="text-muted-foreground">. Deployed before networks per environment, they stay on the shared network until then.</span>
                      </p>
                    {/if}
                    {#if r.shared.length}
                      <p>Still on the shared network: <span class="font-mono">{r.shared.join(", ")}</span></p>
                    {/if}
                    {#each r.warnings as w}<p class="text-warning">{w}</p>{/each}
                  </div>
                </td>
              </tr>
            {/if}
          {/each}
        </tbody>
      </table>
    </div>
    {#if readOnly}
      <p class="mt-3 text-[13px] text-muted-foreground" data-testid="isolation-readonly">
        The report and the switch take the right to manage a node{readOnly === nodes.length ? "; you have it on none" : `; you don't have it on ${readOnly} of these`}.
      </p>
    {/if}
  {/if}
</section>
