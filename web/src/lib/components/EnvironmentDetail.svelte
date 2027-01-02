<script lang="ts">
  import { parsePortRow } from "$lib/launch";
  import { onMount, onDestroy, tick } from "svelte";
  import {
    api,
    type EnvironmentDetail,
    type Deployment,
    type BackupList,
    type DestroyResult,
    type AlertRow,
    type ContainerUse as Use,
    type QuarantineView,
    type SecurityProfile,
    type SecurityView,
    ApiError,
  } from "$lib/api";
  import { timeAgo, timeUntil, duration, shortImage, bytes } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { can } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import StatusBadge from "./ui/StatusBadge.svelte";
  import Gauge from "./Gauge.svelte";
  import SecretsPanel from "./SecretsPanel.svelte";
  import LogsPanel from "./LogsPanel.svelte";
  import UpdatePanel from "./UpdatePanel.svelte";
  import { updateSummary } from "$lib/updates";
  import ContainerUse from "./ContainerUse.svelte";
  import BackupsPanel from "./BackupsPanel.svelte";
  import FindingsPanel from "./findings/FindingsPanel.svelte";
  import EnvRouting from "./routes/EnvRouting.svelte";
  import EnvFirewall from "./firewall/EnvFirewall.svelte";
  import ModeBadge from "./firewall/ModeBadge.svelte";
  import { likely, loadOne, plural, type Loaded } from "./firewall/suggestions";
  import ReplicasPanel from "./ReplicasPanel.svelte";
  import EnvSecurity from "./security/EnvSecurity.svelte";
  import LiftDrawer from "./security/LiftDrawer.svelte";
  import QuarantineDrawer from "./security/QuarantineDrawer.svelte";
  import Quarantined from "./security/Quarantined.svelte";
  import TryDrawer from "./security/TryDrawer.svelte";
  import Progress from "./ui/Progress.svelte";
  import Tabs from "./ui/Tabs.svelte";
  import type { Running } from "./ui/state";
  import { looserAlerts, machineHref, quarantined, readsOf, redeploySpec, trialActive, trialState } from "$lib/security";
  import EnvLinks from "./links/EnvLinks.svelte";
  import {
    ExternalLink,
    RefreshCw,
    RotateCcw,
    Trash2,
    GitBranch,
    OctagonPause,
    Clock,
    SlidersHorizontal,
    SquareTerminal,
  } from "lucide-svelte";
  import AppIcon from "./ui/AppIcon.svelte";
  import { MODE_TEXT, describeLimit } from "./firewall/limits";
  import { describe as describeFirewall } from "./firewall/util";

  export let app: string;
  export let env: string;
  // From the URL: #/apps/<app>/<env>/<tab>
  export let tab: string | undefined = undefined;
  // From the URL, after the Security tab: the drawer that's open
  export let item: string | undefined = undefined;
  // From the URL's query: the Logs tab at a time (since, until)
  export let query: string | undefined = undefined;
  $: logsAt = new URLSearchParams(query ?? "");

  $: tabs = [
    { id: "history", label: "Deployments" },
    { id: "logs", label: "Logs" },
    { id: "secrets", label: "Secrets" },
    { id: "backups", label: "Backups" },
    ...(detail?.firewall ? [{ id: "firewall", label: "Firewall", count: likely(suggested) }] : []),
    { id: "security", label: "Security" },
    { id: "vulnerabilities", label: "Vulnerabilities" },
    ...($can("containers.shell", res) ? [{ id: "shell", label: "Shell" }] : []),
  ];
  // What grants are checked against: this environment, on its server
  $: res = { app, env, server: environment?.server };
  $: activeTab = tabs.some((t) => t.id === tab) ? tab : "history";
  $: base = `#/apps/${encodeURIComponent(app)}/${encodeURIComponent(env)}`;

  let detail: EnvironmentDetail | null = null;
  let error: string | null = null;
  // The firewall's suggestions: once for each route and deploy, which may
  // change its exclusions, not each time the page asks again
  let suggested: Loaded | null = null;
  let suggestedOf = "";
  $: judge(detail?.firewall?.route_id, detail?.environment?.current_deployment_id);
  function judge(route?: number, deployment?: number) {
    if (!route || suggestedOf === `${route}:${deployment}`) return;
    if (!suggestedOf.startsWith(`${route}:`)) suggested = null;
    suggestedOf = `${route}:${deployment}`;
    loadSuggested(route);
  }
  let asked = 0;
  async function loadSuggested(route: number) {
    const n = ++asked;
    const l = await loadOne(api.firewall, route, `${app}/${env}`);
    if (n === asked) suggested = l;
  }

  // Selected deployment whose log is shown; refreshed while it runs
  let selectedId: number | null = null;
  let selected: Deployment | null = null;
  let logBox: HTMLPreElement;

  let acting = false;
  let showDestroy = false;
  let destroyConfirm = "";
  let destroyPurge = false;
  // Backups outlive the environment unless these go too
  let destroyBackups = false;
  // Volumes a purge left because the environment took them over from an import
  let destroyed: DestroyResult | null = null;
  let backupList: BackupList | null = null;
  $: keptBackups = backupList?.backups.filter((b) => b.status === "succeeded") ?? [];

  async function openDestroy() {
    showDestroy = true;
    try {
      backupList = await api.apps.backups.list(app, env);
    } catch {
      backupList = null;
    }
  }

  let timer: ReturnType<typeof setTimeout> | undefined;

  // The container the Shell tab opens a shell in, by default the first
  // running one; a redeploy replaces it with its successor
  let shellContainer: string | null = null;
  $: running = (detail?.containers ?? []).filter((c) => c.state === "running");
  $: if (running.length && !running.some((c) => c.id === shellContainer)) shellContainer = running[0].id;
  $: shellTarget = running.find((c) => c.id === shellContainer);

  // xterm is big; load it only once the Shell tab opens
  let loadConsole: Promise<typeof import("./Console.svelte")> | null = null;
  $: if (activeTab === "shell" && !loadConsole) loadConsole = import("./Console.svelte");

  function openShell(id: string) {
    shellContainer = id;
    location.hash = `${base}/shell`;
  }

  $: environment = detail?.environment;
  $: deployments = detail?.deployments ?? [];
  $: current = deployments.find(
    (d) => d.id === environment?.current_deployment_id
  );
  $: latest = deployments[0];
  $: active = deployments.some(
    (d) => d.status === "running" || d.status === "pending"
  );
  $: failedSinceCurrent = latest?.status === "failed" && latest.id !== current?.id ? latest : null;

  // Its profile and tries, its quarantine with when each secret it could
  // read was last set, and the alerts of what runs with more than deployed
  let security: SecurityView | null = null;
  let securityError: string | null = null;
  let quarantine: QuarantineView | null = null;
  let quarantineError: string | null = null;
  let readSecrets: { key: string; updated_at: string }[] | undefined;
  let alerts: AlertRow[] = [];
  let left = false;

  $: nodes = [...new Set(environment?.replica_list?.length ? environment.replica_list.map((r) => r.server) : environment ? [environment.server] : [])];
  // Held on each node it's on, as the API asks
  $: onEach = (p: "apps.deploy" | "containers.control") => !!environment && [environment.server, ...nodes].every((server) => $can(p, { app, env, server }));
  $: inQuarantine = quarantined(environment?.quarantine);
  $: trial = security?.trial;
  $: trying = trialActive(trial);
  // While it's watched, another deploy only ends the try
  $: blocked = inQuarantine || (trying && trial?.state !== "watching");
  $: blockedWhy = inQuarantine ? "It's in quarantine" : trying ? "A profile is being tried" : undefined;
  $: reads = quarantine ? readsOf(quarantine, readSecrets) : [];
  $: looser = inQuarantine ? [] : looserAlerts(alerts, `${app}/${env}`);
  $: spec = (current ?? latest)?.spec;
  $: services = spec?.compose || spec?.source
    ? [...new Set([...(detail?.containers ?? []).map((c) => c.service ?? ""), ...Object.keys(security?.security?.services ?? {})])].filter(Boolean).sort()
    : undefined;
  $: tried = trying && trial ? tryProgress(trial) : null;

  function tryProgress(t: NonNullable<SecurityView["trial"]>): Running {
    const p = t.security.profile;
    return {
      title: trialState(t).text, since: t.created_at, at: t.state === "deploying" ? 0 : t.state === "watching" ? 1 : 2,
      phases: [`Deploy with ${p}`, `Watch it for ${t.minutes} minutes`, t.state === "going_back" ? `Put ${t.previous.profile} back` : `Keep ${p}`],
      note: t.state === "going_back" ? t.message : `If it's unhealthy or restarts, ${t.previous.profile} comes back by itself. Another deploy ends the try.`,
    };
  }

  async function loadSecurity(q: boolean) {
    const [s, v, a] = await Promise.allSettled([api.apps.security(app, env), q ? api.apps.quarantine(app, env) : null, api.alerts()]);
    const why = (r: PromiseRejectedResult, what: string) => (r.reason instanceof ApiError ? r.reason.message : `Couldn't load ${what}: Docktrine didn't answer`);
    securityError = s.status === "rejected" ? why(s, "its security") : null;
    if (s.status === "fulfilled") security = s.value;
    quarantineError = v.status === "rejected" ? why(v, "its quarantine") : null;
    if (v.status === "fulfilled") quarantine = v.value?.quarantine ? v.value : null;
    if (a.status === "fulfilled") alerts = a.value;
    const of = quarantine?.reads.secrets_of;
    if (of) readSecrets = await api.apps.secrets.list(app, of).catch(() => undefined);
  }

  // The tabs are below the fold: whoever comes for one of its own goes there,
  // unless something over them comes first
  let tabsAt: HTMLElement;
  let securityAt: HTMLElement;
  let wantReads = false;
  $: if (wantReads && activeTab === "security" && securityAt) {
    wantReads = false;
    tick().then(() => securityAt?.scrollIntoView({ block: "start" }));
  }

  onMount(async () => {
    await load();
    await tick();
    if (activeTab === "security" && !item && !environment?.quarantine && !trying && !looser.length) tabsAt?.scrollIntoView({ block: "start" });
  });
  onDestroy(() => {
    left = true;
    clearTimeout(timer);
    clearTimeout(useTimer);
  });

  // What its containers use: apart from the rest, since measuring takes a
  // second or two, and again every ten while someone looks
  let use: Record<string, Use> = {};
  let useError = "";
  let useTimer: ReturnType<typeof setTimeout> | undefined;
  let measuring = false;
  $: containerIds = (detail?.containers ?? []).map((c) => c.id + c.state).join();
  $: if (containerIds) measure();
  async function measure() {
    if (measuring) return;
    measuring = true;
    clearTimeout(useTimer);
    const of = containerIds;
    try {
      if (!document.hidden) use = Object.fromEntries((await api.apps.usage(app, env)).map((u) => [u.id, u]));
      useError = "";
    } catch (e) {
      // Old numbers would pass for today's
      use = {};
      useError = e instanceof ApiError ? e.message : "Docktrine didn't answer";
    }
    measuring = false;
    if (!left && containerIds) useTimer = setTimeout(measure, of === containerIds ? 10000 : 0);
  }

  async function load() {
    clearTimeout(timer);
    try {
      error = null;
      detail = await api.apps.get(app, env);
      if (selectedId === null && detail.deployments.length > 0) {
        selectedId = detail.deployments[0].id;
      }
      await Promise.all([selectedId !== null ? loadSelected() : undefined, loadSecurity(!!detail.environment.quarantine)]);
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load this environment";
    }
    clearTimeout(timer);
    if (left) return;
    // Keep refreshing while a deployment is in progress, slower while a try
    // is watched or a quarantine isn't everywhere yet
    if (active || isRunning(selected)) timer = setTimeout(load, 1500);
    else if (trialActive(security?.trial) || (detail?.environment.quarantine && (!quarantine?.complete || quarantine.quarantine?.state !== "on"))) timer = setTimeout(load, 5000);
  }

  async function loadSelected() {
    if (selectedId === null) return;
    const atBottom =
      !logBox ||
      logBox.scrollHeight - logBox.scrollTop - logBox.clientHeight < 40;
    selected = await api.deployments.get(selectedId);
    if (atBottom && logBox) {
      requestAnimationFrame(() => (logBox.scrollTop = logBox.scrollHeight));
    }
  }

  function isRunning(d: Deployment | null | undefined) {
    return d?.status === "running" || d?.status === "pending";
  }

  async function select(id: number) {
    if (activeTab !== "history") location.hash = base;
    selectedId = id;
    selected = null;
    await loadSelected();
    if (isRunning(selected)) load();
  }

  async function start(action: () => Promise<Deployment>, done: string) {
    acting = true;
    error = null;
    try {
      const dep = await action();
      selectedId = dep.id;
      location.hash = base;
      toast(`${done}: deployment #${dep.id} started`);
      await load();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't start the deployment";
    } finally {
      acting = false;
    }
  }

  async function redeploy() {
    if (!current?.spec) return;
    const spec = redeploySpec(current.spec, environment ?? {});
    const ok = await confirmAction({
      title: `Redeploy ${env}?`,
      message: `Starts a new deployment of #${current.id} (${shortImage(current.image)}) with the current secrets, without rebuilding. Use it to apply secret changes.`,
      confirmLabel: "Redeploy",
    });
    if (ok) start(() => api.deployments.create(spec), "Redeploying");
  }

  // The way back from a try that didn't work either
  function deployWith(s: SecurityProfile) {
    if (spec) start(() => api.deployments.create({ ...spec!, security: s }), "Deploying");
  }

  async function rollbackTo(d: Deployment) {
    const ok = await confirmAction({
      title: `Roll ${env} back to #${d.id}?`,
      message: `Deploys ${shortImage(d.image)} again, as it was deployed ${timeAgo(d.created_at)}. The running version keeps serving until the old one is healthy.`,
      confirmLabel: "Roll back",
    });
    if (ok) start(() => api.apps.rollback(app, env, d.id), "Rolling back");
  }

  async function updateNow() {
    const u = detail?.update;
    if (!u || !current) return;
    const policy = current.spec?.backup?.before ?? "setup";
    let setup = "";
    if (u.setup) {
      setup = ` It runs the setup command again (${u.setup}), which may migrate data in a way rolling back doesn't undo.`;
      setup += policy === "never" ? " Backups are off for this environment." : " The volumes are backed up first.";
    } else if (policy === "upgrade") {
      setup = " The volumes are backed up first.";
    }
    const ok = await confirmAction({
      title: `Update ${env}?`,
      message: `${updateSummary(u)}. Starts a new deployment of #${current.id} at the newest version, with the same settings.${setup}`,
      confirmLabel: "Update",
    });
    if (ok) start(() => api.apps.update(app, env), "Updating");
  }

  async function destroy() {
    acting = true;
    error = null;
    try {
      const result = await api.apps.destroy(app, env, destroyPurge, destroyBackups, inQuarantine);
      toast(`${app}/${env} destroyed`);
      if (result.kept_volumes?.length) {
        // Stay, so the volumes left behind and how to remove them are seen
        destroyed = result;
        acting = false;
        return;
      }
      location.hash = "#/apps";
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't destroy the environment";
      acting = false;
    }
  }

  function containerStatus(state: string) {
    if (state === "running") return "succeeded";
    if (state === "paused") return "paused";
    if (state === "exited" || state === "dead") return "failed";
    return "running";
  }
