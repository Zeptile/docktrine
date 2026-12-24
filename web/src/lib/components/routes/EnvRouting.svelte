<script lang="ts">
  // An environment's routes as on the Routes page: visitors, gateway, the
  // firewall its docktrine.yaml (or the default) sets, the route, the
  // replicas. Several routes share one drawing. Shown only when its routes
  // can be read.
  import { onMount } from "svelte";
  import { api, type EnvironmentDetail, type LBRoute, type RoutesState } from "$lib/api";
  import EnvDiagram from "./EnvDiagram.svelte";
  import RouteDiagram from "./RouteDiagram.svelte";
  import { tlsLabel } from "./util";
  import { diagramWaf, inspectable } from "../firewall/util";
  import { stoppedLastDay } from "../firewall/stopped";

  let { app, env, firewall }: { app: string; env: string; firewall?: EnvironmentDetail["firewall"] } = $props();

  let routes = $state<LBRoute[]>([]);
  let live = $state<RoutesState | null>(null);
  let stateError = $state<string | null>(null);
  let stopped = $state<number | null>(null);

  async function poll() {
    try {
      live = await api.routes.state();
      stateError = live.error ?? null;
    } catch (e) {
      stateError = e instanceof Error ? e.message : "unreachable";
    }
  }

  onMount(() => {
    api.routes.list().then((l) => (routes = l.filter((r) => r.source === "generated" && r.app === app && r.env === env))).catch(() => (routes = []));
    poll();
    const t = setInterval(() => !document.hidden && poll(), 5_000);
    return () => clearInterval(t);
  });

  $effect(() => {
    if (firewall) stoppedLastDay(firewall.route_id, firewall.firewall.mode ?? "off").then((n) => (stopped = n));
  });

  function waf(r: LBRoute) {
    if (!firewall || firewall.route_id !== r.id || !inspectable(r)) return undefined;
    const fw = firewall.firewall;
    return diagramWaf(r, { ...fw, mode: fw.mode ?? "off", paranoia: fw.paranoia ?? 1 }, stopped,
      firewall.from === "docktrine.yaml" ? "Set in docktrine.yaml (http.firewall), applied on each deploy" : "docktrine.yaml sets none, so it follows the load balancer's default");
  }
</script>

{#if routes.length > 1}
  <EnvDiagram {routes} {live} {stateError} wafOf={waf} serviceName="{env}.{app}.internal" />
{:else}
  {#each routes as r (r.id)}
    <RouteDiagram route={r} live={live?.routes.find((s) => s.id === r.id)} {stateError} tlsText={tlsLabel(r)} waf={waf(r)} href="#/routes/{r.id}" />
  {/each}
{/if}
