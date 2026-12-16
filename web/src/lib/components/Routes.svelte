<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type LBRoute, type LBStatus, type LBConfigVersion, type RoutePlan, type RouteTest, type PortTest, type LBPortStatus, type LBCertificates, type LBSettings, type ServedCertificate } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { canEverywhere } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import Drawer from "./ui/Drawer.svelte";
  import { Plus, Pencil, Trash2, LoaderCircle, Search, Undo2, Play, ArrowRightLeft, Upload, RefreshCw, Power } from "lucide-svelte";

  let routes = $state<LBRoute[] | null>(null);
  let status = $state<LBStatus | null>(null);
  let history = $state<LBConfigVersion[]>([]);
  let error = $state<string | null>(null);
  let manage = $derived($canEverywhere("routes.manage"));

  // Certificates and how they're got
  let certs = $state<LBCertificates | null>(null);
  let settings = $state<LBSettings | null>(null);
  let checking = $state(false);
  let upload = $state<{ name: string; cert: string; key: string } | null>(null);
  let uploading = $state(false);
  let uploadError = $state<string | null>(null);
  type CertForm = { acme_ca: string; acme_email: string; dns_provider: string; dns_token: string; dns_wildcards: string; default_id: number };
  let certForm = $state<CertForm | null>(null);
  let savingCerts = $state(false);
  let certFormError = $state<string | null>(null);
  let served = $derived(new Map((certs?.served ?? []).map((c) => [c.hostname, c])));

  // Test a URL
  let testURL = $state("");
  let testing = $state(false);
  let tested = $state<RouteTest | null>(null);
  let testedPort = $state<PortTest | null>(null);
  let testConnect = $state(false);

  // The add/edit form
  type Form = {
    id?: number;
    name: string;
    kind: "http" | "tcp" | "udp";
    listenPort: string;
    idleTimeout: string;
    proxyProtocol: string;
    postgres: boolean;
    hostnames: string;
    backends: string;
    paths: string;
    tls: string;
    enabled: boolean;
    websockets: boolean;
    hsts: boolean;
    authUser: string;
    authPassword: string;
    hadAuth: boolean;
    allowIPs: string;
    priority: number;
    // Health checks and balancing
    healthPath: string;
    healthDial: boolean;
    healthPort: string;
    balance: string;
    sticky: string;
    maxRequests: string;
  };
  let form = $state<Form | null>(null);
  let editing = $state<LBRoute | null>(null);
  let plan = $state<RoutePlan | null>(null);
  let saving = $state(false);
  let formError = $state<string | null>(null);

  // Comparing two config versions
  let compare = $state<{ a: number; b: number; lines: { kind: " " | "+" | "-"; text: string }[] } | null>(null);

  onMount(load);

  async function load() {
    try {
      routes = await api.routes.list();
      if (manage) {
        [status, history, certs, settings] = await Promise.all([api.lb.status(), api.lb.history(30), api.lb.certificates(), api.lb.settings()]);
        resetCertForm();
      }
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the routes";
    }
  }

  const sourceLabel: Record<string, string> = {
    generated: "app",
    custom: "custom",
    imported: "imported",
    system: "Docktrine",
  };

  const isL4 = (r: { kind: string }) => r.kind === "tcp" || r.kind === "udp";
  // A tcp route's TLS mode ends TLS on the gateway (auto or an uploaded certificate)
  const terminates = (tls: string) => tls === "auto" || tls.startsWith("certificate:");
  const portKey = (r: LBRoute) => `${r.kind}/${r.listen_port}`;

  function targets(r: LBRoute) {
    // tcp and udp: the gateway port, then the SNI names
    // A tcp or udp route's hostnames may come back null
    const hosts = r.hostnames ?? [];
    if (isL4(r)) return [portKey(r), ...hosts.map((h) => `SNI ${h}`)];
    const paths = r.match?.path_prefixes?.length ? r.match.path_prefixes : [""];
    return hosts.flatMap((h) => paths.map((p) => h + p));
  }

  function to(r: LBRoute) {
    if (r.options.redirect) return `redirect to ${r.options.redirect.to}`;
    return r.backends.map((b) => ((b.weight ?? 1) > 1 ? `${b.address}=${b.weight}` : b.address)).join(", ");
  }

  // Phase 4's options, any of which turns on passive checks and retries
  function balancing(o: LBRoute["options"]) {
    return !!(o.health || o.balance || (o.sticky && o.sticky !== "off") || o.retries || o.max_requests || o.close_if_unhealthy);
  }

  // A route's health checks and policy, in a line, or ""
  function policy(r: LBRoute) {
    const o = r.options;
    if (!balancing(o)) return "";
    const parts: string[] = [];
    if (o.health?.path) parts.push(`checks GET ${o.health.path}`);
    else if (o.health && r.kind === "tcp") parts.push(o.health.port ? `checks dial :${o.health.port}` : "checks dial");
    else parts.push("passive checks");
    parts.push((o.balance ?? "round_robin").replace("_", " "));
    if (o.sticky && o.sticky !== "off") parts.push(`sticky by ${o.sticky === "cookie" ? "cookie" : "client IP"}`);
    if (o.max_requests) parts.push(`max ${o.max_requests} per backend`);
    return parts.join(" · ");
  }

  // A tcp or udp route's port on the gateway, as lb status sees it
  function portState(r: LBRoute): LBPortStatus | undefined {
    if (!isL4(r) || !r.enabled) return undefined;
    return status?.ports?.find((p) => p.port === portKey(r) && p.routes.includes(r.name));
  }
  const portLabel: Record<string, string> = {
    open: "port open",
    failed: "Firewall failed",
    unmanaged: "open it in your firewall",
    taken: "Port taken",
    "not loaded": "not loaded yet",
  };

  const lines = (s: string) => s.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);

  function openForm(r?: LBRoute) {
    editing = r ?? null;
    plan = null;
    formError = null;
    const auth = r?.options.basic_auth?.[0];
    form = {
      id: r?.id,
      name: r?.name ?? "",
      kind: r?.kind ?? "http",
      listenPort: r?.listen_port ? String(r.listen_port) : "",
      idleTimeout: r?.options.idle_timeout ?? "",
      proxyProtocol: r?.options.proxy_protocol ?? "off",
      postgres: r?.options.starttls === "postgres",
      hostnames: r?.hostnames?.join("\n") ?? "",
      backends: r?.backends.map((b) => ((b.weight ?? 1) > 1 ? `${b.address}=${b.weight}` : b.address)).join("\n") ?? "",
      paths: r?.match.path_prefixes?.join("\n") ?? "",
      tls: r?.tls ?? "auto",
      enabled: r?.enabled ?? true,
      websockets: r?.options.websockets !== false,
      hsts: r?.options.hsts !== false,
      authUser: auth?.username ?? "",
      authPassword: "",
      hadAuth: !!auth,
      allowIPs: r?.options.allow_ips?.join("\n") ?? "",
      priority: r?.priority ?? 0,
      healthPath: r?.options.health?.path ?? "",
      healthDial: r?.kind === "tcp" && !!r.options.health,
      healthPort: r?.options.health?.port ? String(r.options.health.port) : "",
      balance: r?.options.balance ?? "round_robin",
      sticky: r?.options.sticky ?? "off",
      maxRequests: r?.options.max_requests ? String(r.options.max_requests) : "",
    };
  }

  function toRoute(f: Form): Partial<LBRoute> {
    // Keep the options the form doesn't show
    const options: LBRoute["options"] = { ...(editing?.options ?? {}) };
    options.allow_ips = lines(f.allowIPs);
    const l4 = isL4(f);
    if (l4) {
      // HTTP's options don't apply
      for (const k of ["websockets", "hsts", "basic_auth", "max_body_size", "response_timeout", "compression", "redirect"]) delete options[k];
      options.idle_timeout = f.kind === "udp" && f.idleTimeout.trim() ? f.idleTimeout.trim() : undefined;
      options.proxy_protocol = f.proxyProtocol === "off" ? undefined : (f.proxyProtocol as "v1" | "v2");
      // Only a route that ends TLS takes these
      const ends = f.kind === "tcp" && terminates(f.tls);
      options.starttls = ends && f.postgres ? "postgres" : undefined;
      if (!ends) delete options.alpn;
    } else {
      options.websockets = f.websockets ? undefined : false;
      options.hsts = f.hsts ? undefined : false;
      options.basic_auth = f.authUser ? [{ username: f.authUser, password: f.authPassword || undefined }] : undefined;
      for (const k of ["proxy_protocol", "idle_timeout", "starttls", "alpn"]) delete options[k];
    }
    // Health checks and balancing: keep what the form doesn't show
    // (interval, fall, rise, status, retries) while checks stay on
    const health = editing?.options.health;
    if (f.kind === "http" && f.healthPath.trim()) options.health = { ...health, port: undefined, path: f.healthPath.trim() };
    else if (f.kind === "tcp" && f.healthDial) options.health = { ...health, path: undefined, status: undefined, port: Number(f.healthPort) || undefined };
    else delete options.health;
    if (!options.health) delete options.close_if_unhealthy;
    // round_robin unset, so a route that asks for nothing renders as before
    options.balance = f.balance === "round_robin" && !editing?.options.balance ? undefined : (f.balance as LBRoute["options"]["balance"]);
    options.sticky = f.sticky === "off" ? undefined : (f.sticky as "cookie" | "client_ip");
    if (f.kind !== "http" && options.sticky === "cookie") options.sticky = undefined;
    options.max_requests = f.kind === "http" ? Number(f.maxRequests) || undefined : undefined;
    if (f.kind === "udp") delete options.retries;
    else if (f.kind === "tcp" && options.retries) delete options.retries.methods;
    const port = Number(f.listenPort) || 0;
    // tcp takes SNI names only with TLS; udp never
    const hostnames = f.kind === "udp" || (f.kind === "tcp" && f.tls === "none") ? [] : lines(f.hostnames);
    return {
      id: f.id,
      name: f.name.trim() || (l4 ? (port ? `${f.kind}-${port}` : "") : lines(f.hostnames)[0] || ""),
      kind: f.kind,
      listen_port: l4 ? port : undefined,
      hostnames,
      // host:port, or host:port=weight
      backends: lines(f.backends).map((line) => {
        const [address, w] = line.split("=");
        const weight = Number(w);
        return w !== undefined && weight > 1 ? { address, weight } : { address };
      }),
      match: l4 ? {} : { ...(editing?.match ?? {}), path_prefixes: lines(f.paths) },
      tls: f.tls,
      enabled: f.enabled,
      priority: Number(f.priority) || 0,
      options,
    };
  }

  // First a dry run, shown in the form; then the same route for real
  async function submit() {
    if (!form) return;
    saving = true;
    formError = null;
    try {
      const dry = !plan;
      const p = await api.routes.save(toRoute(form), dry);
      if (dry) {
        plan = p;
      } else {
        form = null;
        toast(p.loaded ? `Route ${p.route?.name} is live` : `Route ${p.route?.name} saved; the load balancer will load it when it can`);
        await load();
      }
    } catch (e) {
      plan = null;
      formError = e instanceof ApiError ? e.message : "Couldn't save the route";
    } finally {
      saving = false;
    }
  }

  async function remove(r: LBRoute) {
    let p: RoutePlan;
    try {
      p = await api.routes.remove(r.id, true);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't delete the route", "error");
      return;
    }
    const ok = await confirmAction({
      title: `Delete route ${r.name}?`,
      message: `${targets(r).join(", ")}${p.warning ? `: ${p.warning}` : ""}.`,
      confirmLabel: "Delete route",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.routes.remove(r.id);
      toast(`Deleted route ${r.name}`);
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't delete the route", "error");
    }
  }

  // Turn a route on or off, sending the rest back as it is
  async function toggle(r: LBRoute) {
    try {
      const p = await api.routes.save({ ...r, enabled: !r.enabled });
      toast(r.enabled ? `Route ${r.name} is off` : p.loaded ? `Route ${r.name} is live` : `Route ${r.name} is on; the load balancer will load it when it can`);
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't change the route", "error");
    }
  }

  async function test() {
    const url = testURL.trim();
    if (!url) return;
    testing = true;
    try {
      if (/^(tcp|udp):\/\//i.test(url)) {
        tested = null;
        testedPort = await api.routes.testPort(url, "", testConnect && /^tcp:/i.test(url));
      } else {
        testedPort = null;
        tested = await api.routes.test(url);
      }
    } catch (e) {
      tested = null;
      testedPort = null;
      toast(e instanceof ApiError ? e.message : "Couldn't test the URL", "error");
    } finally {
      testing = false;
    }
  }

  async function revert(v: LBConfigVersion) {
    const ok = await confirmAction({
      title: `Revert to version ${v.id}?`,
      message: "The load balancer loads that config and stays on it: route changes wait until you resume.",
      confirmLabel: "Revert",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.lb.revert(v.id);
      toast(`Reverted to version ${v.id}`);
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't revert", "error");
    }
  }

  async function resume() {
    try {
      status = await api.lb.resume();
      toast("Resumed: the load balancer runs what the routes say");
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't resume", "error");
    }
  }

  // A line diff of two versions' configs, pretty-printed
  async function diff(a: number, b: number) {
    try {
      const [va, vb] = await Promise.all([api.lb.version(a), api.lb.version(b)]);
      const pretty = (v: LBConfigVersion) => JSON.stringify(JSON.parse(v.config_json || "{}"), null, 2).split("\n");
      compare = { a, b, lines: lineDiff(pretty(va), pretty(vb)) };
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't load the versions", "error");
    }
  }

  function lineDiff(x: string[], y: string[]) {
    const n = x.length, m = y.length;
    const lcs: number[][] = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0));
    for (let i = n - 1; i >= 0; i--)
      for (let j = m - 1; j >= 0; j--)
        lcs[i][j] = x[i] === y[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
    const out: { kind: " " | "+" | "-"; text: string }[] = [];
    let i = 0, j = 0;
    while (i < n || j < m) {
      if (i < n && j < m && x[i] === y[j]) out.push({ kind: " ", text: x[i++] }), j++;
      else if (j < m && (i >= n || lcs[i][j + 1] >= lcs[i + 1][j])) out.push({ kind: "+", text: y[j++] });
      else out.push({ kind: "-", text: x[i++] });
    }
    // Only the changes, with two lines around each
    return out.filter((_, k) => out.slice(Math.max(0, k - 2), k + 3).some((o) => o.kind !== " "));
  }

  let appPorts = $state<string | null>(null);
  let savingAppPorts = $state(false);
  let appPortsError = $state<string | null>(null);
  $effect(() => {
    if (settings && appPorts === null) appPorts = settings.app_ports ?? "";
  });

  async function saveAppPorts() {
    savingAppPorts = true;
    appPortsError = null;
    try {
      settings = await api.lb.updateSettings({ app_ports: (appPorts ?? "").trim() });
      appPorts = settings.app_ports ?? "";
      toast("App ports saved");
    } catch (e) {
      appPortsError = e instanceof ApiError ? e.message : "Couldn't save the app ports";
    } finally {
      savingAppPorts = false;
    }
  }

  function resetCertForm() {
    if (!settings) return;
    certForm = {
      acme_ca: settings.acme_ca,
      acme_email: settings.acme_email,
      dns_provider: settings.dns_provider,
      dns_token: "",
      dns_wildcards: (settings.dns_wildcards ?? []).join("\n"),
      default_id: settings.default_certificate_id ?? 0,
    };
  }

  async function checkCerts() {
    checking = true;
    try {
      certs = await api.lb.certificates(true);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't check the certificates", "error");
    } finally {
      checking = false;
    }
  }

  async function saveCertSettings() {
    if (!certForm) return;
    savingCerts = true;
    certFormError = null;
    try {
      settings = await api.lb.updateSettings({
        acme_ca: certForm.acme_ca,
        acme_email: certForm.acme_email.trim(),
        dns_provider: certForm.dns_provider,
        ...(certForm.dns_token ? { dns_token: certForm.dns_token } : {}),
        dns_wildcards: certForm.dns_provider ? lines(certForm.dns_wildcards) : [],
        default_certificate_id: Number(certForm.default_id) || 0,
      });
      // Write-only: it's stored, and never shown again
      certForm.dns_token = "";
      toast("Certificate settings saved");
      await load();
    } catch (e) {
      certFormError = e instanceof ApiError ? e.message : "Couldn't save the settings";
    } finally {
      savingCerts = false;
    }
  }

  async function readFile(e: Event, field: "cert" | "key") {
    const f = (e.target as HTMLInputElement).files?.[0];
    if (f && upload) upload[field] = await f.text();
  }

  async function submitUpload() {
    if (!upload) return;
    uploading = true;
    uploadError = null;
    try {
      const c = await api.lb.uploadCertificate({ name: upload.name, cert_pem: upload.cert, key_pem: upload.key });
      upload = null;
      toast(`Uploaded ${c.name} for ${c.domains.join(", ")}`);
      await load();
    } catch (e) {
      uploadError = e instanceof ApiError ? e.message : "Couldn't upload the certificate";
    } finally {
      uploading = false;
    }
  }

  async function removeCert(id: number, name: string) {
    const ok = await confirmAction({
      title: `Delete certificate ${name}?`,
      message: certs?.default_certificate_id === id ? "It's the default certificate: hostnames it covers get certificates of their own again." : "Its key is deleted too.",
      confirmLabel: "Delete certificate",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.lb.deleteCertificate(id);
      toast(`Deleted certificate ${name}`);
      await load();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't delete the certificate", "error");
    }
  }

  const day = 86_400_000;
  function daysLeft(c: ServedCertificate | { not_after: string }) {
    return Math.floor((new Date(c.not_after).getTime() - Date.now()) / day);
  }
  // The alerts' rule (lb.ServedCertificate.Expiring): 14 days for uploaded
  // certificates, a sixth of their life for short-lived ACME ones
  function expiring(c: ServedCertificate) {
    let warn = 14 * day;
    const life = new Date(c.not_after).getTime() - new Date(c.not_before).getTime();
    if (!c.certificate_id && life > 0) warn = Math.min(warn, life / 6);
    return new Date(c.not_after).getTime() - Date.now() < warn;
  }
  const dateOf = (t: string) => new Date(t).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });

  const modeText: Record<string, string> = {
    off: "Off: NPM serves everything",
    live: "Live",
    paused: "Paused: route changes wait until you resume",
    reverted: "Reverted to an older config: route changes wait until you resume",
    safe: "Safe mode: only Docktrine's own routes are served",
  };
