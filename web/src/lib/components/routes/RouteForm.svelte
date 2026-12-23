<script lang="ts">
  // Adding or editing a custom route in a drawer: where it listens, its
  // backends, TLS and access. Its load balancing has its own section in
  // the route's view (BalancingSection.svelte).
  import { api, ApiError, type LBRoute, type RoutePlan, type LBCertificates } from "$lib/api";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import { LoaderCircle } from "lucide-svelte";
  import RateLimitFields from "../firewall/RateLimitFields.svelte";
  import { fromRows, toRows, type LimitRow } from "../firewall/limits";
  import { isL4, terminates, lines, targets, to, backupProblem, inNetwork } from "./util";

  let { open, route, certs, closed = "", onclose, onsaved }: {
    open: boolean;
    // Editing this one; none adds a route
    route?: LBRoute;
    certs: LBCertificates | null;
    // The private network's CIDR, when this person may not route to it
    closed?: string;
    onclose: () => void;
    onsaved: (r?: LBRoute) => void;
  } = $props();

  type Form = {
    id?: number;
    name: string;
    kind: "http" | "tcp" | "udp";
    listenPort: string;
    idleTimeout: string;
    proxyProtocol: string;
    postgres: boolean;
    private: boolean;
    hostnames: string;
    backends: string;
    backups: string;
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
    limits: LimitRow[];
  };
  let form = $state<Form | null>(null);
  let editing = $state<LBRoute | null>(null);
  let plan = $state<RoutePlan | null>(null);
  let saving = $state(false);
  let formError = $state<string | null>(null);

  $effect(() => {
    if (open && !form) openForm(route);
    if (!open && form) form = null;
  });

  // The parent closes it, which clears the form
  const close = () => onclose();

  type Backends = LBRoute["backends"];
  // One per line: host:port, or host:port=weight
  const write = (bs: Backends = []) => bs.map((b) => ((b.weight ?? 1) > 1 ? `${b.address}=${b.weight}` : b.address)).join("\n");
  const read = (text: string, backup: boolean): Backends =>
    lines(text).map((line) => {
      const [address, w] = line.split("=");
      const weight = Number(w);
      return { address, ...(weight > 1 ? { weight } : {}), ...(backup ? { backup } : {}) };
    });
  const mains = (r?: LBRoute | null) => write(r?.backends.filter((b) => !b.backup));
  const spares = (r?: LBRoute | null) => write(r?.backends.filter((b) => b.backup));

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
      private: r?.options.private === true,
      hostnames: r?.hostnames?.join("\n") ?? "",
      backends: mains(r),
      backups: spares(r),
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
      limits: toRows(r?.options.rate_limits),
    };
  }

  function toRoute(f: Form): Partial<LBRoute> {
    // Keep the options the form doesn't show, balancing among them
    const options: LBRoute["options"] = { ...(editing?.options ?? {}) };
    options.allow_ips = lines(f.allowIPs);
    const l4 = isL4(f);
    if (l4) {
      // HTTP's options don't apply
      for (const k of ["websockets", "hsts", "basic_auth", "max_body_size", "response_timeout", "compression", "redirect", "rate_limits"]) delete options[k];
      options.idle_timeout = f.kind === "udp" && f.idleTimeout.trim() ? f.idleTimeout.trim() : undefined;
      options.proxy_protocol = f.proxyProtocol === "off" ? undefined : (f.proxyProtocol as "v1" | "v2");
      options.private = f.private || undefined;
      // Only a route that ends TLS takes these
      const ends = f.kind === "tcp" && terminates(f.tls);
      options.starttls = ends && f.postgres ? "postgres" : undefined;
      if (!ends) delete options.alpn;
    } else {
      options.websockets = f.websockets ? undefined : false;
      options.hsts = f.hsts ? undefined : false;
      const limits = fromRows(f.limits);
      // submit() stops at a row that doesn't add up
      options.rate_limits = typeof limits !== "string" && limits.length ? limits : undefined;
      options.basic_auth = f.authUser ? [{ username: f.authUser, password: f.authPassword || undefined }] : undefined;
      for (const k of ["proxy_protocol", "idle_timeout", "starttls", "alpn", "private"]) delete options[k];
    }
    // Balancing that the new kind can't take
    if (f.kind !== "http") {
      if (options.sticky === "cookie") delete options.sticky;
      delete options.max_requests;
      if (options.health?.path) delete options.health;
    }
    if (f.kind !== "tcp" && options.health && !options.health.path) delete options.health;
    if (f.kind === "udp") delete options.retries;
    else if (f.kind === "tcp" && options.retries) delete options.retries.methods;
    if (!options.health) delete options.close_if_unhealthy;
    const port = Number(f.listenPort) || 0;
    // tcp takes SNI names only with TLS; udp never
    const hostnames = f.kind === "udp" || (f.kind === "tcp" && f.tls === "none") ? [] : lines(f.hostnames);
    return {
      id: f.id,
      name: f.name.trim() || (l4 ? (port ? `${f.kind}-${port}` : "") : lines(f.hostnames)[0] || ""),
      kind: f.kind,
      listen_port: l4 ? port : undefined,
      hostnames,
      // Untouched, they keep the order they were saved in
      backends: editing && f.backends === mains(editing) && f.backups === spares(editing)
        ? editing.backends
        : [...read(f.backends, false), ...read(f.backups, true)],
      match: l4 ? {} : { ...(editing?.match ?? {}), path_prefixes: lines(f.paths) },
      tls: f.tls,
      enabled: f.enabled,
      priority: Number(f.priority) || 0,
      options,
    };
  }

  let problem = $derived(form ? backupProblem(toRoute(form) as LBRoute) : "");

  // A backend they may not route to. One given by name is only known to the
  // API: Check says so, before anything is saved
  let refused = $derived(form ? inNetwork(toRoute(form).backends ?? [], closed) : "");

  // First a dry run, shown in the form; then the same route for real
  async function submit() {
    if (!form || problem || refused) return;
    formError = null;
    const limits = form.kind === "http" ? fromRows(form.limits) : [];
    if (typeof limits === "string") {
      formError = limits;
      return;
    }
    saving = true;
    try {
      const dry = !plan;
      const p = await api.routes.save(toRoute(form), dry);
      if (dry) {
        plan = p;
      } else {
        toast(p.loaded ? `Route ${p.route?.name} is live` : `Route ${p.route?.name} saved; the load balancer will load it when it can`);
        onsaved(p.route);
      }
    } catch (e) {
      plan = null;
      formError = e instanceof ApiError ? e.message : "Couldn't save the route";
    } finally {
      saving = false;
    }
  }