</script>

<header class="riveted px-6 py-6 sm:px-8 flex flex-wrap items-center gap-x-7 gap-y-4">
  <Gauge status={inQuarantine ? "none" : (latest?.status ?? "none")} size={124} sweep class="shrink-0" />
  <div class="min-w-0 flex-1 basis-60">
    <a href="#/apps" class="engraved text-lg text-muted-foreground hover:text-brass inline-flex items-center gap-2"><AppIcon {app} image={(current ?? latest)?.image ?? ""} class="size-5 text-brass" />{app} /</a>
    <h1 class="font-slab font-bold text-[2.25rem] sm:text-[3rem] leading-none mt-0.5 [overflow-wrap:anywhere] flex flex-wrap items-center gap-x-5 gap-y-2">
      {env}
      {#if latest && isRunning(latest)}
        <StatusBadge status={latest.status} class="font-sans font-normal text-sm" />
      {/if}
    </h1>
    {#if environment}
      <p class="text-sm text-muted-foreground mt-3 flex flex-wrap items-center gap-x-5 gap-y-1.5">
        <span>on <a href="#/nodes" class="text-foreground hover:underline">{environment.server}</a></span>
        {#if environment.branch}
          <span class="inline-flex items-center gap-1.5"><GitBranch class="w-3.5 h-3.5" /> {environment.branch}</span>
        {/if}
        {#if environment.expires_at}
          <span class="inline-flex items-center gap-1.5" title={new Date(environment.expires_at).toLocaleString()}>
            <Clock class="w-3.5 h-3.5" />
            {timeUntil(environment.expires_at) === "expired"
              ? "Expired, removed at the next cleanup"
              : `Removed in ${timeUntil(environment.expires_at)} unless redeployed`}
          </span>
        {/if}
      </p>
    {/if}
  </div>

  <div class="flex items-center gap-2 shrink-0">
    <Button variant="ghost" size="icon" onclick={load} title="Refresh" aria-label="Refresh">
      <RefreshCw />
    </Button>
    {#if $can("apps.deploy", res)}
      {#if current?.spec || latest?.spec}
        <Button variant="outline" href={blocked ? undefined : `${base}/configure`} disabled={blocked} title={blocked ? blockedWhy : "Change the image, variables, hostnames and more, then deploy"}>
          <SlidersHorizontal /> Configure
        </Button>
      {/if}
      <Button
        variant="outline"
        onclick={redeploy}
        disabled={acting || active || blocked || !current?.spec}
        title={blocked ? blockedWhy : active ? "A deployment is in progress" : "Deploy the running version again, without rebuilding"}
      >
        <RotateCcw /> Redeploy
      </Button>
    {/if}
  </div>
</header>

{#if error}
  <Alert class="mt-6">{error}</Alert>
{/if}

{#if detail}
  <div class="mt-8 space-y-6 empty:hidden">
    {#if quarantine}<Quarantined view={quarantine} mayLift={onEach("containers.control")} onreads={() => (wantReads = true)} />
    {:else if environment?.quarantine && quarantineError}<Alert kind="warning">{environment.quarantine === "lifting" ? "Its quarantine is being lifted" : "It's in quarantine"}, but how far that is couldn't be read: {quarantineError}</Alert>{/if}
    {#if tried}<Progress running={tried} log={base} />{/if}
    {#each looser as l (l.node)}
      <Alert kind={l.critical ? "error" : "warning"}>
        <span class="font-medium">It runs with more than it was deployed with on {l.node}.</span> {l.message}
        {#if $can("servers.manage", { server: l.node })}<a class="underline underline-offset-2 font-medium" href={machineHref(l.node)}>Look at it</a>{/if}
      </Alert>
    {/each}
  </div>

  {#if failedSinceCurrent}
    <Alert kind="warning" class="mt-8">
      <span class="font-medium">Deploy #{failedSinceCurrent.id} failed {timeAgo(failedSinceCurrent.finished_at ?? failedSinceCurrent.created_at)}{failedSinceCurrent.message ? ":" : "."}</span>
      {#if failedSinceCurrent.message}<span class="whitespace-pre-line">{failedSinceCurrent.message}{failedSinceCurrent.message.endsWith(".") ? "" : "."}</span>{/if}
      {#if failedSinceCurrent.message?.startsWith("held:") && activeTab !== "vulnerabilities"}
        <a class="underline underline-offset-2 font-medium" href="#/apps/{encodeURIComponent(app)}/{encodeURIComponent(env)}/vulnerabilities">Review the vulnerabilities</a>
      {/if}
      {current ? `#${current.id} is still serving.` : "Nothing is running."}
      {#if selectedId !== failedSinceCurrent.id || activeTab !== "history"}
        <button class="underline underline-offset-2 font-medium" onclick={() => failedSinceCurrent && select(failedSinceCurrent.id)}>
          See its log
        </button>
      {/if}
    </Alert>
  {/if}

  {#if !blocked}<UpdatePanel {app} {env} server={environment?.server} update={detail.update} backupBefore={current?.spec?.backup?.before ?? "setup"} variant="panel" busy={acting || active} onupdate={updateNow} onchecked={load} />{/if}

  <dl class="mt-8 grid md:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)] riveted px-6 sm:px-8 md:divide-x divide-y md:divide-y-0">
    <div class="py-4 md:pr-6 min-w-0">
      <dt class="text-[13px] text-muted-foreground mb-1.5">Running</dt>
      <dd>
        {#if current}
          <p class="font-mono text-[13px] truncate" title={current.image}>{shortImage(current.image)}</p>
          <p class="text-sm text-muted-foreground mt-1">
            #{current.id}, deployed {timeAgo(current.created_at)}{current.created_by ? ` by ${current.created_by}` : ""}
          </p>
          {#if detail.update_checkable}
            <UpdatePanel {app} {env} server={environment?.server} update={detail.update} variant="line" busy={acting || active || blocked} onupdate={updateNow} onchecked={load} />
          {/if}
        {:else}
          <p class="text-sm text-muted-foreground">Nothing yet.</p>
        {/if}
      </dd>
    </div>

    <div class="py-4 md:px-6 min-w-0">
      <dt class="text-[13px] text-muted-foreground mb-1.5">Hostnames</dt>
      <dd>
        {#if detail.hostnames.length === 0}
          <p class="text-sm text-muted-foreground">None; not exposed through the gateway.</p>
        {:else}
          <ul class="space-y-1 text-sm">
            {#each detail.hostnames as host}
              <li class="min-w-0">
                <a href="https://{host}" target="_blank" rel="noreferrer" class="text-link hover:underline underline-offset-2 inline-flex items-center gap-1.5 max-w-full">
                  <span class="truncate">{host}</span> <ExternalLink class="w-3.5 h-3.5 shrink-0" />
                </a>
              </li>
            {/each}
          </ul>
        {/if}
        {#if detail.routes_pending}
          <p class="text-[13px] text-muted-foreground mt-2 flex items-center gap-1.5" title="Saved, but the load balancer hasn't loaded them yet: it's unreachable, paused, reverted or in safe mode. They load when it's back.">
            <Clock class="w-3.5 h-3.5 shrink-0 text-warning" /> Routes pending
          </p>
        {/if}
        {#if detail.firewall}
          {@const fw = detail.firewall}
          <p class="text-[13px] mt-2.5 flex flex-wrap items-center gap-x-2 gap-y-1" data-testid="env-firewall"
            title="{describeFirewall(fw.firewall).replace(/^./, (c) => c.toUpperCase())}. {fw.from === 'docktrine.yaml' ? "Set by docktrine.yaml's http.firewall, applied on each deploy" : "docktrine.yaml sets no http.firewall, so the route follows the load balancer's default"}">
            <span class="text-muted-foreground">Firewall</span>
            <span data-testid="env-firewall-mode"><ModeBadge mode={fw.firewall.mode ?? "off"} /></span>
            <span class="text-muted-foreground">{fw.from === "docktrine.yaml" ? "from docktrine.yaml" : "the default"}{fw.unused ? "; the gateway's image has none yet" : ""}</span>
            {#if fw.firewall.mode !== "off"}<a href="#/firewall/events?route={fw.route_id}" class="text-link hover:underline">Events</a>{/if}
            {#if likely(suggested)}<a href="{base}/firewall" class="text-link hover:underline" data-testid="env-suggestions">{plural(likely(suggested) ?? 0, "suggestion")}</a>{/if}
          </p>
          {#if fw.rate_limits?.length}
            <p class="text-[13px] mt-1.5" data-testid="env-rate-limits" title="Set by docktrine.yaml's http.rate_limits, applied on each deploy">
              <span class="text-muted-foreground">Rate limits</span>
              {#each fw.rate_limits as l, i}{i ? "; " : ""}{describeLimit(l)} <span class="text-muted-foreground">({MODE_TEXT[l.mode]})</span>{/each}
              {#if fw.rate_limits_unused}<span class="text-muted-foreground">the gateway's image has none yet</span>{/if}
            </p>
          {/if}
        {/if}
        {#if current?.spec?.publish?.length}
          <p class="text-[13px] text-muted-foreground mt-3 mb-1">Ports on {environment?.server}</p>
          <ul class="space-y-1 font-mono text-[13px]">
            {#each current.spec.publish.map(parsePortRow) as p}
              <li>{p.host} <span class="text-muted-foreground">→ {p.container}</span></li>
            {/each}
          </ul>
        {/if}
      </dd>
    </div>

    <div class="py-4 md:pl-6 min-w-0">
      <dt class="text-[13px] text-muted-foreground mb-1.5">Containers</dt>
      <dd>
        {#if detail.containers_error}
          <p class="text-sm text-destructive break-words">Couldn't reach {environment?.server}: {detail.containers_error}</p>
        {:else if !detail.containers?.length}
          <p class="text-sm text-muted-foreground">None running.</p>
        {:else}
          <ul class="space-y-2.5 text-sm">
            {#each detail.containers as c (c.id)}
              <li class="min-w-0">
              <div class="flex items-center gap-2.5 min-w-0">
                <StatusBadge status={containerStatus(c.state)} label={false} />
                <AppIcon image={c.image} service={c.service ?? app} class="size-4 text-muted-foreground" />
                <span class="truncate" title={c.image}>{c.service ?? c.name}</span>
                <span class="ml-auto text-xs text-muted-foreground shrink-0">{c.status}</span>
                {#if $can("containers.shell", res) && c.state === "running" && !inQuarantine}
                  <button
                    class="shrink-0 -my-1 h-7 w-7 grid place-items-center rounded-md text-muted-foreground hover:text-foreground hover:bg-muted"
                    title="Open a shell in {c.service ?? c.name}"
                    aria-label="Open a shell in {c.service ?? c.name}"
                    onclick={() => openShell(c.id)}
                  >
                    <SquareTerminal class="w-3.5 h-3.5" />
                  </button>
                {/if}
              </div>
              {#if use[c.id]}<div class="mt-1"><ContainerUse use={use[c.id]} /></div>{/if}
              </li>
            {/each}
          </ul>
          {#if useError}<p class="text-[13px] text-muted-foreground mt-2 [overflow-wrap:anywhere]">Couldn't measure memory and CPU: {useError}</p>{/if}
        {/if}
      </dd>
    </div>
  </dl>

  {#if environment && !environment.is_preview && !inQuarantine}
    <ReplicasPanel {environment} canScale={$can("apps.deploy", res) && !blocked} busy={acting || active} onstart={start} />
  {/if}

  {#key `${app}/${env}/${current?.id ?? ""}`}<EnvLinks {app} {env} spec={current?.spec} canDecide={$can("apps.deploy", res)} />{/key}

  <!-- Also without hostnames: it may have only ports or private services -->
  {#key `${app}/${env}`}<EnvRouting {app} {env} firewall={detail.firewall} />{/key}

  <div bind:this={tabsAt} class="mt-10 scroll-mt-20">
    <Tabs label="Environment" active={activeTab} tabs={tabs.map((t) => ({ ...t, href: t.id === "history" ? base : `${base}/${t.id}` }))} />
  </div>

  {#if activeTab === "history"}
    <div class="grid lg:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-6 items-start">
      {#if deployments.length === 0}
        <p class="text-sm text-muted-foreground">No deployments yet.</p>
      {:else}
        <!-- A track line through each deployment's light, newest on top -->
        <ol class="relative max-h-[36rem] overflow-y-auto">
          {#each deployments as d, i (d.id)}
            <li class="relative">
              {#if i < deployments.length - 1}
                <span class="absolute left-[1.05rem] top-7 -bottom-1 w-px bg-border" aria-hidden="true"></span>
              {/if}
              <button
                class="w-full text-left flex items-start gap-3.5 pl-3 pr-3 py-3 rounded-md focus-visible:ring-inset focus-visible:ring-offset-0
                  {selectedId === d.id ? 'bg-plate' : 'hover:bg-plate/50'}"
                aria-pressed={selectedId === d.id}
                onclick={() => select(d.id)}
              >
                <span class="pt-1.5 relative"><StatusBadge status={d.status} label={false} /></span>
                <span class="flex-1 min-w-0">
                  <span class="flex items-baseline gap-2.5">
                    <span class="nixie">{d.id}</span>
                    <span class="font-mono text-[12.5px] truncate" title={d.image}>{shortImage(d.image)}</span>
                  </span>
                  <span class="block text-[13px] text-muted-foreground mt-1 truncate">
                    {timeAgo(d.created_at)}{d.created_by ? `, ${d.created_by}` : ""}
                  </span>
                </span>
                {#if d.id === environment?.current_deployment_id}
                  <span class="mt-0.5 text-[12px] font-semibold text-success border border-success/50 rounded-sm px-1.5">live</span>
                {:else if d.status === "failed"}
                  <span class="mt-0.5 text-[12px] text-destructive">failed</span>
                {:else if isRunning(d)}
                  <span class="mt-0.5 text-[12px] text-warning">{d.status === "pending" ? "queued" : "deploying"}</span>
                {/if}
              </button>
            </li>
          {/each}
        </ol>
      {/if}

      <div class="rounded-lg overflow-hidden flex flex-col min-h-[20rem] terminal">
        {#if selected}
          <div class="px-5 py-3.5 border-b border-white/10 flex flex-wrap items-center justify-between gap-3 font-sans">
            <div class="min-w-0">
              <div class="text-sm font-semibold flex items-center gap-2.5">
                Deployment <span class="nixie">{selected.id}</span>
                <StatusBadge status={selected.status} class="text-[12px] font-normal" />
              </div>
              <div class="text-xs opacity-70 mt-1">
                {new Date(selected.created_at).toLocaleString()}, {isRunning(selected) ? "running for" : "took"} {duration(selected.created_at, selected.finished_at)}
              </div>
            </div>
            {#if $can("apps.deploy", res) && selected.status === "succeeded" && selected.id !== environment?.current_deployment_id}
              <Button size="sm" variant="secondary" disabled={acting || active || blocked} title={blocked ? blockedWhy : undefined} onclick={() => selected && rollbackTo(selected)}>
                <RotateCcw /> Roll back to #{selected.id}
              </Button>
            {/if}
          </div>
          {#if selected.message}
            <div class="px-5 py-2.5 text-[13px] font-sans border-b border-white/10 whitespace-pre-line {selected.status === 'failed' ? 'text-[rgb(240_114_122)]' : 'opacity-70'}">
              {selected.message}
            </div>
          {/if}
          <pre bind:this={logBox} class="flex-1 p-5 overflow-auto max-h-[32rem] whitespace-pre-wrap break-all">{selected.log || "No output yet."}</pre>
        {:else if selectedId !== null}
          <p class="p-5 opacity-70">Loading the log…</p>
        {:else}
          <p class="p-5 opacity-70 font-sans text-sm">Select a deployment to see its log.</p>
        {/if}
      </div>
    </div>
  {:else if activeTab === "logs"}
    {#key query}<LogsPanel read={(opts, onChunk) => api.apps.logs(app, env, opts, onChunk)} latest="#/apps/{encodeURIComponent(app)}/{encodeURIComponent(env)}/logs" since={logsAt.get("since") ?? undefined} until={logsAt.get("until") ?? undefined} />{/key}
  {:else if activeTab === "vulnerabilities"}
    <FindingsPanel {app} {env} server={environment?.server} />
  {:else if activeTab === "secrets"}
    <SecretsPanel {app} {env} server={environment?.server} required={current?.spec?.secrets ?? []} />
  {:else if activeTab === "firewall" && detail.firewall}
    <EnvFirewall firewall={detail.firewall} loaded={suggested} base="{base}/firewall" {query} onchange={() => detail?.firewall && loadSuggested(detail.firewall.route_id)} />
  {:else if activeTab === "security"}
    <div bind:this={securityAt} class="scroll-mt-20">
      <EnvSecurity {app} {env} section={environment?.is_preview ? "preview" : env} view={security} error={security ? null : securityError} quarantine={inQuarantine ? (quarantine ?? undefined) : undefined}
        {reads} {services} manifest={!!spec && spec.origin !== "ui"} hostPorts={current?.spec?.host_ports} mayTry={onEach("apps.deploy") && !environment?.quarantine} ondeploy={deployWith} busy={acting || active} />
    </div>
  {:else if activeTab === "shell" && environment && inQuarantine}
    <Alert kind="warning">No shell while {env} is in quarantine: its containers are stopped as they are, to be looked at.</Alert>
  {:else if activeTab === "shell" && environment}
    {#if detail.containers_error}
      <Alert>Couldn't reach {environment.server}: {detail.containers_error}</Alert>
    {:else if !shellTarget}
      <p class="text-sm text-muted-foreground">Nothing of {env} is running, so there's nowhere to open a shell.</p>
    {:else}
      {#if running.length > 1}
        <div class="flex flex-wrap items-center gap-3 mb-4">
          <label for="shell-container" class="text-sm font-medium">Open in</label>
          <select id="shell-container" bind:value={shellContainer} class="input w-auto max-w-full">
            {#each running as c (c.id)}
              <option value={c.id}>{c.service ? `${c.service}, ${c.name}` : c.name}</option>
            {/each}
          </select>
        </div>
      {/if}
      {#await loadConsole}
        <Loading label="Loading the terminal" />
      {:then module}
        {#if module}
          {#key `${environment.server}/${shellTarget.id}`}
            <module.default
              target={{ server: environment.server, id: shellTarget.id }}
              label="{shellTarget.service ?? shellTarget.name} on {environment.server}"
              class="h-[34rem]"
            />
          {/key}
        {/if}
      {/await}
      <p class="hint">
        The shell ends when you leave this tab, and after 30 minutes without input.
        <a href="#/shell/{encodeURIComponent(environment.server)}/{encodeURIComponent(shellTarget.id)}" class="text-link hover:underline">Open it full height</a>
      </p>
    {/if}
  {:else if activeTab === "backups"}
    {#if inQuarantine}<Alert kind="warning" class="mb-6">Nothing is backed up or restored while {env} is in quarantine. The backups it has stay.</Alert>{/if}
    <BackupsPanel
      {app}
      {env}
      {current}
      server={environment?.server}
      deploying={active || blocked}
      blocked={blocked ? blockedWhy : undefined}
      onredeploy={(dep) => {
        selectedId = dep.id;
        location.hash = base;
        load();
      }}
    />
  {/if}

  {#if onEach("containers.control") && !environment?.quarantine && !destroyed && current}
    <section class="mt-16 pt-6 border-t flex flex-wrap items-center justify-between gap-4">
      <p class="text-sm text-muted-foreground max-w-xl">If {app}/{env} may have been taken over: quarantine stops it at once, and keeps what tells what happened.</p>
      <Button variant="ghost" class="text-destructive hover:text-destructive hover:bg-destructive/10" href="{base}/security/quarantine"><OctagonPause /> Quarantine {env}</Button>
    </section>
  {/if}

  {#if $can("apps.destroy", res)}
    <section class="{onEach('containers.control') && !environment?.quarantine && !destroyed && current ? 'mt-6' : 'mt-16 pt-6 border-t'}">
      {#if destroyed}
        <div class="border-l-[3px] border-amber pl-5 py-1 max-w-3xl" role="status">
          <h2 class="section-title">{app}/{env} is destroyed</h2>
          <p class="text-sm mt-1.5">
            {#if destroyed.removed_volumes.length}Deleted {destroyed.removed_volumes.join(", ")}. {/if}
            Kept {destroyed.kept_volumes.length === 1 ? "this volume" : "these volumes"}, which {app}/{env} took over from
            an import: purging never deletes data Docktrine didn't create.
          </p>
          <ul class="mt-3 space-y-1 text-sm font-mono">
            {#each destroyed.kept_volumes as v}<li>{v}</li>{/each}
          </ul>
          <p class="text-sm mt-4">To delete them for good, run on {destroyed.server || "its node"}:</p>
          <pre class="terminal rounded-md px-4 py-3 text-[13px] mt-2 whitespace-pre-wrap break-all">{destroyed.remove_kept_command}</pre>
          <a href="#/apps" class="brass-fill font-semibold inline-flex items-center gap-2 h-10 px-4 rounded-md text-sm mt-5">Go to apps</a>
        </div>
      {:else if !showDestroy}
        <div class="flex flex-wrap items-center justify-between gap-4">
          <p class="text-sm text-muted-foreground max-w-xl">
            Destroying {env} removes its containers and hostnames and deletes its deployment history.{inQuarantine ? " What tells how it was taken over goes with them." : ""}
          </p>
          <Button
            variant="ghost"
            class="text-destructive hover:text-destructive hover:bg-destructive/10"
            onclick={openDestroy}
            disabled={acting || active}
            title={active ? "Wait for the deployment in progress to finish" : undefined}
          >
            <Trash2 /> Destroy {env}
          </Button>
        </div>
      {:else}
        <div class="border-l-[3px] border-destructive pl-5 py-1">
          <h2 class="section-title">Destroy <span class="engraved text-lg font-normal">{app}/{env}</span></h2>
          <p class="text-sm text-muted-foreground mt-1 mb-5 max-w-2xl">
            Removes its containers from {environment?.server}, its hostnames from the gateway, and its deployment
            history. Secrets and backups are kept, so deploying {env} again picks them back up.
            {#if inQuarantine}<span class="block mt-1 text-destructive">It's in quarantine: what tells how it was taken over goes with its containers.</span>{/if}
          </p>
          <label class="flex items-start gap-2.5 text-sm mb-5">
            <input type="checkbox" bind:checked={destroyPurge} class="w-4 h-4 mt-0.5 accent-[rgb(var(--danger))]" />
            <span>
              Also delete its volumes.
              {#if keptBackups.length && !destroyBackups}
                <span class="text-muted-foreground">Its backups are kept, so the data can be restored by deploying {env} again.</span>
              {:else}
                <span class="text-destructive">The data in them can't be recovered.</span>
              {/if}
              {#if environment?.adoption}
                <span class="block hint mt-0.5">
                  Volumes {env} took over from an import{#if environment.adoption.volumes?.length}
                  ({environment.adoption.volumes.join(", ")}){/if}, and any that existed before it did, are kept.
                  You'll see how to remove them by hand.
                </span>
              {/if}
            </span>
          </label>
          {#if backupList?.backups.length}
            <label class="flex items-start gap-2.5 text-sm mb-5">
              <input type="checkbox" bind:checked={destroyBackups} class="w-4 h-4 mt-0.5 accent-[rgb(var(--danger))]" />
              <span>
                Also delete its {backupList.backups.length === 1 ? "backup" : `${backupList.backups.length} backups`}
                ({bytes(backupList.backups.reduce((n, b) => n + b.size, 0))} in <span class="font-mono text-[13px] break-all">{backupList.dir}</span>).
                <span class="block hint mt-0.5">
                  Otherwise they stay on {environment?.server}, and show up here again if {app}/{env} is deployed again.
                </span>
              </span>
            </label>
          {/if}
          <label for="destroy-confirm" class="label">Type <span class="font-mono">{env}</span> to confirm</label>
          <div class="flex flex-wrap gap-2 max-w-xl">
            <input id="destroy-confirm" bind:value={destroyConfirm} class="input font-mono flex-1 min-w-48" autocomplete="off" />
            <Button variant="outline" onclick={() => { showDestroy = false; destroyConfirm = ""; }}>Cancel</Button>
            <Button variant="destructive" disabled={destroyConfirm !== env || acting} onclick={destroy}>
              {acting ? "Destroying…" : `Destroy ${env}`}
            </Button>
          </div>
        </div>
      {/if}
    </section>
  {/if}

  {#if environment}
    {@const close = () => { location.hash = `${base}/security`; }}
    {#if security && onEach("apps.deploy")}
      <TryDrawer {app} {env} view={security} {services} open={activeTab === "security" && !environment.quarantine && !trying && !!security.running && (item === "try" || item === "try-again")} again={item === "try-again"} {close} onchange={load} />
    {/if}
    {#if onEach("containers.control")}
      <QuarantineDrawer {app} {env} {nodes} open={activeTab === "security" && item === "quarantine" && !environment.quarantine} {close} onchange={load} />
      {#if quarantine?.quarantine?.state === "on"}
        <LiftDrawer view={quarantine} {reads} image={services ? `#${current?.id}` : shortImage(current?.image ?? "")} mayDeploy={onEach("apps.deploy")} open={activeTab === "security" && item === "lift"} {close} onchange={load} />
      {/if}
    {/if}
  {/if}
{:else if !error}
  <Loading label="Loading {app}/{env}" />
{/if}
