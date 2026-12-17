<script lang="ts">
  // A route's load balancing, edited on its own: replicas and nodes plus
  // the balancing API for an app's HTTP route (docktrine.yaml stays the
  // source of truth: the next deploy goes back to it), backends' weights and
  // the policy for a custom one. Both show a dry run before saving.
  import { api, ApiError, type LBRoute, type BalancingPlan, type RoutePlan, type EnvironmentDetail, type Deployment } from "$lib/api";
  import { toast } from "$lib/toast";
  import { can, me } from "$lib/session";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Loading from "../ui/Loading.svelte";
  import ReplicasPanel from "../ReplicasPanel.svelte";
  import { LoaderCircle, Copy, RotateCcw } from "lucide-svelte";
  import { balanceLabel, balanceHelp, policy, lines, backupProblem } from "./util";

  let { route, manage, refused = false, onchange }: { route: LBRoute; manage: boolean; refused?: boolean; onchange: () => void } = $props();

  let app = $derived(route.source === "generated" && !!route.app);
  let appHTTP = $derived(app && route.kind === "http");
  let custom = $derived(route.source === "custom" || route.source === "imported");

  // ---- An app's route ----
  let env = $state<EnvironmentDetail | null>(null);
  let bal = $state<BalancingPlan | null>(null);
  let loadError = $state<string | null>(null);
  type AppForm = {
    balance: string; sticky: string; maxRequests: string; drain: string;
    retryDuration: string; retryMethods: string;
    interval: string; timeout: string; fall: string; rise: string; status: string;
  };
  let af = $state<AppForm | null>(null);
  let res = $derived({ app: route.app ?? "", env: route.env ?? "", server: env?.environment.server });
  // With routes.view one sees every app's route, not every app. Which node
  // it's on isn't known yet, so a grant on any node is worth asking
  let seesApp = $derived($can("apps.view", res) || !!$me?.access.grants.some((g) => g.scope.kind === "server" && g.permissions.includes("apps.view")));
  let canDeploy = $derived($can("apps.deploy", res));
  let scaling = $state(false);

  async function loadApp() {
    loadError = null;
    try {
      const [e, b] = await Promise.all([api.apps.get(route.app!, route.env!), appHTTP ? api.routes.balancing(route.id) : Promise.resolve(null)]);
      env = e;
      bal = b;
      if (b) resetApp(b);
    } catch (e) {
      loadError = e instanceof ApiError ? e.message : "Couldn't load the app's balancing";
    }
  }

  function resetApp(b: BalancingPlan) {
    const s = b.settings;
    af = {
      balance: s.balance, sticky: s.sticky, maxRequests: s.max_requests ? String(s.max_requests) : "", drain: s.drain,
      retryDuration: s.retries.duration ?? "", retryMethods: (s.retries.methods ?? []).join(", "),
      interval: s.health.interval ?? "", timeout: s.health.timeout ?? "", fall: String(s.health.fall ?? ""), rise: String(s.health.rise ?? ""), status: s.health.status ?? "",
    };
    appPlan = null;
  }

  function appPatch(f: AppForm) {
    return {
      balance: f.balance,
      sticky: f.sticky,
      max_requests: Number(f.maxRequests) || 0,
      drain: f.drain.trim(),
      retries: { duration: f.retryDuration.trim(), methods: lines(f.retryMethods).map((m) => m.toUpperCase()) },
      health: { interval: f.interval.trim(), timeout: f.timeout.trim(), fall: Number(f.fall) || 0, rise: Number(f.rise) || 0, status: f.status.trim() },
    };
  }

  let appPlan = $state<BalancingPlan | null>(null);
  let appSaving = $state(false);
  let appError = $state<string | null>(null);

  // Always a dry run first; "Apply now" then saves what it checked
  async function submitApp(patch?: Record<string, unknown>) {
    if (!af) return;
    appSaving = true;
    appError = null;
    try {
      const body = patch ?? appPatch(af);
      appPlan = await api.routes.setBalancing(route.id, body, true);
      appPlanBody = body;
    } catch (e) {
      appPlan = null;
      appError = e instanceof ApiError ? e.message : "Couldn't change the balancing";
    } finally {
      appSaving = false;
    }
  }
  // What the dry run checked, saved as it is
  let appPlanBody = $state<Record<string, unknown> | null>(null);
  async function confirmApp() {
    if (!appPlanBody) return;
    appSaving = true;
    appError = null;
    try {
      const p = await api.routes.setBalancing(route.id, appPlanBody, false);
      toast(p.action === "none" ? "Nothing changed" : p.loaded ? `Balancing for ${route.app}/${route.env} applies now` : "Balancing saved; the load balancer will load it when it can");
      bal = p;
      resetApp(p);
      onchange();
    } catch (e) {
      appError = e instanceof ApiError ? e.message : "Couldn't change the balancing";
    } finally {
      appSaving = false;
    }
  }

  // Back to what docktrine.yaml says, checked first like any change
  function resetToFile() {
    submitApp({ balance: null, sticky: null, max_requests: null, drain: null, retries: null, health: null });
  }

  async function copyYAML(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      toast("Copied: paste it into docktrine.yaml to keep it");
    } catch {
      toast("Couldn't copy; select the text instead", "error");
    }
  }

  async function startScale(action: () => Promise<Deployment>, done: string) {
    scaling = true;
    try {
      const dep = await action();
      toast(`${done}: deployment #${dep.id} started`);
      await loadApp();
      onchange();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't start the deployment", "error");
    } finally {
      scaling = false;
    }
  }

  // ---- A custom route ----
  type CustomForm = {
    weights: { address: string; weight: string; backup: boolean }[];
    balance: string; sticky: string; maxRequests: string;
    healthPath: string; healthDial: boolean; healthPort: string;
    interval: string; fall: string; rise: string;
    retryDuration: string;
  };
  let cf = $state<CustomForm | null>(null);
  let customPlan = $state<RoutePlan | null>(null);
  let customSaving = $state(false);
  let customError = $state<string | null>(null);

  function resetCustom() {
    const o = route.options;
    cf = {
      weights: route.backends.map((b) => ({ address: b.address, weight: String(b.weight ?? 1), backup: !!b.backup })),
      balance: o.balance ?? "round_robin", sticky: o.sticky ?? "off", maxRequests: o.max_requests ? String(o.max_requests) : "",
      healthPath: o.health?.path ?? "", healthDial: route.kind === "tcp" && !!o.health, healthPort: o.health?.port ? String(o.health.port) : "",
      interval: o.health?.interval ?? "", fall: o.health?.fall ? String(o.health.fall) : "", rise: o.health?.rise ? String(o.health.rise) : "",
      retryDuration: o.retries?.duration ?? "",
    };
    customPlan = null;
    customError = null;
  }

  function customRoute(f: CustomForm): LBRoute {
    const options: LBRoute["options"] = { ...route.options };
    const health = route.options.health;
    const timing = { interval: f.interval.trim() || undefined, fall: Number(f.fall) || undefined, rise: Number(f.rise) || undefined };
    if (route.kind === "http" && f.healthPath.trim()) options.health = { ...health, ...timing, port: undefined, path: f.healthPath.trim() };
    else if (route.kind === "tcp" && f.healthDial) options.health = { ...health, ...timing, path: undefined, status: undefined, port: Number(f.healthPort) || undefined };
    else delete options.health;
    if (!options.health) delete options.close_if_unhealthy;
    // round_robin stays unset, so a route that asks for nothing renders as before
    options.balance = f.balance === "round_robin" && !route.options.balance ? undefined : (f.balance as LBRoute["options"]["balance"]);
    options.sticky = f.sticky === "off" ? undefined : (f.sticky as "cookie" | "client_ip");
    options.max_requests = route.kind === "http" ? Number(f.maxRequests) || undefined : undefined;
    if (route.kind !== "udp" && f.retryDuration.trim()) options.retries = { ...route.options.retries, duration: f.retryDuration.trim() };
    else if (route.options.retries) {
      const { duration, ...rest } = route.options.retries;
      options.retries = Object.keys(rest).length && route.kind !== "udp" ? rest : undefined;
    }
    return {
      ...route,
      backends: f.weights.map((w) => ({
        address: w.address,
        ...(Number(w.weight) > 1 ? { weight: Number(w.weight) } : {}),
        ...(w.backup ? { backup: true } : {}),
      })),
      options,
    };
  }

  let problem = $derived(custom && cf ? backupProblem(customRoute(cf)) : "");
  const backupsOf = (r: LBRoute) => r.backends.filter((b) => b.backup).map((b) => b.address).join(", ");

  async function submitCustom() {
    if (!cf || problem) return;
    customSaving = true;
    customError = null;
    try {
      const dry = !customPlan;
      const p = await api.routes.save(customRoute(cf), dry);
      if (dry) customPlan = p;
      else {
        toast(p.loaded ? `Route ${route.name}'s balancing is live` : `Saved; the load balancer will load it when it can`);
        customPlan = null;
        onchange();
      }
    } catch (e) {
      customPlan = null;
      customError = e instanceof ApiError ? e.message : "Couldn't save the route";
    } finally {
      customSaving = false;
    }
  }

  $effect(() => {
    // Reload when the route changes under us (after a save)
    route.updated_at;
    if (app) seesApp && loadApp();
    else if (custom) resetCustom();
  });

  const hint = "text-[12.5px] text-muted-foreground mt-1";
