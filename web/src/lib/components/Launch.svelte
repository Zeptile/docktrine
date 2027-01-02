<script lang="ts">
  import { onMount } from "svelte";
  import {
    api,
    ApiError,
    type Server,
    type Spec,
    type StackInfo,
    type ImageInfo,
    type Deployment,
    type Check,
    type PreflightRequest,
    type Preset,
    type Requirements,
    type BackupPolicy,
    type SecurityProfile,
    type RegistryTag,
  } from "$lib/api";
  import {
    isName,
    slugify,
    nameFromImage,
    nameFromRepo,
    parseRepo,
    splitCommand,
    joinCommand,
    isEnvKey,
    commonDomain,
    newRow,
    isRequired,
    fromHostname,
    describeRequirements,
    isPortRow,
    formatPortRow,
    parsePortRow,
    type VarRow,
    type PortRow,
  } from "$lib/launch";
  import { toast } from "$lib/toast";
  import { can } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import VariablesEditor from "./launch/VariablesEditor.svelte";
  import HostnamesInput from "./launch/HostnamesInput.svelte";
  import Preflight from "./launch/Preflight.svelte";
  import { Box, GitBranch, FileCode, X, LoaderCircle, CircleCheck, Rocket, HardDrive, MemoryStick, ExternalLink, Info, Plug } from "lucide-svelte";
  import AppIcon from "./ui/AppIcon.svelte";
  import ProfileForm from "./security/ProfileForm.svelte";
  import { envHref, tidy } from "$lib/security";
  import Limits from "./launch/Limits.svelte";
  import { describeLimits, fromResources, limitProblems, toResources, type LimitRow } from "$lib/resources";

  interface Props {
    // Both set: configure this existing environment instead of launching
    app?: string;
    env?: string;
    // A catalog entry to start from, as in #/launch/plausible
    preset?: string;
    // An image to start from, as in #/launch/image/<image>
    initialImage?: string;
  }

  let { app: editApp, env: editEnv, preset: presetId, initialImage }: Props = $props();
  const editing = !!(editApp && editEnv);

  type Kind = "image" | "git" | "compose";

  const kinds: { id: Kind; title: string; detail: string; Icon: typeof Box }[] = [
    { id: "image", title: "Container image", detail: "One container from a registry, like postgres:16", Icon: Box },
    { id: "git", title: "Compose from Git", detail: "A stack's repository, like getsentry/self-hosted", Icon: GitBranch },
    { id: "compose", title: "Paste compose", detail: "A docker-compose.yml you have at hand", Icon: FileCode },
  ];

  let kind = $state<Kind>("image");

  // Known apps, and the one the form started from
  let catalog = $state<Preset[]>([]);
  let preset = $state<Preset | null>(null);
  // Showing the whole catalog rather than just the chosen entry
  let browsing = $state(true);
  // What each hostname-following variable was last set to, so a value
  // someone typed over is left alone
  const followed = new Map<number, string>();

  // What to run
  let image = $state("");
  let repo = $state("");
  let ref = $state("");
  let composePath = $state("");
  let composeText = $state("");

  // What the server read about it
  let imageInfo = $state<ImageInfo | null>(null);
  let stack = $state<StackInfo | null>(null);
  let inspecting = $state(false);
  let inspectError = $state<string | null>(null);
  // Whatever source the current inspect result is for, to tell when it's stale
  let inspectedFor = $state("");

  // Where it runs
  let appName = $state("");
  let envName = $state("prod");
  let node = $state("");
  let nameTouched = false;

  // How it's reached
  let hostnames = $state<string[]>([]);
  let port = $state<number | null>(null);
  let service = $state("");
  let portTouched = false;
  let publish = $state<PortRow[]>([]);
  // Rows left entirely blank don't count
  let publishRows = $derived(publish.filter((r) => r.host.trim() || r.container.trim()));

  let rows = $state<VarRow[]>([]);

  // Stacks from Git: a command run on the server before the stack starts
  let setupCommand = $state("");
  let setupAlways = $state(false);
  let setupForce = $state(false);
  // Filled in from the repository rather than typed
  let setupSuggested = $state(false);
  let setupTouched = false;

  // When deploys back up the volumes first, and how many backups to keep;
  // the defaults are left out of the spec
  let backupBefore = $state<BackupPolicy>("setup");
  let backupKeep = $state<number | null>(null);

  // What its containers may do; a running app's own is filled in
  let security = $state.raw<SecurityProfile>({ profile: "default" });
  let securityBefore = $state.raw<SecurityProfile | null>(null);
  let showSecurity = $state(false);
  let sentSecurity = $derived(tidy(kind === "image" ? { ...security, services: undefined } : security));

  // The most memory and CPU it may use; a stack has a line per service
  let limits = $state<LimitRow[]>(fromResources(undefined, false));
  let resources = $derived(toResources(limits, kind !== "image"));

  // Image only
  let volumes = $state<{ source: string; target: string }[]>([]);
  let command = $state("");
  let healthcheck = $state("");
  let showAdvanced = $state(false);

  // Context
  let servers = $state<Server[]>([]);
  let existing = $state(new Set<string>());
  let domain = $state<string | null>(null);
  let routesHostnames = $state(true);
  let current = $state<Deployment | null>(null);
  // Images in the built-in registry, newest first, to pick from
  let ownImages = $state<RegistryTag[]>([]);
  let registryHost = $state("");

  let loaded = $state(false);
  let loadError = $state<string | null>(null);
  let submitting = $state(false);
  let submitError = $state<string | null>(null);
  let attempted = $state(false);

  // Whether the server can run it, checked as the form changes
  let checks = $state<Check[]>([]);
  let checking = $state(false);
  let launchAnyway = $state(false);
  let failedChecks = $derived(checks.filter((c) => c.status === "failed"));

  let sourceKey = $derived(
    kind === "image" ? `image:${image.trim()}` : kind === "git" ? `git:${repo.trim()}#${ref.trim()}:${composePath.trim()}` : `compose:${composeText}`
  );
  let stale = $derived(inspectedFor !== sourceKey);

  let stackServices = $derived(stack?.services ?? []);
  let exposedService = $derived(stackServices.find((s) => s.name === service));
  let published = $derived(
    stackServices.flatMap((s) => s.ports.filter((p) => p.published).map((p) => ({ service: s.name, port: p })))
  );
  // "$SENTRY_BIND" reads better as what it comes to, 9000
  function resolvePort(published: string): string {
    const m = published.match(/^\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?$/);
    if (!m) return published;
    const row = rows.find((r) => r.key === m[1]);
    return row?.value || row?.stack?.default || published;
  }
  // Variables the setup command reads, like $SENTRY_ADMIN_PASSWORD
  let setupVariables = $derived([...new Set([...setupCommand.matchAll(/\$\{?([A-Za-z_][A-Za-z0-9_]*)/g)].map((m) => m[1]))]);
  // Sentry's installer can't create the first user without asking for it
  let offerFirstUser = $derived(setupCommand.includes("--skip-user-creation") && !setupCommand.includes("createuser"));
  let suggestion = $derived(domain && isName(appName) ? `${appName}.${domain}` : null);
  let conflict = $derived(!editing && existing.has(`${appName}/${envName}`));
  let unmountedVolumes = $derived(
    (imageInfo?.volumes ?? []).filter((path) => !volumes.some((v) => v.target.trim() === path))
  );

  // The values variables will have, without secrets: published ports and
  // requirement conditions like COMPOSE_PROFILES depend on them
  let effectiveVariables = $derived.by(() => {
    const vars: Record<string, string> = {};
    for (const r of rows) {
      if (!r.key || r.secret) continue;
      const value = r.value || (r.stack?.has_default ? r.stack.default ?? "" : "");
      if (value) vars[r.key] = value;
    }
    return vars;
  });

  // What it needs of the server: what the stack says, like Sentry's install
  // script, else what its catalog entry says, with what compose reserves
  let requirements = $derived.by((): Requirements | undefined => {
    const own = kind !== "image" ? stack?.requirements : undefined;
    const known = preset?.kind === kind ? preset.requirements : undefined;
    if (!known || own?.variants?.length) return own;
    return { ...known, reserved_memory_mb: own?.reserved_memory_mb, reserved_cpus: own?.reserved_cpus };
  });

  // Variables like BASE_URL follow the first hostname until someone types
  // their own value
  $effect(() => {
    for (const r of rows) {
      const template = r.preset?.from_hostname;
      if (!template) continue;
      const next = fromHostname(template, hostnames);
      if (r.value === (followed.get(r.id) ?? "")) r.value = next;
      followed.set(r.id, next);
    }
  });

  // What the server has to have free: what the stack publishes, and what's
  // added here. The check is of TCP ports only
  let checkedPorts = $derived([
    ...published.map((p) => ({ service: p.service, published: p.port.published! })),
    ...publishRows
      .filter((r) => isPortRow(r) && !r.container.includes("/udp"))
      .map((r) => ({ service: (kind === "image" ? appName : service) || "the app", published: r.host.trim() })),
  ]);

  let preflightRequest = $derived.by((): PreflightRequest | null => {
    if (!node || !loaded) return null;
    // A stack is checked once it's been read, so its needs are known
    if (kind !== "image" && (!stack?.services || stale)) return null;
    return {
      node,
      app: appName,
      environment: envName,
      hostnames: hostnames.length ? [...hostnames] : undefined,
      requirements,
      ports: checkedPorts.length ? checkedPorts : undefined,
      variables: Object.keys(effectiveVariables).length ? effectiveVariables : undefined,
      stack: kind !== "image" || undefined,
      beyond: kind !== "image" ? stack?.beyond : undefined,
      sandbox: kind !== "image" ? stack?.sandbox : undefined,
      security: sentSecurity,
      resources: limitProblems(limits, kind !== "image").length ? undefined : resources,
      profiles: kind !== "image" ? Object.fromEntries((stack?.services ?? []).flatMap((s) => (s.profiles ? [[s.name, s.profiles]] : []))) : undefined,
    };
  });

  // A new failure needs its own decision to launch anyway
  $effect(() => {
    void failedChecks.map((c) => c.id + c.title).join();
    launchAnyway = false;
  });

  let problems = $derived.by(() => {
    const p: string[] = [];
    if (kind === "image" && !image.trim()) p.push("Name the image to run.");
    if (kind === "git" && !parseRepo(repo)) p.push("Give the repository's address.");
    if (kind === "compose" && !composeText.trim()) p.push("Paste the compose file.");
    if (kind !== "image" && (stale || !stack?.services) && !inspectError && (repo.trim() || composeText.trim()))
      p.push(kind === "git" ? "Read the repository first." : "Wait for the compose file to be read.");
    if (kind !== "image" && inspectError && !stale) p.push(kind === "git" ? "The repository couldn't be read." : "The compose file has a problem.");
    if (!isName(appName)) p.push("Give the app a name of lowercase letters, digits and dashes.");
    if (!isName(envName)) p.push("Give the environment a name of lowercase letters, digits and dashes.");
    if (!node) p.push("Pick a node.");
    if (conflict) p.push(`${appName}/${envName} already exists.`);
    if (hostnames.length && !port) p.push("Give the port the hostnames route to.");
    if (hostnames.length && kind !== "image" && !service) p.push("Pick the service the hostnames route to.");
    if (!publishRows.every(isPortRow)) p.push("Fix the published ports: a port on the node and one in the container.");
    if (publishRows.length && kind !== "image" && !service) p.push("Pick the service whose ports are published.");
    if (port !== null && (port < 1 || port > 65535)) p.push("The port must be between 1 and 65535.");
    const missing = rows.filter((r) => isRequired(r) && !r.value && !r.stored).map((r) => r.key);
    if (missing.length) p.push(`Set ${missing.join(", ")}.`);
    if (rows.some((r) => r.key && !isEnvKey(r.key))) p.push("Fix the variable names marked in red.");
    const keys = rows.map((r) => r.key).filter(Boolean);
    if (new Set(keys).size !== keys.length) p.push("A variable is set twice.");
    if (rows.some((r) => !r.key && r.value)) p.push("A variable has a value but no name.");
    if (volumes.some((v) => (v.source.trim() || v.target.trim()) && !validVolume(v))) p.push("Fix the volumes: a name or /host/path, and a /container/path.");
    if (kind === "git") {
      for (const name of setupVariables) {
        const row = rows.find((r) => r.key === name);
        if (row && !row.value && !row.stored && !row.stack?.has_default) p.push(`Set ${name}, which the setup command uses.`);
      }
    }
    p.push(...limitProblems(limits, kind !== "image"));
    if (backupKeep !== null && (backupKeep < 1 || backupKeep > 100 || !Number.isInteger(backupKeep)))
      p.push("Keep between 1 and 100 backups.");
    if (failedChecks.length && !launchAnyway)
      p.push(`${node} failed ${failedChecks.length === 1 ? "a check" : "checks"} below. Fix ${failedChecks.length === 1 ? "it" : "them"}, or launch anyway.`);
    return p;
  });

  function validVolume(v: { source: string; target: string }) {
    const source = v.source.trim();
    return (/^\//.test(source) || /^[a-zA-Z0-9][a-zA-Z0-9_.-]*$/.test(source)) && /^\//.test(v.target.trim());
  }

  onMount(async () => {
    try {
      const [serverList, apps, config, known] = await Promise.all([
        api.servers.list(),
        api.apps.list(),
        api.config(),
        // The form works without the catalog, so failing to load it isn't fatal
        editing ? Promise.resolve([]) : api.launch.catalog().catch(() => [] as Preset[]),
      ]);
      catalog = known;
      servers = serverList;
      existing = new Set(apps.map((a) => `${a.environment.app}/${a.environment.name}`));
      domain = commonDomain(apps.flatMap((a) => a.current_deployment?.spec?.hostnames ?? []));
      routesHostnames = config.routes_hostnames;
      registryHost = config.builtin_registry;
      node = (serverList.find((s) => s.is_default) ?? serverList[0])?.name ?? "";
      if (registryHost && $can("registry.pull")) {
        // Not needed to launch, so failing to load them isn't fatal
        api.registry.tags().then((t) => (ownImages = t)).catch(() => {});
      }
      if (editing) await loadExisting();
      else if (presetId) {
        const p = catalog.find((c) => c.id === presetId);
        if (p) applyPreset(p);
      } else if (initialImage) {
        pickImage(initialImage);
      }
      loaded = true;
    } catch (e) {
      loadError = e instanceof ApiError ? e.message : "Couldn't load what the form needs";
    }
  });

  // Fills the form from what runs now, so changing it is a redeploy
  async function loadExisting() {
    const [detail, stored] = await Promise.all([
      api.apps.get(editApp!, editEnv!),
      api.apps.secrets.list(editApp!, editEnv!),
    ]);
    const deps = detail.deployments;
    current = deps.find((d) => d.id === detail.environment.current_deployment_id) ?? deps[0] ?? null;
    const spec = current?.spec;
    appName = editApp!;
    envName = editEnv!;
    node = detail.environment.server;
    nameTouched = portTouched = true;
    if (!spec) return;

    hostnames = [...(spec.hostnames ?? [])];
    port = spec.port || null;
    publish = (spec.publish ?? []).map(parsePortRow);
    backupBefore = spec.backup?.before ?? "setup";
    backupKeep = spec.backup?.keep || null;
    // What a deploy that names none gets, which isn't always what runs
    security = securityBefore = detail.environment.security ?? spec.security ?? { profile: "docker" };
    limits = fromResources(spec.resources, !spec.image);
    const storedKeys = new Set(stored.map((s) => s.key));
    rows = [
      ...Object.entries(spec.env ?? {}).map(([key, value]) => newRow({ key, value })),
      ...(spec.secrets ?? []).map((key) => newRow({ key, secret: true, stored: storedKeys.has(key) })),
    ];

    if (spec.source) {
      kind = "git";
      setupTouched = true;
      setupCommand = spec.setup?.command ?? "";
      setupAlways = !!spec.setup?.always;
      repo = spec.source.repo;
      ref = spec.source.ref ?? "";
      composePath = spec.source.path ?? "";
      service = spec.expose?.service ?? "";
    } else if (spec.compose) {
      kind = "compose";
      composeText = spec.compose;
      service = spec.expose?.service ?? "";
    } else {
      kind = "image";
      image = spec.image ?? "";
      volumes = (spec.volumes ?? []).map((v) => {
        const i = v.indexOf(":");
        return { source: v.slice(0, i), target: v.slice(i + 1) };
      });
      command = spec.command?.length ? joinCommand(spec.command) : "";
      healthcheck = spec.healthcheck ?? "";
      showAdvanced = volumes.length > 0 || !!command || !!healthcheck;
    }
    inspect();
  }

  // One inspect at a time; a newer one makes older answers irrelevant
  let seq = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;

  // Starts from an image, such as one from the built-in registry
  function pickImage(ref: string) {
    kind = "image";
    image = ref;
    inspect();
  }

  function inspectSoon(delay = 700) {
    clearTimeout(timer);
    timer = setTimeout(inspect, delay);
  }

  async function inspect() {
    clearTimeout(timer);
    const key = sourceKey;
    const mine = ++seq;
    inspectError = null;

    if (kind === "image") {
      const ref = image.trim();
      if (!ref) return;
      if (!nameTouched) appName = nameFromImage(ref);
      inspecting = true;
      try {
        const info = await api.launch.inspectImage(ref);
        if (mine !== seq) return;
        imageInfo = info;
        if (!portTouched && info.port) port = info.port;
      } catch (e) {
        if (mine !== seq) return;
        imageInfo = null;
        inspectError = e instanceof ApiError ? e.message : "Couldn't read the image";
      }
    } else {
      let body: { source: { repo: string; ref?: string; path?: string } } | { compose: string };
      if (kind === "git") {
        const link = parseRepo(repo);
        if (!link) return;
        if (!nameTouched) appName = nameFromRepo(link.repo);
        body = { source: { repo: link.repo, ref: ref.trim() || undefined, path: composePath.trim() || undefined } };
      } else {
        if (!composeText.trim()) return;
        body = { compose: composeText };
      }
      inspecting = true;
      try {
        const info = await api.launch.inspectStack(body);
        if (mine !== seq) return;
        stack = info;
        if (info.services) {
          if (kind === "git" && !setupTouched) {
            setupCommand = info.setup ?? "";
            setupSuggested = !!info.setup;
          }
          if (!info.services.some((s) => s.name === service)) service = info.service ?? "";
          if (!portTouched && info.port) port = info.port;
          mergeStackVariables(info);
        }
      } catch (e) {
        if (mine !== seq) return;
        stack = null;
        inspectError = e instanceof ApiError ? e.message : "Couldn't read the stack";
      }
    }
    inspecting = false;
    inspectedFor = key;
  }

  // Rows for what the stack reads, keeping anything already typed
  function mergeStackVariables(info: StackInfo) {
    const vars = info.variables ?? [];
    const names = new Set(vars.map((v) => v.name));
    // Drop untouched rows of a previous read that the stack no longer has
    rows = rows.filter((r) => !r.stack || names.has(r.key) || r.value || r.stored);
    for (const r of rows) if (r.stack && !names.has(r.key)) r.stack = undefined;
    for (const v of vars) {
      const row = rows.find((r) => r.key === v.name);
      if (row) row.stack = v;
      else rows.push(newRow({ key: v.name, value: v.suggested ?? "", secret: !!v.secret, stack: v }));
    }
  }

  // Fills the form from a catalog entry. Everything stays editable; the
  // stack is still read, so the variables it has show up too.
  function applyPreset(p: Preset) {
    resetForm();
    preset = p;
    browsing = false;
    kind = p.kind;
    limits = fromResources(undefined, kind !== "image");
    appName = p.id;
    nameTouched = true;
    if (p.kind === "image") {
      image = p.image ?? "";
      port = p.port ?? null;
      volumes = (p.volumes ?? []).map((v) => {
        const i = v.indexOf(":");
        return { source: v.slice(0, i), target: v.slice(i + 1) };
      });
      healthcheck = p.healthcheck ?? "";
      showAdvanced = volumes.length > 0 || !!healthcheck;
    } else {
      if (p.kind === "git") {
        repo = p.source?.repo ?? "";
        ref = p.source?.ref ?? "";
        composePath = p.source?.path ?? "";
        if (p.setup) {
          setupCommand = p.setup;
          setupTouched = true;
        }
      } else {
        composeText = p.compose ?? "";
      }
      service = p.expose?.service ?? "";
      port = p.expose?.port ?? null;
    }
    portTouched = port !== null;
    rows = (p.variables ?? []).map((v) =>
      newRow({ key: v.name, value: v.value ?? "", secret: !!v.secret, preset: v })
    );
    inspect();
  }

  // Back to an empty form, keeping where it runs
  function resetForm() {
    preset = null;
    image = repo = ref = composePath = composeText = "";
    imageInfo = stack = null;
    inspectError = null;
    inspectedFor = "";
    appName = "";
    nameTouched = portTouched = setupTouched = false;
    port = null;
    service = "";
    publish = [];
    rows = [];
    followed.clear();
    setupCommand = "";
    setupAlways = setupForce = setupSuggested = false;
    volumes = [];
    command = healthcheck = "";
    showAdvanced = false;
    security = { profile: "default" };
    showSecurity = false;
    limits = fromResources(undefined, false);
  }

  function startBlank() {
    resetForm();
    kind = "image";
    browsing = true;
  }

  function chooseKind(k: Kind) {
    if (k === kind) return;
    // Another kind is no longer the catalog entry
    if (preset && preset.kind !== k) preset = null;
    kind = k;
    imageInfo = null;
    stack = null;
    inspectError = null;
    inspectedFor = "";
    // Variables read from the previous source don't apply to this one
    rows = rows.filter((r) => !r.stack || r.value);
    for (const r of rows) r.stack = undefined;
    if (!portTouched) port = null;
    service = "";
    security = { ...security, services: undefined };
    limits = fromResources(undefined, k !== "image");
    if (sourceKey.split(":").slice(1).join(":").trim()) inspect();
  }

  // People paste the browser's address, which may name a branch and a file
  function onRepoCommit() {
    const link = parseRepo(repo);
    if (!link) return;
    repo = link.repo;
    if (link.ref && !ref) ref = link.ref;
    if (link.path && !composePath) composePath = link.path;
    if (stale) inspect();
  }

  function selectService(name: string) {
    service = name;
    const svc = stackServices.find((s) => s.name === name);
    if (svc?.ports.length) port = svc.ports[0].target;
  }

  // Starts from the port the app is already known to listen on
  function addPort() {
    const known = port ? String(port) : "";
    publish.push({ host: publish.length ? "" : known, container: publish.length ? "" : known });
  }

  async function submit() {
    attempted = true;
    if (problems.length) return;
    submitting = true;
    submitError = null;

    const spec: Spec = {
      app: appName,
      environment: envName,
      node,
      origin: "ui",
      security: sentSecurity,
      resources,
    };
    const running = editing ? current?.spec : undefined;
    if (running) {
      // What the form doesn't show stays as it runs; without these, a
      // deploy from here would scale replicas back to one
      const { nodes, replicas, placement, health, drain, http, routes, healthcheck: check, private: shared, uses, host_ports } = running;
      Object.assign(spec, { nodes, replicas, placement, health, drain, http, routes, healthcheck: check, private: shared, uses, host_ports });
      if ((replicas ?? 0) > 1 || nodes?.length) spec.node = running.node;
      if (kind === "image") delete spec.healthcheck;
    }
    if (kind === "image") {
      spec.image = image.trim();
      const vols = volumes.filter((v) => v.source.trim() && v.target.trim()).map((v) => `${v.source.trim()}:${v.target.trim()}`);
      if (vols.length) spec.volumes = vols;
      const cmd = splitCommand(command);
      if (cmd.length) spec.command = cmd;
      if (healthcheck.trim()) spec.healthcheck = healthcheck.trim().startsWith("/") ? healthcheck.trim() : `/${healthcheck.trim()}`;
    } else if (kind === "git") {
      const link = parseRepo(repo)!;
      // No commit: deploying from the form takes the latest of the ref
      spec.source = { repo: link.repo, ref: ref.trim() || undefined, path: (composePath.trim() || stack?.compose_file) ?? undefined };
      if (setupCommand.trim()) {
        spec.setup = { command: setupCommand.trim(), always: setupAlways || undefined, force: setupForce || undefined };
      }
    } else {
      spec.compose = composeText;
    }
    if (backupBefore !== "setup" || backupKeep) {
      spec.backup = { before: backupBefore !== "setup" ? backupBefore : undefined, keep: backupKeep || undefined };
    }
    if (hostnames.length) {
      spec.hostnames = [...hostnames];
      spec.port = port ?? undefined;
      if (kind !== "image") spec.expose = { service, port: port! };
    } else if (kind === "image" && port) {
      spec.port = port;
    } else if (kind !== "image" && service && (port || publishRows.length)) {
      // Joins the docktrine network, so other containers on the server can
      // reach it by name, and a hostname added later routes to it
      spec.expose = { service, port: port ?? 0 };
    }
    if (publishRows.length) spec.publish = publishRows.map(formatPortRow);

    const env: Record<string, string> = {};
    const secretNames: string[] = [];
    const secretValues: Record<string, string> = {};
    for (const r of rows) {
      if (!r.key) continue;
      if (r.secret) {
        if (r.value) secretValues[r.key] = r.value;
        if (r.value || r.stored) secretNames.push(r.key);
      } else if (r.value !== "" || (!r.stack && !r.preset)) {
        // Blank stack and catalog variables are left to their defaults
        env[r.key] = r.value;
      }
    }
    if (Object.keys(env).length) spec.env = env;
    if (secretNames.length) spec.secrets = secretNames;

    try {
      if (Object.keys(secretValues).length) await api.apps.secrets.set(appName, envName, secretValues);
      const dep = await api.deployments.create(spec);
      toast(`${editing ? "Deploying changes to" : "Launching"} ${appName}/${envName}: deployment #${dep.id}`);
      location.hash = `#/apps/${encodeURIComponent(appName)}/${encodeURIComponent(envName)}`;
    } catch (e) {
      submitError = e instanceof ApiError ? e.message : "Couldn't start the deployment";
      submitting = false;
    }
  }

  // Adds a step that creates Sentry's first user from two variables
  function addFirstUser() {
    setupCommand =
      setupCommand.trimEnd() +
      '\ndocker compose run --rm web createuser --email "$SENTRY_ADMIN_EMAIL" --password "$SENTRY_ADMIN_PASSWORD" --superuser --no-input || echo "No user was created; it may exist already"';
    setupTouched = true;
    setupSuggested = false;
    if (!rows.some((r) => r.key === "SENTRY_ADMIN_EMAIL")) rows.push(newRow({ key: "SENTRY_ADMIN_EMAIL" }));
    if (!rows.some((r) => r.key === "SENTRY_ADMIN_PASSWORD")) rows.push(newRow({ key: "SENTRY_ADMIN_PASSWORD", secret: true }));
  }

  function describeSource(): string {
    if (kind === "image") return image.trim();
    if (kind === "git") {
      const link = parseRepo(repo);
      if (!link) return "";
      const name = link.repo.replace(/^https:\/\//, "");
      return ref.trim() ? `${name} at ${ref.trim()}` : name;
    }
    return "the pasted compose file";
  }
</script>

{#snippet section(n: number, title: string, intro: string | null, body: import("svelte").Snippet)}
  <section class="riveted px-6 sm:px-8 py-6">
    <h2 class="section-title flex items-baseline gap-3">
      <span class="nixie text-[13px]">{n}</span>{title}
    </h2>
    {#if intro}<p class="text-sm text-muted-foreground mt-1.5 max-w-2xl">{intro}</p>{/if}
    <div class="mt-5">{@render body()}</div>
  </section>
{/snippet}

{#snippet backupChoice(name: string, value: BackupPolicy, label: string, hint: string | null)}
  <label class="flex items-start gap-2.5">
    <input type="radio" name="backup-before" checked={backupBefore === value} onchange={() => (backupBefore = value)} class="mt-1 accent-[rgb(var(--brass))]" id="backup-{name}" />
    <span>
      {label}
      {#if hint}<span class="block hint mt-0.5">{hint}</span>{/if}
    </span>
  </label>
{/snippet}

{#snippet backups()}
  <fieldset>
    <legend class="label">Back up the volumes</legend>
    <div class="space-y-2 text-sm">
      {#if kind === "git"}
        {@render backupChoice("setup", "setup", "Before the setup command runs", "Its migrations can't be undone by rolling back; a backup is the way back.")}
        {@render backupChoice("upgrade", "upgrade", "Also before deploys that change the commit or an image", "Including a newer image behind a tag like latest.")}
        {@render backupChoice("never", "never", "Never on its own", null)}
      {:else}
        {@render backupChoice("upgrade", "upgrade", kind === "image" ? "Before deploys that change the image" : "Before deploys that change an image", "Including a newer image behind a tag like latest.")}
        {@render backupChoice("setup", "setup", "Only when you ask for one", null)}
      {/if}
    </div>
  </fieldset>
  <div class="mt-4 flex flex-wrap items-center gap-3">
    <label for="backup-keep" class="text-sm">Keep the last</label>
    <input id="backup-keep" type="number" min="1" max="100" bind:value={backupKeep} class="input font-mono h-9 w-20" placeholder="5" />
    <span class="text-sm">backups</span>
  </div>
  <p class="hint">
    The volumes are copied into compressed archives on {node || "the node"}{kind === "git" ? ", with the stack's directory" : ""},
    with the containers stopped so databases are copied whole. The newest backup that finished is never deleted on its own.
    Restore one from the environment's Backups tab.
  </p>
{/snippet}

{#snippet securityBody()}
  {#if !editing && !showSecurity}
    <p class="text-sm"><span class="font-medium">Default.</span> <span class="text-muted-foreground">No new privileges, so sudo is refused; no raw network access; up to 2048 processes. Nearly every image runs like this.</span></p>
    <button type="button" class="mt-2 text-sm font-medium text-link hover:underline underline-offset-2" onclick={() => (showSecurity = true)}>Choose something else</button>
  {:else}
    <div class="space-y-5">
      <ProfileForm bind:value={security} services={kind === "image" ? undefined : stackServices.map((s) => s.name)} />
      {#if editing && sentSecurity.profile === "strict" && securityBefore?.profile !== "strict"}
        <p class="hint">Trying it first is safer: a deploy doesn't watch it, and doesn't go back by itself later. <a class="text-link hover:underline" href={envHref(editApp!, editEnv!, "security/try")}>Try it</a></p>
      {/if}
    </div>
  {/if}
{/snippet}

{#snippet limitsBody()}
  {#if kind !== "image" && !stackServices.length && !limits.length}
    <p class="text-sm text-muted-foreground">{kind === "git" ? "Read the repository first, to pick its services." : "Paste the compose file first, to pick its services."}</p>
  {:else}
    <Limits bind:rows={limits} services={kind === "image" ? undefined : stackServices} />
  {/if}
{/snippet}

{#snippet inspectStatus()}
  {#if inspecting}
    <p class="hint flex items-center gap-1.5"><LoaderCircle class="w-3.5 h-3.5 animate-spin" /> Reading…</p>
  {:else if inspectError && !stale}
    <p class="hint text-destructive">{inspectError}</p>
  {:else if kind === "image" && imageInfo && !stale}
    <p class="hint flex items-start gap-1.5">
      <CircleCheck class="w-3.5 h-3.5 mt-[3px] text-success shrink-0" />
      <span>
        {imageInfo.ports.length ? `Listens on ${imageInfo.ports.join(", ")}.` : "Declares no ports."}
        {#if imageInfo.volumes.length}Keeps data in <span class="font-mono">{imageInfo.volumes.join(", ")}</span>.{/if}
        {#if imageInfo.healthcheck}Has its own health check.{/if}
      </span>
    </p>
  {:else if kind !== "image" && stack?.services && !stale}
    <p class="hint flex items-start gap-1.5">
      <CircleCheck class="w-3.5 h-3.5 mt-[3px] text-success shrink-0" />
      <span>
        {#if stack.compose_file}Read <span class="font-mono">{stack.compose_file}</span>{#if stack.commit}{" "}at <span class="font-mono">{stack.commit.slice(0, 7)}</span>{/if}:{:else}Read:{/if}
        {stack.services.length} {stack.services.length === 1 ? "service" : "services"},
        {stack.variables?.length ?? 0} {stack.variables?.length === 1 ? "variable" : "variables"}.
      </span>
    </p>
  {/if}
{/snippet}

{#if !$can("apps.deploy")}
  <Alert>Launching apps needs the deployer role.</Alert>
{:else if loadError}
  <Alert>{loadError}</Alert>
{:else if !loaded}
  <Loading label={editing ? `Loading ${editApp}/${editEnv}` : "Getting ready"} />
{:else}
  <header class="mb-8">
    {#if editing}
      <a href="#/apps/{encodeURIComponent(editApp!)}/{encodeURIComponent(editEnv!)}" class="engraved text-lg text-muted-foreground hover:text-brass">{editApp} / {editEnv}</a>
      <h1 class="page-title mt-0.5">Configure {editEnv}</h1>
      <p class="text-muted-foreground mt-1.5 max-w-2xl">
        Change what runs and how, then deploy the changes. The running version keeps serving until the new one is up.
      </p>
    {:else}
      <h1 class="page-title">Launch an app</h1>
      <p class="text-muted-foreground mt-1.5 max-w-2xl">
        Run a container image or a compose stack on one of your servers, without a repository of your own or a
        docktrine.yaml.
      </p>
    {/if}
  </header>

  {#if editing && current?.spec && current.spec.origin !== "ui"}
    <Alert kind="warning" class="mb-6">
      {editApp} was deployed with the CLI from its docktrine.yaml. Changes made here last until its next CLI deploy,
      which replaces them, so change docktrine.yaml too.
    </Alert>
  {/if}

  <form
    class="grid lg:grid-cols-[minmax(0,1fr)_20rem] gap-6 items-start"
    novalidate
    onsubmit={(e) => {
      e.preventDefault();
      submit();
    }}
  >
    <div class="space-y-6 min-w-0">
      {#if !editing && catalog.length}
        <section class="riveted px-6 sm:px-8 py-6" aria-labelledby="catalog-title">
          {#if browsing || !preset}
            <h2 id="catalog-title" class="section-title">Start from a known app</h2>
            <p class="text-sm text-muted-foreground mt-1.5 max-w-2xl">
              Each one fills the form below with a tested version and the settings it needs. You can change any of it.
            </p>
            <ul class="grid grid-cols-2 xl:grid-cols-3 gap-2 sm:gap-3 mt-5">
              {#each catalog as p (p.id)}
                {@const needs = describeRequirements(p.requirements)}
                <li class="flex">
                  <button
                    type="button"
                    onclick={() => applyPreset(p)}
                    aria-current={preset?.id === p.id}
                    class="w-full text-left rounded-md p-3 sm:p-4 border-2 transition-colors flex flex-col
                      {preset?.id === p.id ? 'border-brass bg-brass/[0.08]' : 'border-border bg-plate/40 hover:border-brass/50'}"
                  >
                    <span class="flex flex-wrap items-baseline justify-between gap-x-2">
                      <span class="flex items-center gap-2 font-semibold"><AppIcon app={p.id} image={p.image ?? ""} class="size-4 text-brass" />{p.name}</span>
                      <span class="font-mono text-[12px] text-muted-foreground shrink-0">{p.version}</span>
                    </span>
                    <span class="hidden sm:block text-[13px] text-muted-foreground mt-1 flex-1">{p.description}</span>
                    {#if needs}
                      <span class="flex items-start gap-1.5 text-[12px] text-muted-foreground mt-2 sm:mt-3">
                        <MemoryStick class="w-3.5 h-3.5 mt-px shrink-0" /><span class="min-w-0 break-words">{needs}</span>
                      </span>
                    {/if}
                  </button>
                </li>
              {/each}
            </ul>
            {#if preset}
              <button type="button" class="mt-4 text-sm font-medium text-link hover:underline underline-offset-2" onclick={() => (browsing = false)}>
                Keep {preset.name}
              </button>
            {/if}
          {:else}
            <div class="flex flex-wrap items-baseline gap-x-4 gap-y-1">
              <h2 id="catalog-title" class="section-title">{preset.name} <span class="font-mono text-[13px] text-muted-foreground font-normal">{preset.version}</span></h2>
              <a href={preset.homepage} target="_blank" rel="noreferrer" class="text-[13px] text-link hover:underline underline-offset-2 inline-flex items-center gap-1">
                {preset.homepage.replace(/^https:\/\//, "").replace(/\/$/, "")}<ExternalLink class="w-3 h-3" />
              </a>
              <span class="ml-auto flex gap-4 text-sm">
                <button type="button" class="font-medium text-link hover:underline underline-offset-2" onclick={() => (browsing = true)}>Pick another</button>
                <button type="button" class="font-medium text-muted-foreground hover:text-foreground" onclick={startBlank}>Start blank</button>
              </span>
            </div>
            <p class="text-sm text-muted-foreground mt-1.5 max-w-2xl">{preset.description}</p>
            {#if preset.notes?.length}
              <ul class="mt-4 space-y-2 text-sm max-w-2xl">
                {#each preset.notes as note}
                  <li class="flex gap-2"><Info class="w-4 h-4 mt-0.5 text-brass shrink-0" /><span>{note}</span></li>
                {/each}
              </ul>
            {/if}
          {/if}
        </section>
      {/if}

      {#snippet what()}
        {#if !editing}
          <div class="grid sm:grid-cols-3 gap-3 mb-6" role="radiogroup" aria-label="What to run">
            {#each kinds as k}
              <button
                type="button"
                role="radio"
                aria-checked={kind === k.id}
                onclick={() => chooseKind(k.id)}
                class="text-left rounded-md p-4 border-2 transition-colors
                  {kind === k.id ? 'border-brass bg-brass/[0.08]' : 'border-border bg-plate/40 hover:border-brass/50'}"
              >
                <k.Icon class="w-5 h-5 {kind === k.id ? 'text-brass' : 'text-muted-foreground'}" />
                <span class="block font-semibold mt-2">{k.title}</span>
                <span class="block text-[13px] text-muted-foreground mt-0.5">{k.detail}</span>
              </button>
            {/each}
          </div>
        {/if}

        {#if kind === "image"}
          <label for="image" class="label">Image</label>
          <input
            id="image"
            bind:value={image}
            oninput={() => inspectSoon()}
            onblur={() => stale && inspect()}
            class="input font-mono"
            placeholder="postgres:16, ghcr.io/owner/app:1.2"
            autocomplete="off"
            spellcheck="false"
            list={ownImages.length ? "registry-images" : undefined}
          />
          {#if ownImages.length}
            <datalist id="registry-images">
              {#each ownImages as t (t.image)}<option value={t.image}></option>{/each}
            </datalist>
          {/if}
          {@render inspectStatus()}
          {#if !inspectError || stale}
            <p class="hint">
              From Docker Hub or any registry.
              {#if registryHost}Your own images are at <span class="font-mono text-[12.5px]">{registryHost}</span>, the <a href="#/registry" class="text-link hover:underline">built-in registry</a>.{/if}
            </p>
          {/if}
          {#if ownImages.length}
            <div class="mt-3">
              <p class="text-[13px] text-muted-foreground mb-1.5">Recently pushed:</p>
              <div class="flex flex-wrap gap-1.5">
                {#each ownImages.slice(0, 6) as t (t.image)}
                  <button
                    type="button"
                    class="font-mono text-[12.5px] px-2 h-7 rounded-md border bg-card hover:bg-muted
                      {image.trim() === t.image ? 'border-brass text-foreground' : 'border-input text-foreground'}"
                    title="{t.image}, pushed {new Date(t.pushed_at).toLocaleString()} by {t.pushed_by}"
                    onclick={() => pickImage(t.image)}
                  >{t.repo}:{t.tag}</button>
                {/each}
              </div>
            </div>
          {/if}
        {:else if kind === "git"}
          <label for="repo" class="label">Repository</label>
          <div class="flex gap-2">
            <input
              id="repo"
              bind:value={repo}
              onblur={onRepoCommit}
              onkeydown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  onRepoCommit();
                }
              }}
              class="input font-mono flex-1"
              placeholder="https://github.com/getsentry/self-hosted"
              autocomplete="off"
              spellcheck="false"
            />
            <Button type="button" variant="outline" class="h-10" onclick={() => (onRepoCommit(), inspect())} disabled={!parseRepo(repo) || inspecting}>
              {stack && !stale ? "Read again" : "Read"}
            </Button>
          </div>
          {@render inspectStatus()}
          {#if !inspectError || stale}
            <p class="hint">A public repository with a compose file. Its other files, like configs it mounts, go to the node with it.</p>
          {/if}
          <div class="grid sm:grid-cols-2 gap-4 mt-4">
            <div>
              <label for="ref" class="label">Branch, tag or commit <span class="text-muted-foreground font-normal">(optional)</span></label>
              <input id="ref" bind:value={ref} onblur={() => stale && parseRepo(repo) && inspect()} class="input font-mono" placeholder="The default branch" autocomplete="off" spellcheck="false" />
            </div>
            <div>
              <label for="compose-path" class="label">Compose file <span class="text-muted-foreground font-normal">(optional)</span></label>
              {#if stack?.compose_files?.length && !stack.services}
                <select id="compose-path" class="input font-mono" bind:value={composePath} onchange={inspect}>
                  <option value="" disabled>Pick one</option>
                  {#each stack.compose_files as f}<option value={f}>{f}</option>{/each}
                </select>
                <p class="hint text-warning">There's no compose file at the root. Pick the one to run.</p>
              {:else}
                <input id="compose-path" bind:value={composePath} onblur={() => stale && parseRepo(repo) && inspect()} class="input font-mono" placeholder={stack?.compose_file ?? "Found at the root"} autocomplete="off" spellcheck="false" />
              {/if}
            </div>
          </div>
          {#if editing && current?.spec?.source?.commit}
            <p class="hint mt-3">
              Running <span class="font-mono">{current.spec.source.commit.slice(0, 7)}</span>. Deploying from here takes the latest of
              {ref.trim() || "the default branch"}; pin a tag or commit above to stay on one version.
            </p>
          {/if}
        {:else}
          <label for="compose-text" class="label">docker-compose.yml</label>
          <textarea
            id="compose-text"
            bind:value={composeText}
            oninput={() => inspectSoon(900)}
            rows="12"
            class="input h-auto py-2.5 font-mono text-[13px] leading-relaxed"
            placeholder={"services:\n  web:\n    image: nginx\n    ports: [\"80\"]"}
            spellcheck="false"
          ></textarea>
          {@render inspectStatus()}
          {#if !inspectError || stale}
            <p class="hint">Only the file goes to the node. A stack that mounts files next to it should come from Git instead.</p>
          {/if}
        {/if}
      {/snippet}
      {@render section(1, "What to run", null, what)}

      {#snippet where()}
        <div class="grid sm:grid-cols-3 gap-4">
          <div>
            <label for="app-name" class="label">App</label>
            <input
              id="app-name"
              bind:value={appName}
              oninput={() => ((nameTouched = true), (appName = appName.toLowerCase()))}
              onblur={() => (appName = slugify(appName))}
              disabled={editing}
              class="input font-mono {attempted && !isName(appName) ? 'border-destructive' : ''}"
              placeholder="my-app"
              autocomplete="off"
              spellcheck="false"
            />
          </div>
          <div>
            <label for="env-name" class="label">Environment</label>
            <input
              id="env-name"
              bind:value={envName}
              oninput={() => (envName = envName.toLowerCase())}
              onblur={() => (envName = slugify(envName))}
              disabled={editing}
              class="input font-mono {attempted && !isName(envName) ? 'border-destructive' : ''}"
              placeholder="prod"
              autocomplete="off"
              spellcheck="false"
            />
          </div>
          <div>
            <label for="node" class="label">Node</label>
            <select id="node" bind:value={node} class="input" disabled={editing}>
              {#each servers as s}<option value={s.name}>{s.name}</option>{/each}
            </select>
          </div>
        </div>
        {#if conflict}
          <Alert kind="warning" class="mt-4">
            {appName}/{envName} already exists.
            <a class="underline underline-offset-2 font-medium" href="#/apps/{encodeURIComponent(appName)}/{encodeURIComponent(envName)}/configure">Configure it</a>
            to change it, or pick another name.
          </Alert>
        {:else if editing}
          <p class="hint">To rename it or move it to another node, launch it again under the new name and destroy this one.</p>
        {:else}
          <p class="hint">It shows up as <span class="font-mono">{appName || "app"}/{envName || "env"}</span> among your apps.</p>
        {/if}
      {/snippet}
      {@render section(2, "Name and place", null, where)}

      {#snippet reach()}
        <label for="hostnames" class="label">Hostnames <span class="text-muted-foreground font-normal">(optional)</span></label>
        <HostnamesInput id="hostnames" bind:hostnames {suggestion} />
        {#if hostnames.length && !routesHostnames}
          <p class="hint text-warning">
            Docktrine's load balancer is off and Nginx Proxy Manager isn't configured, so the hostnames won't be set up on the gateway.
          </p>
        {:else if !hostnames.length}
          <p class="hint">
            {publishRows.length
              ? "Without one it's only reached through the ports published below."
              : `Without one it stays private: other containers on ${node || "the node"} can still reach it.`}
          </p>
        {/if}

        {#if kind === "image"}
          <div class="mt-5 max-w-56">
            <label for="port" class="label">Container port</label>
            <input
              id="port"
              type="number"
              min="1"
              max="65535"
              bind:value={port}
              oninput={() => (portTouched = true)}
              class="input font-mono {attempted && hostnames.length && !port ? 'border-destructive' : ''}"
              placeholder={imageInfo?.port ? String(imageInfo.port) : "8080"}
            />
          </div>
          <p class="hint">The port the app listens on inside the container; hostnames route to it.</p>
        {:else if hostnames.length || publish.length}
          <div class="mt-5 grid sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)] gap-4">
            <div>
              <label for="service" class="label">Service</label>
              <select
                id="service"
                value={service}
                onchange={(e) => selectService(e.currentTarget.value)}
                class="input {attempted && !service ? 'border-destructive' : ''}"
                disabled={!stackServices.length}
              >
                <option value="" disabled>{stackServices.length ? "Pick the front door" : "Read the stack first"}</option>
                {#each stackServices as s}
                  <option value={s.name}>{s.name}{s.ports.length ? ` (${s.ports.map((p) => p.target).join(", ")})` : ""}</option>
                {/each}
              </select>
            </div>
            <div>
              <label for="service-port" class="label">Port</label>
              <input
                id="service-port"
                type="number"
                min="1"
                max="65535"
                bind:value={port}
                oninput={() => (portTouched = true)}
                class="input font-mono {attempted && !port ? 'border-destructive' : ''}"
                list="service-ports"
              />
              <datalist id="service-ports">
                {#each exposedService?.ports ?? [] as p}<option value={p.target}></option>{/each}
              </datalist>
            </div>
          </div>
          <p class="hint">The service hostnames route to, usually the stack's web server or proxy, and the port it listens on inside its container.</p>
        {/if}

        <fieldset class="mt-5">
          <legend class="label">Ports on the node <span class="text-muted-foreground font-normal">(optional)</span></legend>
          {#if publish.length}
            <ul class="space-y-2 mb-2 max-w-md">
              {#each publish as r, i}
                {@const bad = attempted && (r.host.trim() || r.container.trim()) && !isPortRow(r)}
                <li class="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)_auto] gap-2 items-center">
                  <input bind:value={r.host} class="input font-mono h-9 {bad ? 'border-destructive' : ''}" placeholder="8080" aria-label="Port on the node" autocomplete="off" spellcheck="false" />
                  <span class="text-muted-foreground">→</span>
                  <input bind:value={r.container} class="input font-mono h-9 {bad ? 'border-destructive' : ''}" placeholder="Container port" aria-label="Port in the container" autocomplete="off" spellcheck="false" />
                  <button type="button" class="h-9 w-9 grid place-items-center rounded-md text-muted-foreground hover:text-foreground hover:bg-muted" aria-label="Remove port" onclick={() => publish.splice(i, 1)}>
                    <X class="w-4 h-4" />
                  </button>
                </li>
              {/each}
            </ul>
          {/if}
          <Button size="sm" type="button" variant="outline" onclick={addPort}><Plug /> Publish a port</Button>
          <p class="hint">
            Reach the app at {node || "the node"}'s address without a hostname, such as to try it out first. Anyone who can
            reach the node can use the port; write <span class="font-mono">127.0.0.1:8080</span> to keep it to the node itself.
            {#if kind === "image"}Redeploys stop the old container before starting the new one, so there's a short outage.{/if}
          </p>
        </fieldset>

        {#if kind !== "image" && published.length}
          <p class="hint mt-4">
            The stack also publishes
            {#each published as p, i}<span class="font-mono">{resolvePort(p.port.published!)}</span> ({p.service}){i < published.length - 1 ? ", " : ""}{/each}
            on {node}'s own network interfaces.
          </p>
        {/if}
      {/snippet}
      {@render section(3, "Hostnames and ports", null, reach)}

      {#snippet variables()}
        <VariablesEditor bind:rows fromStack={kind !== "image" && !!stack?.services} />
      {/snippet}
      {@render section(
        4,
        "Variables",
        kind === "image"
          ? "Environment variables for the container. The lock stores a value as an encrypted secret."
          : "What the stack reads from its environment and its .env file. Leave a value blank to keep its default; the lock stores it as an encrypted secret.",
        variables
      )}

      {#if kind === "git"}
        {#snippet setup()}
          <label for="setup-command" class="label">Setup command <span class="text-muted-foreground font-normal">(optional)</span></label>
          <textarea
            id="setup-command"
            bind:value={setupCommand}
            oninput={() => ((setupTouched = true), (setupSuggested = false))}
            rows={Math.min(8, Math.max(2, setupCommand.split("\n").reduce((n, line) => n + Math.ceil((line.length || 1) / 80), 0) + 1))}
            class="input h-auto py-2.5 font-mono text-[13px] leading-relaxed"
            placeholder="./install.sh"
            spellcheck="false"
          ></textarea>
          {#if setupSuggested && setupCommand}
            <p class="hint">
              Filled in from the repository's install script, with the options that keep it from stopping to ask questions.
            </p>
          {/if}
          <p class="hint">
            Runs in bash, in the stack's directory on {node || "the node"}, with Docker, docker compose and the variables
            above, and stops at the first command that fails. Its output appears in the deploy log. Install scripts can take
            a while; Sentry's takes 10 to 20 minutes the first time.
          </p>

          {#if offerFirstUser}
            <div class="mt-4 rounded-md bg-plate/60 px-4 py-3 text-sm">
              <p>This install skips creating the first user, so there'd be no one to sign in as.</p>
              <button type="button" class="mt-1.5 font-medium text-link hover:underline underline-offset-2" onclick={addFirstUser}>
                Also create the first user</button
              ><span class="text-muted-foreground">, from SENTRY_ADMIN_EMAIL and SENTRY_ADMIN_PASSWORD in Variables</span>
            </div>
          {/if}

          {#if setupCommand.trim()}
            <fieldset class="mt-5">
              <legend class="label">When it runs</legend>
              <div class="space-y-2 text-sm">
                <label class="flex items-start gap-2.5">
                  <input type="radio" name="setup-when" checked={!setupAlways} onchange={() => (setupAlways = false)} class="mt-1 accent-[rgb(var(--brass))]" />
                  <span>
                    On the first deploy, and whenever the stack's commit or this command changes
                    <span class="block hint mt-0.5">The usual for install scripts, which also handle upgrades.</span>
                  </span>
                </label>
                <label class="flex items-start gap-2.5">
                  <input type="radio" name="setup-when" checked={setupAlways} onchange={() => (setupAlways = true)} class="mt-1 accent-[rgb(var(--brass))]" />
                  <span>On every deploy</span>
                </label>
              </div>
            </fieldset>
            {#if editing && !setupAlways}
              <label class="flex items-start gap-2.5 text-sm mt-4">
                <input type="checkbox" bind:checked={setupForce} class="w-4 h-4 mt-0.5 accent-[rgb(var(--brass))]" />
                <span>Run it on this deploy too, even if nothing changed</span>
              </label>
            {/if}
          {/if}

          <div class="mt-6 pt-5 border-t">
            {@render backups()}
          </div>
        {/snippet}
        {@render section(5, "Setup", "Some stacks need a step before they start, like an install script that creates their configuration and migrates their database.", setup)}
      {/if}

      {#if kind === "image"}
        {#snippet advanced()}
          {#if unmountedVolumes.length}
            <Alert kind="warning" class="mb-5">
              <span>
                The image keeps data in <span class="font-mono">{unmountedVolumes.join(", ")}</span>, which is lost on every
                redeploy unless it's in a volume.
              </span>
              <span class="block mt-2">
                {#each unmountedVolumes as path}
                  <button
                    type="button"
                    class="mr-3 underline underline-offset-2 font-medium"
                    onclick={() => {
                      volumes.push({ source: slugify(path.split("/").filter(Boolean).pop() ?? "data") || "data", target: path });
                      showAdvanced = true;
                    }}
                  >
                    Keep {path} in a volume
                  </button>
                {/each}
              </span>
            </Alert>
          {/if}

          {#if !showAdvanced}
            <button type="button" class="text-sm font-medium text-link hover:underline underline-offset-2" onclick={() => (showAdvanced = true)}>
              Set volumes, the command or a health check
            </button>
          {:else}
            <fieldset>
              <legend class="label">Volumes</legend>
              {#if volumes.length}
                <ul class="space-y-2 mb-2">
                  {#each volumes as v, i}
                    <li class="grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1.5fr)_auto] gap-2 items-center">
                      <input bind:value={v.source} class="input font-mono h-9" placeholder="data or /srv/host/path" aria-label="Volume name or host path" spellcheck="false" />
                      <span class="text-muted-foreground">:</span>
                      <input bind:value={v.target} class="input font-mono h-9" placeholder="/path/in/container" aria-label="Path in the container" spellcheck="false" />
                      <button type="button" class="h-9 w-9 grid place-items-center rounded-md text-muted-foreground hover:text-foreground hover:bg-muted" aria-label="Remove volume" onclick={() => volumes.splice(i, 1)}>
                        <X class="w-4 h-4" />
                      </button>
                    </li>
                  {/each}
                </ul>
              {/if}
              <Button size="sm" type="button" variant="outline" onclick={() => volumes.push({ source: "", target: "" })}><HardDrive /> Add volume</Button>
              <p class="hint">
                A name like <span class="font-mono">data</span> is a volume kept across deploys (as
                <span class="font-mono">{appName || "app"}-{envName || "env"}-data</span>); a path starting with / is a directory on the node.
              </p>
            </fieldset>

            <div class="grid sm:grid-cols-2 gap-4 mt-5">
              <div>
                <label for="command" class="label">Command <span class="text-muted-foreground font-normal">(optional)</span></label>
                <input id="command" bind:value={command} class="input font-mono" placeholder="The image's own" autocomplete="off" spellcheck="false" />
              </div>
              <div>
                <label for="healthcheck" class="label">Health check path <span class="text-muted-foreground font-normal">(optional)</span></label>
                <input id="healthcheck" bind:value={healthcheck} class="input font-mono" placeholder="/healthz" autocomplete="off" spellcheck="false" />
              </div>
            </div>
            <p class="hint">
              With a health check, the new version takes traffic once the path answers on the container port; the image needs wget or curl.
              Without one, it has to stay up for 10 seconds.
            </p>
          {/if}
        {/snippet}
        {@render section(5, "Storage and startup", null, advanced)}
      {/if}

      {@render section(kind === "compose" ? 5 : 6, "Memory and CPU", "The most it may use, so that it can't starve what else runs on the node.", limitsBody)}

      {@render section(kind === "compose" ? 6 : 7, "Security", "What its containers may do.", securityBody)}

      {#if kind !== "git"}
        {@render section(kind === "image" ? 8 : 7, "Backups", null, backups)}
      {/if}
    </div>

    <!-- What will happen, and the button that makes it happen -->
    <aside class="lg:sticky lg:top-[calc(var(--header)+1.5rem)] riveted px-6 py-6">
      <h2 class="section-title">{editing ? "Deploy the changes" : "Ready to launch"}</h2>
      <dl class="mt-4 space-y-3 text-sm">
        <div>
          <dt class="text-[13px] text-muted-foreground">Runs</dt>
          {#if describeSource()}
            <dd class="font-mono text-[13px] break-words [overflow-wrap:anywhere] mt-0.5">{describeSource()}</dd>
          {:else}
            <dd class="mt-0.5 text-muted-foreground">{kind === "image" ? "No image chosen yet" : "No repository chosen yet"}</dd>
          {/if}
        </div>
        <div>
          <dt class="text-[13px] text-muted-foreground">As</dt>
          <dd class="mt-0.5">
            {#if appName && envName}
              <span class="engraved">{appName}/{envName}</span>
            {:else}
              <span class="text-muted-foreground">Not named yet</span>
            {/if}
            {#if node}on {node}{/if}
          </dd>
        </div>
        <div>
          <dt class="text-[13px] text-muted-foreground">Reached at</dt>
          <dd class="mt-0.5 break-all">
            {#if hostnames.length}
              {hostnames.join(", ")}{#if port}<span class="text-muted-foreground"> → {kind === "image" ? "" : `${service || "…"}:`}{port}</span>{/if}
            {:else if !publishRows.length}
              <span class="text-muted-foreground">Private, no hostnames</span>
            {/if}
            {#each publishRows as r}
              <span class="block">{node || "node"} port {r.host || "…"}<span class="text-muted-foreground"> → {r.container || "…"}</span></span>
            {/each}
          </dd>
        </div>
        {#if resources}
          <div>
            <dt class="text-[13px] text-muted-foreground">Uses at most</dt>
            {#if resources.services}
              {#each Object.entries(resources.services) as [name, own] (name)}<dd class="mt-0.5 [overflow-wrap:anywhere]">{name}: {describeLimits(own)}</dd>{/each}
            {:else}<dd class="mt-0.5">{describeLimits(resources)}</dd>{/if}
          </div>
        {/if}
        {#if kind === "git" && setupCommand.trim()}
          <div>
            <dt class="text-[13px] text-muted-foreground">First</dt>
            <dd class="font-mono text-[13px] mt-0.5 [overflow-wrap:anywhere]">{setupCommand.trim().split("\n")[0]}{setupCommand.trim().includes("\n") ? " …" : ""}</dd>
          </div>
        {/if}
        {#if rows.some((r) => r.secret && (r.value || r.stored))}
          {@const n = rows.filter((r) => r.secret && (r.value || r.stored)).length}
          <div>
            <dt class="text-[13px] text-muted-foreground">Secrets</dt>
            <dd class="mt-0.5">{n} stored encrypted</dd>
          </div>
        {/if}
      </dl>

      <Preflight request={preflightRequest} check={api.launch.preflight} bind:checks bind:checking />
      {#if failedChecks.length}
        <label class="flex items-start gap-2.5 text-sm mt-4">
          <input type="checkbox" bind:checked={launchAnyway} class="w-4 h-4 mt-0.5 accent-[rgb(var(--brass))]" />
          <span>Launch anyway <span class="block hint mt-0.5">It will likely fail, or run short of resources.</span></span>
        </label>
      {/if}

      {#if attempted && problems.length}
        <ul class="mt-5 space-y-1.5 text-sm text-destructive" role="alert">
          {#each problems as p}<li class="flex gap-2"><span aria-hidden="true">•</span>{p}</li>{/each}
        </ul>
      {/if}
      {#if submitError}
        <Alert class="mt-5">{submitError}</Alert>
      {/if}

      <Button type="submit" size="lg" class="w-full mt-6" disabled={submitting || inspecting}>
        {#if submitting}
          <LoaderCircle class="animate-spin" /> Starting…
        {:else}
          <Rocket /> {editing ? "Deploy changes" : "Launch"}
        {/if}
      </Button>
      <p class="hint text-center">You'll follow the deploy log next.</p>
    </aside>
  </form>
{/if}
