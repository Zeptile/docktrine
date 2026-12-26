<script lang="ts">
  // #/security: what a container could reach, over every node and app. Looks
  // at them once and keeps the answers for the pages beneath it; a node's
  // checks take seconds, so each shows as it answers.
  import { untrack } from "svelte";
  import { api, ApiError, type AlertRow } from "$lib/api";
  import { can, canEverywhere } from "$lib/session";
  import type { EnvSecurity, Machine } from "$lib/security";
  import Alert from "./ui/Alert.svelte";
  import MachinePage from "./security/Machine.svelte";
  import Overview from "./security/Overview.svelte";

  // tab: "", nodes, apps or gateway; item: under nodes, <node>[/<drawer>]
  let { tab = "", item = "" }: { tab?: string; item?: string } = $props();

  let manages = $derived($can("servers.manage"));
  let slash = $derived(item.indexOf("/"));
  let machine = $derived(tab === "gateway" ? "" : tab === "nodes" && item ? (slash < 0 ? item : item.slice(0, slash)) : undefined);
  let drawer = $derived(slash < 0 ? "" : item.slice(slash + 1));

  let machines = $state.raw<Machine[]>([]);
  let envs = $state.raw<EnvSecurity[]>([]);
  let alerts = $state.raw<AlertRow[]>([]);
  // The lists are in; what's in them may still be on its way
  let listed = $state(false);
  let appsListed = $state(false);
  let reading = $state(0);
  let error = $state("");

  const told = (e: unknown, fallback: string) => (e instanceof ApiError ? e.message : fallback);
  const patch = (name: string, p: Partial<Machine>) => (machines = machines.map((m) => (m.name === name ? { ...m, ...p } : m)));

  async function loadMachines() {
    if (!manages) return;
    const servers = await api.servers.list();
    const mine = servers.filter((s) => $can("servers.manage", { server: s.name }));
    const next = mine.map((server): Machine => ({ ...machines.find((m) => m.name === server.name), name: server.name, server }));
    // Docktrine's own machine is one of the nodes, or has checks apart
    if ($canEverywhere("servers.manage") && !servers.some((s) => s.host.startsWith("unix://"))) next.push(machines.find((m) => !m.name) ?? { name: "" });
    machines = next;
  }

  // Asks one machine now
  const asked = new Set<string>();
  async function look(name: string) {
    if (asked.has(name)) return;
    asked.add(name);
    patch(name, { checks: undefined, checksError: undefined, containers: undefined, containersError: undefined });
    await Promise.all([
      (name ? api.servers.checks(name) : api.servers.gatewayChecks()).then((checks) => patch(name, { checks }), (e) => patch(name, { checksError: told(e, "Docktrine didn't answer") })),
      name ? lookAtContainers(name) : undefined,
    ]);
    asked.delete(name);
  }
  const lookAtContainers = (name: string) =>
    api.servers.containerChecks(name).then((containers) => patch(name, { containers, containersError: undefined }), (e) => patch(name, { containersError: told(e, "Docktrine didn't answer") }));

  let reads = 0;
  async function loadApps() {
    if (!$can("apps.view")) { appsListed = true; return; }
    const read = ++reads;
    const [apps, open] = await Promise.all([api.apps.list(), api.alerts().catch(() => [])]);
    if (read !== reads) return;
    alerts = open;
    envs = apps.filter((a) => a.current_deployment || a.environment.quarantine).map(({ environment: e }): EnvSecurity => ({
      app: e.app, env: e.name,
      nodes: [...new Set(e.replica_list?.length ? e.replica_list.map((r) => r.server) : [e.server])],
      security: e.security, inQuarantine: e.quarantine,
    })).sort((a, b) => `${a.app}/${a.env}`.localeCompare(`${b.app}/${b.env}`));
    appsListed = true;
    // A few at a time: there may be hundreds
    const queue = [...envs];
    reading = queue.length;
    await Promise.all(Array.from({ length: 6 }, async () => {
      for (let e = queue.shift(); e && read === reads; e = queue.shift()) {
        const { app, env, inQuarantine } = e;
        const [view, quarantine] = await Promise.allSettled([api.apps.security(app, env), inQuarantine ? api.apps.quarantine(app, env) : undefined]);
        if (read !== reads) return;
        const got: Partial<EnvSecurity> = {
          view: view.status === "fulfilled" ? view.value : undefined,
          error: view.status === "rejected" ? told(view.reason, "Docktrine didn't answer") : undefined,
          quarantine: quarantine.status === "fulfilled" ? quarantine.value : undefined,
        };
        envs = envs.map((x) => (x.app === app && x.env === env ? { ...x, ...got } : x));
        reading--;
      }
    }));
  }

  // Everything, or the one machine that's open
  async function load() {
    error = "";
    try {
      await loadMachines();
      listed = true;
      if (machine !== undefined) {
        if (machines.some((m) => m.name === machine)) void look(machine);
        return;
      }
      for (const m of machines) void look(m.name);
      await loadApps();
    } catch (e) {
      error = told(e, "Couldn't load it: Docktrine didn't answer");
    }
  }

  // From one machine to the overview, what wasn't asked yet is
  $effect(() => {
    machine;
    untrack(async () => {
      if (!listed) return load();
      if (machine === undefined) {
        for (const m of machines) if (!m.checks && !m.checksError) void look(m.name);
        if (!appsListed) await loadApps().catch((e) => (error = told(e, "Couldn't load the apps: Docktrine didn't answer")));
      } else {
        const m = machines.find((x) => x.name === machine);
        if (m && !m.checks && !m.checksError) void look(m.name);
      }
    });
  });

  // After a change to a machine: what the list says of it, and its checks
  async function changed(name: string) {
    await loadMachines().catch(() => {});
    void look(name);
  }
</script>

{#if machine !== undefined}
  <MachinePage name={machine} item={drawer} m={machines.find((x) => x.name === machine)} {listed} {error}
    mayLook={machine ? $can("servers.manage", { server: machine }) : $canEverywhere("servers.manage")}
    onlook={() => look(machine)} onretry={load} onchange={() => changed(machine)} oncontainers={async () => void (await lookAtContainers(machine))} />
{:else}
  {#if error}<Alert class="mb-6">{error}</Alert>{/if}
  <Overview active={manages ? (tab === "nodes" || tab === "apps" ? tab : "") : "apps"} own={!manages} {machines} {envs} {alerts} {listed} {appsListed} {reading} failed={!!error} onlook={load} />
{/if}