</script>

<Drawer open={!!form} title={form?.id ? `Edit ${editing?.name}` : "Add a route"} subtitle="For anything that isn't a Docktrine app: a NAS, Home Assistant, a database, a game server" onclose={close}>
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
        <textarea id="r-backends" bind:value={form.backends} class="input font-mono h-20 py-2" placeholder="192.168.1.20:5000" spellcheck="false" aria-describedby={refused ? "r-refused" : undefined}></textarea>
        <div aria-live="polite">
          {#if refused}<p id="r-refused" class="text-[13px] mt-1 text-warning" data-testid="network-note"><span class="font-mono">{refused}</span> is on the WireGuard network, and routing there needs the <code>network.route</code> permission, which you don't have.</p>{/if}
        </div>
      </div>
      {#if form.kind !== "udp" || form.backups.trim()}
        <div>
          <label class="label" for="r-backups">Backup backends (optional)</label>
          <textarea id="r-backups" bind:value={form.backups} class="input font-mono h-14 py-2" placeholder="None" spellcheck="false" aria-describedby="r-backups-note"></textarea>
          <p id="r-backups-note" class="text-[13px] mt-1 {problem ? 'text-warning' : 'text-muted-foreground'}" aria-live="polite" data-testid="backups-note">
            {#if problem}{problem}{#if editing && (editing.options.balance || editing.options.sticky)} Policies and sticky sessions are under Load balancing in the route's view.{/if}
            {:else}Used only when every backend above is down.{/if}
          </p>
        </div>
      {/if}
      {#if !form.id && form.kind !== "udp"}
        <p class="text-[13px] text-muted-foreground">Health checks, balancing and sticky sessions are set in the route's view once it exists.</p>
      {/if}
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
        <label class="flex items-center gap-2 text-sm"><input type="checkbox" bind:checked={form.private} class="accent-[rgb(var(--brass))]" /> Private: only on the WireGuard network, at the gateway's private address; the port stays closed to the internet</label>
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
      <fieldset>
        <legend class="label">Rate limits (optional)</legend>
        <RateLimitFields bind:rows={form.limits} onchange={() => (plan = null)} />
      </fieldset>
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
            {#if plan.warning && (plan.route?.backends.some((b) => b.backup) || plan.route?.options.rate_limits?.length)}<br />Note: {plan.warning}.{/if}
            {#if plan.route && !plan.route.enabled}<br />It's off: nothing is served until it's enabled.{/if}
          </div>
        </Alert>
      {/if}
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={close}>Cancel</Button>
      <Button type="submit" form="route-form" disabled={saving || !!problem || !!refused || plan?.action === "none"}>
        {#if saving}<LoaderCircle class="animate-spin" />{/if}
        {plan ? (form?.id ? "Save changes" : "Create route") : "Check"}
      </Button>
    </div>
  {/snippet}
</Drawer>