</script>

<header class="flex flex-wrap items-end justify-between gap-4 mb-8">
  <div>
    <h1 class="page-title">Routes</h1>
    <p class="text-muted-foreground mt-1.5">
      Which hostnames and gateway ports the load balancer sends where: apps' routes from their deploys, Docktrine's own, and custom routes to anything else.
    </p>
  </div>
  {#if manage}
    <div class="flex gap-2">
      <a href="#/routes/migrate" class="h-10 px-4 inline-flex items-center gap-2 rounded-md border border-input bg-card text-sm hover:bg-muted [&_svg]:size-4">
        <ArrowRightLeft /> Migrate from NPM
      </a>
      <Button onclick={() => openForm()}><Plus /> Add a route</Button>
    </div>
  {/if}
</header>

{#if error}
  <Alert>{error}</Alert>
{:else if !routes}
  <Loading />
{:else}
  {#if status}
    <div class="mb-6 flex flex-wrap items-center gap-x-6 gap-y-2 text-sm" data-testid="lb-status">
      <span><span class="text-muted-foreground">Load balancer:</span> <strong>{modeText[status.mode] ?? status.mode}</strong></span>
      <span><span class="text-muted-foreground">New deploys go to:</span> {status.router === "lb" ? "the load balancer" : "NPM"}</span>
      {#if status.npm}<span><span class="text-muted-foreground">NPM behind it at:</span> <span class="font-mono text-[13px]">{status.npm}</span></span>{/if}
      {#if status.firewall}<span><span class="text-muted-foreground">Gateway firewall:</span> {status.firewall}</span>{/if}
      {#if status.mode !== "off"}
        <span class={status.in_sync ? "text-success" : "text-warning"}>{status.in_sync ? "Running what the routes say" : "Not running what the routes say yet"}</span>
      {/if}
    </div>
    {#if status.mode === "paused" || status.mode === "reverted" || status.mode === "safe"}
      <Alert kind="warning" class="mb-6">
        <span class="flex-1">{modeText[status.mode]}.</span>
        <Button size="sm" variant="outline" onclick={resume}><Play /> Resume</Button>
      </Alert>
    {/if}
    {#if status.error}<Alert class="mb-6">{status.error}</Alert>{/if}
  {/if}

  <form class="mb-8 flex flex-wrap gap-2 items-center" onsubmit={(e) => { e.preventDefault(); test(); }}>
    <label for="test-url" class="text-sm font-medium">Test a URL</label>
    <input id="test-url" bind:value={testURL} class="input font-mono flex-1 min-w-[16rem]" placeholder="https://nas.example.com/photos, tcp://db.example.com:5432, udp://:27015" autocomplete="off" spellcheck="false" />
    {#if /^tcp:\/\//i.test(testURL.trim())}
      <label class="flex items-center gap-2 text-sm" title="Dial the backends from Docktrine and do the TLS handshake through the gateway"><input type="checkbox" bind:checked={testConnect} class="accent-[rgb(var(--brass))]" /> Connect</label>
    {/if}
    <Button variant="outline" type="submit" disabled={testing}>
      {#if testing}<LoaderCircle class="animate-spin" />{:else}<Search />{/if} Test
    </Button>
    {#if tested}
      <p class="basis-full text-sm" data-testid="test-result">
        {#if tested.route}
          <span class="font-mono">{tested.hostname}{tested.path}</span> → route <strong>{tested.route.name}</strong>
          ({sourceLabel[tested.route.source]}) → <span class="font-mono">{to(tested.route)}</span>.
          <span class="text-muted-foreground">Because: {tested.why}.</span>
        {:else}
          <span class="font-mono">{tested.hostname}{tested.path}</span>: {tested.why}.
        {/if}
      </p>
    {/if}
    {#if testedPort}
      <p class="basis-full text-sm" data-testid="test-result">
        <span class="font-mono">{testedPort.kind}/{testedPort.port}</span>{#if testedPort.sni}&nbsp;(SNI <span class="font-mono">{testedPort.sni}</span>){/if}{#if testedPort.route}
          → {#if !testedPort.matched}<span class="text-warning">not loaded:</span>{/if} route <strong>{testedPort.route.name}</strong>
          ({sourceLabel[testedPort.route.source]}) → <span class="font-mono">{to(testedPort.route)}</span>.
          <span class="text-muted-foreground">Because: {testedPort.why}.</span>
        {:else}: {testedPort.why}.{/if}
        {#if testedPort.connect}
          {#each testedPort.connect.backends ?? [] as b}
            <span class="block" data-testid="connect-backend">Backend <span class="font-mono">{b.address}</span>: {#if b.ok}<span class="text-success">connected</span> in {b.ms} ms{:else}<span class="text-destructive">{b.error}</span>{/if}</span>
          {/each}
          {#if testedPort.connect.certificate}
            {@const c = testedPort.connect.certificate}
            <span class="block" data-testid="connect-tls">TLS on port {c.port} as <span class="font-mono">{c.hostname}</span>: {#if c.missing}<span class="text-destructive">{c.error}</span>{:else}{c.names?.join(", ")}, issued by {c.issuer}, {daysLeft(c)}d left{/if}</span>
          {/if}
          {#if testedPort.connect.note}<span class="block text-muted-foreground">{testedPort.connect.note}</span>{/if}
        {/if}
      </p>
    {/if}
  </form>

  {#if routes.length === 0}
    <p class="text-sm text-muted-foreground">No routes yet. Apps get theirs when they're deployed through the load balancer.</p>
  {:else}
    <div class="riveted overflow-x-auto relative">
      <table class="w-full text-sm" data-testid="routes">
        <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
          <tr class="border-b">
            <th class="font-medium px-4 py-2.5">Route</th>
            <th class="font-medium px-3 py-2.5">Hostnames or port</th>
            <th class="font-medium px-3 py-2.5">Sends to</th>
            <th class="font-medium px-3 py-2.5">TLS</th>
            {#if certs}<th class="font-medium px-3 py-2.5">Certificate</th>{/if}
            <th class="font-medium px-3 py-2.5">State</th>
            <th class="px-3 py-2.5"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          {#each routes as r (r.id)}
            <tr class="border-b last:border-0 align-top">
              <td class="px-4 py-3">
                <span class="font-semibold">{r.name}</span>
                <span class="block text-[12px] text-muted-foreground">
                  {#if r.source === "generated" && r.app}
                    <a href="#/apps/{encodeURIComponent(r.app)}/{encodeURIComponent(r.env ?? '')}" class="text-link hover:underline">app {r.app}/{r.env}</a>
                  {:else}{sourceLabel[r.source]}{/if}
                </span>
              </td>
              <td class="px-3 py-3 font-mono text-[13px]">
                {#each targets(r) as t}<span class="block">{t}</span>{/each}
              </td>
              <td class="px-3 py-3 font-mono text-[13px] break-all">
                {to(r)}
                {#if policy(r)}<span class="block font-sans text-[12px] text-muted-foreground" data-testid="route-policy">{policy(r)}</span>{/if}
              </td>
              <td class="px-3 py-3 text-[13px]">{r.tls}</td>
              {#if certs}
                <td class="px-3 py-3 text-[13px] whitespace-nowrap" data-testid="cert-cell">
                  {#if r.tls === "none" || !r.enabled}<span class="text-muted-foreground">-</span>
                  {:else if r.tls === "passthrough"}<span class="text-muted-foreground" title="Passed through: the backend holds the certificate">the backend's</span>
                  {:else}
                    {#each r.hostnames ?? [] as h}
                      {@const c = served.get(h)}
                      <span class="block" title={c ? `${h}: ${c.missing ? c.error ?? "none yet" : `${c.issuer}, ${c.names?.join(", ")}`}, checked ${timeAgo(c.checked_at)}` : h}>
                        {#if !c}<span class="text-muted-foreground">not checked</span>
                        {:else if c.missing}<span class="text-destructive">none yet</span>
                        {:else}
                          <span class={expiring(c) ? "text-destructive" : ""}>{c.certificate_id ? "uploaded" : c.issuer}, {daysLeft(c)}d left</span>
                        {/if}
                      </span>
                    {/each}
                  {/if}
                </td>
              {/if}
              <td class="px-3 py-3 text-[13px] whitespace-nowrap" data-testid="route-state">
                {#if r.enabled}<span class="text-success">on</span>{:else}<span class="text-muted-foreground" title={isL4(r) ? "Off routes keep their port: no other route can take it" : "Imported routes stay off until their hostnames move"}>off</span>{/if}
                {#if portState(r)}
                  {@const ps = portState(r)!}
                  <span class="block {ps.state === 'open' ? 'text-muted-foreground' : ps.state === 'not loaded' || ps.state === 'unmanaged' ? 'text-warning' : 'text-destructive'}"
                    title={[ps.held_by ? `held by ${ps.held_by}` : "", ps.message ?? ""].filter(Boolean).join(": ")}>{portLabel[ps.state] ?? ps.state}</span>
                {/if}
              </td>
              <td class="px-3 py-2.5">
                {#if manage && (r.source === "custom" || r.source === "imported")}
                  <div class="flex items-center justify-end gap-1">
                    <Button size="icon" variant="ghost" class="h-8 w-8" title="{r.enabled ? 'Turn off' : 'Turn on'} {r.name}" aria-label="{r.enabled ? 'Turn off' : 'Turn on'} {r.name}" onclick={() => toggle(r)}><Power /></Button>
                    <Button size="icon" variant="ghost" class="h-8 w-8" title="Edit {r.name}" aria-label="Edit {r.name}" onclick={() => openForm(r)}><Pencil /></Button>
                    <Button size="icon" variant="ghost" class="h-8 w-8 hover:text-destructive" title="Delete {r.name}" aria-label="Delete {r.name}" onclick={() => remove(r)}><Trash2 /></Button>
                  </div>
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}

  {#if manage && certs && certForm}
    <section class="mt-10" data-testid="certificates">
      <div class="flex flex-wrap items-baseline justify-between gap-3 mb-3">
        <h2 class="section-title">Certificates</h2>
        <div class="flex gap-2">
          <Button size="sm" variant="outline" onclick={checkCerts} disabled={checking}>
            {#if checking}<LoaderCircle class="animate-spin" />{:else}<RefreshCw />{/if} Check now
          </Button>
          <Button size="sm" variant="outline" onclick={() => { upload = { name: "", cert: "", key: "" }; uploadError = null; }}><Upload /> Upload</Button>
        </div>
      </div>
      <p class="text-sm text-muted-foreground mb-3">
        Caddy gets a certificate for each hostname by itself. A default certificate (an uploaded wildcard, or one Caddy gets by DNS-01)
        covers many hostnames at once. You get an alert when one has less than 14 days left.
        {#if certs.served.length}Last checked {timeAgo(certs.served[0].checked_at)}.{/if}
      </p>
      {#if certs.uploaded.length}
        <div class="riveted overflow-x-auto relative mb-4">
          <table class="w-full text-sm" data-testid="uploaded">
            <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
              <tr class="border-b">
                <th class="font-medium px-4 py-2.5">Uploaded</th>
                <th class="font-medium px-3 py-2.5">Domains</th>
                <th class="font-medium px-3 py-2.5">Expires</th>
                <th class="px-3 py-2.5"><span class="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {#each certs.uploaded as c (c.id)}
                <tr class="border-b last:border-0 align-top">
                  <td class="px-4 py-2.5"><span class="font-semibold">{c.name}</span>
                    <span class="text-[12px] text-muted-foreground">#{c.id}{#if certs.default_certificate_id === c.id}, default{/if}</span></td>
                  <td class="px-3 py-2.5 font-mono text-[13px]">{c.domains.join(" ")}</td>
                  <td class="px-3 py-2.5 text-[13px] whitespace-nowrap {daysLeft({ not_after: c.expires_at }) < 14 ? 'text-destructive' : ''}">{dateOf(c.expires_at)}</td>
                  <td class="px-3 py-2 text-right">
                    <Button size="icon" variant="ghost" class="h-8 w-8 hover:text-destructive" title="Delete {c.name}" aria-label="Delete {c.name}" onclick={() => removeCert(c.id, c.name)}><Trash2 /></Button>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
      <form class="riveted px-4 sm:px-6 py-4 grid gap-4 sm:grid-cols-2" onsubmit={(e) => { e.preventDefault(); saveCertSettings(); }} data-testid="cert-settings">
        <div>
          <label class="label" for="c-ca">Certificate authority</label>
          <select id="c-ca" bind:value={certForm.acme_ca} class="input">
            <option value="production">Let's Encrypt (ZeroSSL as fallback)</option>
            <option value="staging">Let's Encrypt staging: untrusted, for trying things out</option>
          </select>
        </div>
        <div>
          <label class="label" for="c-email">ACME email</label>
          <input id="c-email" bind:value={certForm.acme_email} class="input" placeholder="ops@example.com" autocomplete="off" />
        </div>
        <div>
          <label class="label" for="c-default">Default certificate</label>
          <select id="c-default" bind:value={certForm.default_id} class="input">
            <option value={0}>{certForm.dns_provider && lines(certForm.dns_wildcards).length ? "The DNS-01 wildcards below" : "None"}</option>
            {#each certs.uploaded as c}<option value={c.id}>{c.name} ({c.domains.join(", ")})</option>{/each}
          </select>
        </div>
        <div>
          <label class="label" for="c-dns">DNS provider, for DNS-01 and wildcards</label>
          <select id="c-dns" bind:value={certForm.dns_provider} class="input">
            <option value="">None</option>
            <option value="cloudflare">Cloudflare</option>
          </select>
        </div>
        {#if certForm.dns_provider}
          <div>
            <label class="label" for="c-token">API token (Zone.DNS edit)</label>
            <input id="c-token" type="password" bind:value={certForm.dns_token} class="input font-mono" autocomplete="off"
              placeholder={settings?.dns_token_set && settings.dns_provider === certForm.dns_provider ? "Stored; type to replace" : ""} />
          </div>
          <div>
            <label class="label" for="c-wild">Wildcards to get by DNS-01 (optional)</label>
            <textarea id="c-wild" bind:value={certForm.dns_wildcards} class="input font-mono h-16 py-2" placeholder="*.apps.example.com" spellcheck="false"></textarea>
          </div>
        {/if}
        {#if certFormError}<div class="sm:col-span-2"><Alert>{certFormError}</Alert></div>{/if}
        <div class="sm:col-span-2 flex justify-end gap-2">
          <Button variant="outline" type="button" onclick={resetCertForm}>Reset</Button>
          <Button type="submit" disabled={savingCerts}>{#if savingCerts}<LoaderCircle class="animate-spin" />{/if} Save</Button>
        </div>
      </form>
    </section>
  {/if}

  {#if manage && settings}
    <section class="mt-10">
      <h2 class="section-title mb-3">Ports apps may take</h2>
      <p class="text-sm text-muted-foreground mb-3">
        Gateway ports an app's <code>docktrine.yaml</code> can ask for under <code>routes:</code>, for databases, game servers and
        anything else that isn't HTTP. Leave it empty and only custom routes open ports.
      </p>
      <form class="riveted px-4 sm:px-6 py-4 flex flex-wrap items-end gap-3" onsubmit={(e) => { e.preventDefault(); saveAppPorts(); }} data-testid="app-ports">
        <div class="grow min-w-48">
          <label class="label" for="app-ports">Ports and ranges</label>
          <input id="app-ports" bind:value={appPorts} class="input font-mono" placeholder="5432,6379,27000-27100" autocomplete="off" spellcheck="false" />
        </div>
        <Button type="submit" disabled={savingAppPorts}>{#if savingAppPorts}<LoaderCircle class="animate-spin" />{/if} Save</Button>
        {#if appPortsError}<div class="basis-full"><Alert>{appPortsError}</Alert></div>{/if}
      </form>
    </section>
  {/if}

  {#if manage && history.length}
    <section class="mt-10">
      <h2 class="section-title mb-3">History</h2>
      <p class="text-sm text-muted-foreground mb-3">Every config loaded into the load balancer. Revert loads an older one and pauses route changes until you resume.</p>
      <div class="riveted overflow-x-auto relative">
        <table class="w-full text-sm" data-testid="history">
          <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
            <tr class="border-b">
              <th class="font-medium px-4 py-2.5">Version</th>
              <th class="font-medium px-3 py-2.5">Cause</th>
              <th class="font-medium px-3 py-2.5">Result</th>
              <th class="font-medium px-3 py-2.5">When</th>
              <th class="px-3 py-2.5"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            {#each history as v, i (v.id)}
              <tr class="border-b last:border-0 align-top">
                <td class="px-4 py-2.5 font-mono">{v.id}{#if status?.pinned?.id === v.id} <span class="text-warning font-sans text-[12px]">(pinned)</span>{/if}</td>
                <td class="px-3 py-2.5 font-mono text-[13px]">{v.cause}</td>
                <td class="px-3 py-2.5 text-[13px]">
                  {#if v.accepted === true}<span class="text-success">accepted</span>
                  {:else if v.accepted === false}<span class="text-destructive" title={v.error}>refused</span>
                  {:else}<span class="text-muted-foreground" title={v.error}>no answer</span>{/if}
                </td>
                <td class="px-3 py-2.5 text-[13px] whitespace-nowrap" title={new Date(v.created_at).toLocaleString()}>{timeAgo(v.created_at)}</td>
                <td class="px-3 py-2">
                  <div class="flex items-center justify-end gap-1">
                    {#if history[i + 1]}
                      <Button size="sm" variant="ghost" onclick={() => diff(history[i + 1].id, v.id)}>Changes</Button>
                    {/if}
                    {#if v.accepted && i > 0}
                      <Button size="sm" variant="ghost" onclick={() => revert(v)}><Undo2 /> Revert</Button>
                    {/if}
                  </div>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>
  {/if}
{/if}

<Drawer open={!!compare} title={compare ? `Version ${compare.a} → ${compare.b}` : ""} subtitle="The lines that changed in the config" onclose={() => (compare = null)}>
  {#if compare}
    {#if compare.lines.length === 0}
      <p class="text-sm text-muted-foreground">The two configs are the same.</p>
    {:else}
      <pre class="text-[12px] leading-5 overflow-x-auto" data-testid="diff">{#each compare.lines as l}<span class="block {l.kind === '+' ? 'text-success bg-success/[0.07]' : l.kind === '-' ? 'text-destructive bg-destructive/[0.07]' : 'text-muted-foreground'}">{l.kind} {l.text}</span>{/each}</pre>
    {/if}
  {/if}
</Drawer>

<Drawer open={!!form} title={form?.id ? `Edit ${editing?.name}` : "Add a route"} subtitle="For anything that isn't a Docktrine app: a NAS, Home Assistant, a database, a game server" onclose={() => (form = null)}>
  {#if form}
    <form id="route-form" class="space-y-4" onsubmit={(e) => { e.preventDefault(); submit(); }} oninput={() => (plan = null)}>
      <div class="grid grid-cols-2 gap-3">
        <div>
          <label class="label" for="r-kind">Kind</label>
          <select id="r-kind" bind:value={form.kind} class="input" onchange={() => { if (form) { form.tls = form.kind === "http" ? "auto" : "none"; if (form.kind === "udp" && form.proxyProtocol === "v1") form.proxyProtocol = "off"; } }}>
            <option value="http">HTTP: by hostname</option>
            <option value="tcp">TCP: a port on the gateway</option>
            <option value="udp">UDP: a port on the gateway</option>
          </select>
        </div>
        {#if form.kind !== "http"}
          <div>
            <label class="label" for="r-port">Gateway port</label>
            <input id="r-port" type="number" min="1" max="65535" bind:value={form.listenPort} class="input font-mono" placeholder={form.kind === "tcp" ? "5432" : "27015"} />
          </div>
        {/if}
      </div>
      {#if form.kind !== "http"}
        <p class="text-[13px] text-muted-foreground -mt-1">
          The gateway opens the port in its own firewall while the route is on. A cloud provider's firewall in front of it is yours to open.
          {#if form.kind === "udp"}Every change to the load balancer (any route, a pause, a revert) starts UDP sessions again: clients are still answered, from a new source port.{/if}
        </p>
      {/if}
      {#if form.kind === "http" || (form.kind === "tcp" && form.tls !== "none")}
        <div>
          <label class="label" for="r-hosts">{form.kind === "tcp" ? "SNI hostnames" : "Hostnames"}</label>
          <textarea id="r-hosts" bind:value={form.hostnames} class="input font-mono h-20 py-2" placeholder={"nas.example.com\n*.lab.example.com"} spellcheck="false"></textarea>
        </div>
      {/if}
      <div>
        <label class="label" for="r-backends">Backends (host:port, one per line; host:port=3 weighs 3)</label>
        <textarea id="r-backends" bind:value={form.backends} class="input font-mono h-20 py-2" placeholder="192.168.1.20:5000" spellcheck="false"></textarea>
      </div>
      <fieldset class="space-y-3" data-testid="balancing">
        <legend class="label">Health checks and balancing</legend>
        <div class="grid grid-cols-2 gap-3">
          {#if form.kind === "http"}
            <div>
              <label class="label" for="r-health">Health check path</label>
              <input id="r-health" bind:value={form.healthPath} class="input font-mono" placeholder="None" spellcheck="false" />
            </div>
          {:else if form.kind === "tcp"}
            <div>
              <label class="flex items-center gap-2 text-sm h-full pt-5"><input type="checkbox" bind:checked={form.healthDial} class="accent-[rgb(var(--brass))]" /> Check each backend by dialing it</label>
            </div>
            {#if form.healthDial}
              <div>
                <label class="label" for="r-health-port">Dial this port instead</label>
                <input id="r-health-port" type="number" min="1" max="65535" bind:value={form.healthPort} class="input font-mono" placeholder="The backend's" />
              </div>
            {/if}
          {/if}
          <div>
            <label class="label" for="r-balance">Balance</label>
            <select id="r-balance" bind:value={form.balance} class="input">
              <option value="round_robin">Round robin</option>
              <option value="least_conn">Fewest connections</option>
              <option value="random_two">Better of two at random</option>
              <option value="first">First healthy (failover)</option>
            </select>
          </div>
          <div>
            <label class="label" for="r-sticky">Sticky sessions</label>
            <select id="r-sticky" bind:value={form.sticky} class="input">
              <option value="off">Off</option>
              {#if form.kind === "http"}<option value="cookie">By cookie</option>{/if}
              <option value="client_ip">By client address</option>
            </select>
          </div>
          {#if form.kind === "http"}
            <div>
              <label class="label" for="r-max">Requests in flight per backend</label>
              <input id="r-max" type="number" min="0" bind:value={form.maxRequests} class="input font-mono" placeholder="No limit" />
            </div>
          {/if}
        </div>
        <p class="text-[13px] text-muted-foreground">
          {#if form.kind === "udp"}A UDP backend can't be health checked: sending a datagram always succeeds.
          {:else}With any of these, a backend whose connections fail ({form.kind === "http" ? "3 times" : "once"} in 30 s) is left out for 30 s, and connections that never got through are tried on another backend{#if form.kind === "http"}, as are GET, HEAD and OPTIONS requests{/if}.
          {#if form.kind === "http" && form.healthPath.trim()}Each backend gets GET {form.healthPath.trim()} every {editing?.options.health?.interval ?? "2s"}: {editing?.options.health?.fall ?? 2} failures take it out, {editing?.options.health?.rise ?? 2} successes bring it back.{/if}{/if}
        </p>
      </fieldset>
      <div class="grid grid-cols-2 gap-3">
        <div>
          <label class="label" for="r-name">Name</label>
          <input id="r-name" bind:value={form.name} class="input" placeholder={form.kind === "http" ? "The first hostname" : `${form.kind}-${form.listenPort || "port"}`} />
        </div>
        {#if form.kind === "http"}
          <div>
            <label class="label" for="r-tls">TLS</label>
            <select id="r-tls" bind:value={form.tls} class="input">
              <option value="auto">Automatic certificate</option>
              <option value="none">None (plain HTTP)</option>
              {#each certs?.uploaded ?? [] as c}<option value="certificate:{c.id}">Uploaded: {c.name}</option>{/each}
              {#if form.tls.startsWith("certificate:") && !certs?.uploaded.some((c) => `certificate:${c.id}` === form?.tls)}<option value={form.tls}>{form.tls}</option>{/if}
            </select>
          </div>
        {:else if form.kind === "tcp"}
          <div>
            <label class="label" for="r-tls">TLS</label>
            <select id="r-tls" bind:value={form.tls} class="input">
              <option value="none">None: plain TCP</option>
              <option value="passthrough">Passthrough: the backend ends TLS</option>
              <option value="auto">Ended here: automatic certificate</option>
              {#each certs?.uploaded ?? [] as c}<option value="certificate:{c.id}">Ended here: uploaded {c.name}</option>{/each}
              {#if form.tls.startsWith("certificate:") && !certs?.uploaded.some((c) => `certificate:${c.id}` === form?.tls)}<option value={form.tls}>{form.tls}</option>{/if}
            </select>
          </div>
        {:else}
          <div>
            <label class="label" for="r-idle">Session idle timeout</label>
            <input id="r-idle" bind:value={form.idleTimeout} class="input font-mono" placeholder="60s" />
          </div>
        {/if}
      </div>
      {#if form.kind === "tcp" && form.tls !== "none"}
        <p class="text-[13px] text-muted-foreground -mt-1" data-testid="tls-note">
          {#if form.tls === "passthrough"}The connection stays encrypted to the backend, which holds the certificate; the gateway picks the route by the SNI hostnames.
          {:else}The gateway ends TLS and sends plain TCP to the backend.{#if form.tls === "auto"} Caddy gets the certificate over HTTP on port 80: the hostnames' DNS must point at the gateway.{/if}{/if}
          {#if Number(form.listenPort) === 443}On 443, these hostnames are matched before HTTP routes; a hostname can't be on both.{/if}
        </p>
        {#if terminates(form.tls)}
          <label class="flex items-center gap-2 text-sm"><input type="checkbox" bind:checked={form.postgres} class="accent-[rgb(var(--brass))]" /> The backend is Postgres (clients ask for TLS first; the route takes its port alone)</label>
        {/if}
      {/if}
      {#if form.kind !== "http"}
        <div>
          <label class="label" for="r-proxy">Visitor's address (PROXY protocol)</label>
          <select id="r-proxy" bind:value={form.proxyProtocol} class="input">
            <option value="off">Off: the backend sees the gateway's address</option>
            {#if form.kind === "tcp"}<option value="v1">v1 (text)</option>{/if}
            <option value="v2">v2 (binary)</option>
          </select>
          {#if form.proxyProtocol !== "off"}<p class="text-[13px] text-muted-foreground mt-1">Only for backends that expect it (nginx, HAProxy, Traefik, many mail and game servers): others read the header as garbage. Postgres, MySQL and Redis don't take it.</p>{/if}
        </div>
      {/if}
      {#if form.kind === "http"}
      <div>
        <label class="label" for="r-paths">Path prefixes (optional)</label>
        <textarea id="r-paths" bind:value={form.paths} class="input font-mono h-14 py-2" placeholder="Every path" spellcheck="false"></textarea>
      </div>
      <div class="grid grid-cols-2 gap-3">
        <div>
          <label class="label" for="r-user">Basic auth user (optional)</label>
          <input id="r-user" bind:value={form.authUser} class="input" autocomplete="off" />
        </div>
        <div>
          <label class="label" for="r-pass">Password</label>
          <input id="r-pass" type="password" bind:value={form.authPassword} class="input" autocomplete="new-password"
            placeholder={form.hadAuth ? "Unchanged" : ""} />
        </div>
      </div>
      {/if}
      <div>
        <label class="label" for="r-allow">Only from these addresses (optional)</label>
        <textarea id="r-allow" bind:value={form.allowIPs} class="input font-mono h-14 py-2" placeholder="192.168.1.0/24" spellcheck="false"></textarea>
      </div>
      <div class="flex flex-wrap gap-x-6 gap-y-2 text-sm">
        <label class="flex items-center gap-2"><input type="checkbox" bind:checked={form.enabled} class="accent-[rgb(var(--brass))]" /> Enabled</label>
        {#if form.kind === "http"}
          <label class="flex items-center gap-2"><input type="checkbox" bind:checked={form.websockets} class="accent-[rgb(var(--brass))]" /> WebSockets</label>
          <label class="flex items-center gap-2"><input type="checkbox" bind:checked={form.hsts} class="accent-[rgb(var(--brass))]" /> HSTS</label>
        {/if}
        <label class="flex items-center gap-2">Priority <input type="number" bind:value={form.priority} class="input h-8 w-20" /></label>
      </div>
      {#if formError}<Alert>{formError}</Alert>{/if}
      {#if plan}
        <Alert kind="success">
          <div data-testid="plan">
            {#if plan.action === "none"}Nothing changes.
            {:else}This {plan.action === "create" ? "creates" : "changes"} route <strong>{plan.route?.name}</strong>: {plan.route ? targets(plan.route).join(", ") : ""} → {plan.route ? to(plan.route) : ""}.{/if}
            {#if plan.certificates?.length}<br />Caddy requests certificates for {plan.certificates.join(", ")}.{/if}
            {#if plan.open_ports?.length}<br />The gateway opens {plan.open_ports.join(", ")} in its firewall.{/if}
            {#if plan.close_ports?.length}<br />The gateway closes {plan.close_ports.join(", ")}.{/if}
            {#if plan.route && !plan.route.enabled}<br />It's off: nothing is served until it's enabled.{/if}
          </div>
        </Alert>
      {/if}
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={() => (form = null)}>Cancel</Button>
      <Button type="submit" form="route-form" disabled={saving || plan?.action === "none"}>
        {#if saving}<LoaderCircle class="animate-spin" />{/if}
        {plan ? (form?.id ? "Save changes" : "Create route") : "Check"}
      </Button>
    </div>
  {/snippet}
</Drawer>

<Drawer open={!!upload} title="Upload a certificate" subtitle="For routes pinned to it, or as the default certificate. The key is stored encrypted and never shown again." onclose={() => (upload = null)}>
  {#if upload}
    <form id="upload-form" class="space-y-4" onsubmit={(e) => { e.preventDefault(); submitUpload(); }}>
      <div>
        <label class="label" for="u-name">Name</label>
        <input id="u-name" bind:value={upload.name} class="input" placeholder="Wildcard example.com" />
      </div>
      <div>
        <label class="label" for="u-cert">Certificate (PEM, the chain after it)</label>
        <textarea id="u-cert" bind:value={upload.cert} class="input font-mono text-[12px] h-28 py-2" placeholder="-----BEGIN CERTIFICATE-----" spellcheck="false"></textarea>
        <input type="file" accept=".pem,.crt,.cer" class="mt-1 text-[13px]" aria-label="Certificate file" onchange={(e) => readFile(e, "cert")} />
      </div>
      <div>
        <label class="label" for="u-key">Private key (PEM)</label>
        <textarea id="u-key" bind:value={upload.key} class="input font-mono text-[12px] h-28 py-2" placeholder="-----BEGIN PRIVATE KEY-----" spellcheck="false"></textarea>
        <input type="file" accept=".pem,.key" class="mt-1 text-[13px]" aria-label="Key file" onchange={(e) => readFile(e, "key")} />
      </div>
      {#if uploadError}<Alert>{uploadError}</Alert>{/if}
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={() => (upload = null)}>Cancel</Button>
      <Button type="submit" form="upload-form" disabled={uploading}>{#if uploading}<LoaderCircle class="animate-spin" />{/if} Upload</Button>
    </div>
  {/snippet}
</Drawer>