</script>

<section class="mt-8" aria-labelledby="balancing-title" data-testid="balancing-section">
  <h2 class="section-title mb-3" id="balancing-title">Load balancing</h2>

  {#if app}
    {#if !seesApp}
      <p class="text-sm text-muted-foreground" data-testid="balancing-hidden">{policy(route) || (route.backends.length > 1 ? "Round robin." : "One backend.")} Its replicas and settings are shown to people who can see {route.app}/{route.env}.</p>
    {:else if loadError}
      <Alert>{loadError}</Alert>
    {:else if !env}
      <Loading />
    {:else}
      {#if !env.environment.is_preview}
        <div class="-mt-8"><ReplicasPanel environment={env.environment} canScale={canDeploy} busy={scaling} onstart={startScale} /></div>
      {/if}

      {#if !appHTTP}
        <p class="text-sm text-muted-foreground mt-4">{policy(route) || "One backend per replica, round robin."} A {route.kind.toUpperCase()} route's balancing comes from <code>docktrine.yaml</code> alone; it changes with a deploy.</p>
      {:else if bal && af}
        <form class="riveted mt-6 px-4 sm:px-6 py-5 space-y-5" onsubmit={(e) => { e.preventDefault(); submitApp(); }} oninput={() => (appPlan = null)} onchange={() => (appPlan = null)} data-testid="app-balancing">
          <Alert kind="warning">
            <span>Changes here apply now, without a deploy. <strong>The next deploy goes back to <code>docktrine.yaml</code></strong>; to keep a change, copy its YAML into the file.</span>
          </Alert>
          {#each bal.notes as n}<p class="text-[13px] text-muted-foreground" data-testid="balancing-note">{n}</p>{/each}

          <fieldset disabled={!canDeploy} class="grid gap-4 sm:grid-cols-2">
            <div class="sm:col-span-2">
              <label class="label" for="b-balance">Policy</label>
              <select id="b-balance" bind:value={af.balance} class="input">
                {#each Object.entries(balanceLabel) as [v, l]}<option value={v}>{l}</option>{/each}
              </select>
              <p class={hint}>{balanceHelp[af.balance]}</p>
            </div>
            <div>
              <label class="label" for="b-sticky">Sticky sessions</label>
              <select id="b-sticky" bind:value={af.sticky} class="input">
                <option value="off">Off</option>
                <option value="cookie">By cookie</option>
                <option value="client_ip">By client address</option>
              </select>
              <p class={hint}>{af.sticky === "cookie" ? "A visitor keeps their replica through a cookie the gateway sets." : af.sticky === "client_ip" ? "Visitors from one address keep their replica." : "Each request picks again."}</p>
            </div>
            <div>
              <label class="label" for="b-max">Requests in flight per replica</label>
              <input id="b-max" type="number" min="0" bind:value={af.maxRequests} class="input font-mono" placeholder="No limit" />
              <p class={hint}>A replica at the limit gets no more until one finishes.</p>
            </div>
            <div class="sm:col-span-2 grid gap-4 grid-cols-2 sm:grid-cols-5" role="group" aria-labelledby="b-health-legend">
              <p id="b-health-legend" class="label col-span-2 sm:col-span-5 mb-0">Health checks</p>
              <div><label class="label text-[12px]" for="b-int">Every</label><input id="b-int" bind:value={af.interval} class="input font-mono" placeholder="2s" /></div>
              <div><label class="label text-[12px]" for="b-to">Timeout</label><input id="b-to" bind:value={af.timeout} class="input font-mono" placeholder="2s" /></div>
              <div><label class="label text-[12px]" for="b-fall">Failures to take out</label><input id="b-fall" type="number" min="1" bind:value={af.fall} class="input font-mono" /></div>
              <div><label class="label text-[12px]" for="b-rise">Successes to bring back</label><input id="b-rise" type="number" min="1" bind:value={af.rise} class="input font-mono" /></div>
              <div><label class="label text-[12px]" for="b-status">Healthy status</label><input id="b-status" bind:value={af.status} class="input font-mono" placeholder="2xx" /></div>
              <p class="{hint} col-span-2 sm:col-span-5 -mt-2">The path is <code>healthcheck:</code> in <code>docktrine.yaml</code>, which only a deploy changes.</p>
            </div>
            <div>
              <label class="label" for="b-retry">Retry for</label>
              <input id="b-retry" bind:value={af.retryDuration} class="input font-mono" placeholder="Off" />
              <p class={hint}>How long a request that failed may be tried on another replica.</p>
            </div>
            <div>
              <label class="label" for="b-methods">Retry these methods</label>
              <input id="b-methods" bind:value={af.retryMethods} class="input font-mono" placeholder="GET, HEAD, OPTIONS" />
              <p class={hint}>Others are only retried when they never reached a replica.</p>
            </div>
            <div>
              <label class="label" for="b-drain">Drain for</label>
              <input id="b-drain" bind:value={af.drain} class="input font-mono" placeholder="30s" />
              <p class={hint}>How long a stopping replica finishes its requests. Applies the next time one stops.</p>
            </div>
          </fieldset>

          {#if appError}<Alert>{appError}</Alert>{/if}
          {#if appPlan}
            <Alert kind="success">
              <div data-testid="balancing-plan" class="min-w-0 space-y-1">
                {#if appPlan.action === "none"}<p>Nothing changes: the route already does this.</p>
                {:else}
                  <p>This changes {appPlan.app}/{appPlan.env}'s route now: {policy(appPlan.before!) || "defaults"} → <strong>{policy(appPlan.route!) || "defaults"}</strong>.</p>
                {/if}
                {#if appPlan.keys.length}<p>Different from <code>docktrine.yaml</code>: {appPlan.keys.join(", ")}.</p>{:else}<p>Same as <code>docktrine.yaml</code>.</p>{/if}
                {#each appPlan.notes as n}<p class="text-muted-foreground">{n}</p>{/each}
              </div>
            </Alert>
          {/if}

          {#if bal.keys.length}
            <div class="space-y-2" data-testid="balancing-yaml">
              <p class="text-sm"><span class="text-warning">Different from <code>docktrine.yaml</code>:</span> {bal.keys.join(", ")}{#if bal.by}, by {bal.by}{/if}. To keep it, put this in the file:</p>
              {#if bal.yaml}
                <div class="relative">
                  <pre class="terminal text-[12px] p-3 pr-12 overflow-x-auto rounded-md">{bal.yaml}</pre>
                  <Button size="icon" variant="ghost" class="absolute top-1.5 right-1.5 h-8 w-8" title="Copy the YAML" aria-label="Copy the YAML" onclick={() => copyYAML(bal!.yaml!)}><Copy /></Button>
                </div>
              {/if}
            </div>
          {/if}

          {#if canDeploy}
            <div class="flex flex-wrap justify-end gap-2">
              {#if bal.keys.length}<Button variant="outline" type="button" onclick={resetToFile} disabled={appSaving}><RotateCcw /> Back to the file</Button>{/if}
              <Button variant="outline" type="button" onclick={() => bal && resetApp(bal)}>Reset</Button>
              {#if appPlan && appPlan.action !== "none"}
                <Button type="button" onclick={confirmApp} disabled={appSaving}>{#if appSaving}<LoaderCircle class="animate-spin" />{/if} Apply now</Button>
              {:else}
                <Button type="submit" disabled={appSaving}>{#if appSaving}<LoaderCircle class="animate-spin" />{/if} Check</Button>
              {/if}
            </div>
          {:else}
            <p class="text-[13px] text-muted-foreground">Changing it needs the deploy permission on {route.app}/{route.env}.</p>
          {/if}
        </form>
      {/if}
    {/if}
  {:else if custom && cf}
    {#if !manage}
      <p class="text-sm text-muted-foreground">{policy(route) || (route.backends.length > 1 ? "Round robin, passive checks off." : "One backend.")}</p>
    {:else}
      <form class="riveted px-4 sm:px-6 py-5 space-y-5" onsubmit={(e) => { e.preventDefault(); submitCustom(); }} oninput={() => (customPlan = null)} onchange={() => (customPlan = null)} data-testid="custom-balancing">
        <div>
          <p class="label">Backends</p>
          <ul class="divide-y border rounded-md">
            {#each cf.weights as w, i}
              <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-3 py-2" data-testid="balancing-backend">
                <span class="font-mono text-[13px] truncate grow basis-40 min-w-0" title={w.address}>{w.address}</span>
                <span class="flex items-center gap-4 shrink-0">
                {#if route.kind !== "udp"}
                  <label class="text-[12px] text-muted-foreground flex items-center gap-2 shrink-0"><input type="checkbox" bind:checked={cf.weights[i].backup} class="accent-[rgb(var(--brass))]" aria-label="{w.address} is a backup" /> Backup</label>
                {/if}
                <label class="text-[12px] text-muted-foreground flex items-center gap-2 shrink-0">Weight
                  <input type="number" min="1" max="100" bind:value={cf.weights[i].weight} class="input h-8 w-20 font-mono" aria-label="Weight of {w.address}" />
                </label>
                </span>
              </li>
            {/each}
          </ul>
          <p class={hint}>A backend with weight 3 gets three times the share of weight 1. Addresses change in Edit. {#if route.kind !== "udp"}A backup is used only when every other backend is down.{:else}UDP has no backups: a dead UDP backend looks like a quiet one.{/if}</p>
          <p class="text-[12.5px] text-warning mt-1" aria-live="polite" data-testid="backups-problem">{problem}</p>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <div class="sm:col-span-2">
            <label class="label" for="c-balance">Policy</label>
            <select id="c-balance" bind:value={cf.balance} class="input">
              {#each Object.entries(balanceLabel) as [v, l]}<option value={v}>{l}</option>{/each}
            </select>
            <p class={hint}>{balanceHelp[cf.balance]}</p>
            {#if cf.balance !== "round_robin" && cf.weights.some((w) => Number(w.weight) > 1)}<p class="text-[12.5px] text-warning mt-1">Weights only count with Round robin: set them back to 1, or keep Round robin.</p>{/if}
          </div>
          <div>
            <label class="label" for="c-sticky">Sticky sessions</label>
            <select id="c-sticky" bind:value={cf.sticky} class="input">
              <option value="off">Off</option>
              {#if route.kind === "http"}<option value="cookie">By cookie</option>{/if}
              <option value="client_ip">By client address</option>
            </select>
          </div>
          {#if route.kind === "http"}
            <div>
              <label class="label" for="c-max">Requests in flight per backend</label>
              <input id="c-max" type="number" min="0" bind:value={cf.maxRequests} class="input font-mono" placeholder="No limit" />
            </div>
          {/if}
          {#if route.kind === "http"}
            <div>
              <label class="label" for="c-health">Health check path</label>
              <input id="c-health" bind:value={cf.healthPath} class="input font-mono" placeholder="None" spellcheck="false" />
            </div>
          {:else if route.kind === "tcp"}
            <div class="flex flex-col justify-end gap-2">
              <label class="flex items-center gap-2 text-sm"><input type="checkbox" bind:checked={cf.healthDial} class="accent-[rgb(var(--brass))]" /> Check each backend by dialing it</label>
              {#if cf.healthDial}
                <input id="c-health-port" type="number" min="1" max="65535" bind:value={cf.healthPort} class="input font-mono" placeholder="Dial the backend's port" aria-label="Dial this port instead" />
              {/if}
            </div>
          {/if}
          {#if (route.kind === "http" && cf.healthPath.trim()) || (route.kind === "tcp" && cf.healthDial)}
            <div class="grid grid-cols-3 gap-3">
              <div><label class="label text-[12px]" for="c-int">Every</label><input id="c-int" bind:value={cf.interval} class="input font-mono" placeholder="2s" /></div>
              <div><label class="label text-[12px]" for="c-fall">Failures</label><input id="c-fall" type="number" min="1" bind:value={cf.fall} class="input font-mono" placeholder="2" /></div>
              <div><label class="label text-[12px]" for="c-rise">Successes</label><input id="c-rise" type="number" min="1" bind:value={cf.rise} class="input font-mono" placeholder="2" /></div>
            </div>
          {/if}
          {#if route.kind !== "udp"}
            <div>
              <label class="label" for="c-retry">Retry for</label>
              <input id="c-retry" bind:value={cf.retryDuration} class="input font-mono" placeholder="Default" />
            </div>
          {/if}
        </div>
        <p class="text-[13px] text-muted-foreground">
          {#if route.kind === "udp"}A UDP backend can't be health checked: sending a datagram always succeeds.
          {:else}With any of these, a backend whose connections fail ({route.kind === "http" ? "3 times" : "once"} in 30 s) is left out for 30 s, and connections that never got through are tried on another backend{#if route.kind === "http"}, as are GET, HEAD and OPTIONS requests{/if}.
          {#if route.kind === "http" && cf.healthPath.trim()}Each backend gets GET {cf.healthPath.trim()} every {cf.interval || "2s"}: {cf.fall || 2} failures take it out, {cf.rise || 2} successes bring it back.{/if}{/if}
        </p>
        {#if customError}<Alert>{customError}</Alert>{/if}
        {#if customPlan}
          <Alert kind="success">
            <div data-testid="balancing-plan">
              {#if customPlan.action === "none"}Nothing changes.
              {:else}This changes route <strong>{route.name}</strong>: {policy(route) || "no balancing"} → <strong>{customPlan.route ? policy(customPlan.route) || "no balancing" : ""}</strong>{#if customPlan.route && customPlan.route.backends.some((b, i) => (b.weight ?? 1) !== (route.backends[i]?.weight ?? 1))}, weights {customPlan.route.backends.map((b) => b.weight ?? 1).join(":")}{/if}{#if customPlan.route && backupsOf(customPlan.route) !== backupsOf(route)}, {backupsOf(customPlan.route) ? `backups: ${backupsOf(customPlan.route)}` : "no backups"}{/if}.{/if}
              {#if customPlan.warning && customPlan.route && backupsOf(customPlan.route)}<br />Note: {customPlan.warning}.{/if}
            </div>
          </Alert>
        {/if}
        <div class="flex justify-end gap-2">
          <Button variant="outline" type="button" onclick={resetCustom}>Reset</Button>
          <Button type="submit" disabled={customSaving || refused || !!problem || customPlan?.action === "none"}>{#if customSaving}<LoaderCircle class="animate-spin" />{/if} {customPlan ? "Save" : "Check"}</Button>
        </div>
      </form>
    {/if}
  {:else}
    <p class="text-sm text-muted-foreground">{policy(route) || "Docktrine's own route: its balancing isn't changed here."}</p>
  {/if}
</section>
