<script lang="ts">
  import { onDestroy } from "svelte";
  import {
    api,
    ApiError,
    type ImportItem,
    type ImportMode,
    type ImportPlan,
    type ImportRun,
    type ImportSelection,
  } from "$lib/api";
  import { canEverywhere } from "$lib/session";
  import Alert from "./ui/Alert.svelte";
  import Button from "./ui/Button.svelte";
  import {
    ArrowLeft,
    CircleCheck,
    CircleX,
    Database,
    FolderOpen,
    Globe,
    Info,
    KeyRound,
    LoaderCircle,
    Import as ImportIcon,
    PlugZap,
    ShieldCheck,
    TriangleAlert,
  } from "lucide-svelte";
  import AppIcon from "./ui/AppIcon.svelte";

  type Step = "connect" | "review" | "apply";

  // What the person chose for one ready item
  interface Choice {
    include: boolean;
    app: string;
    environment: string;
    mode: ImportMode;
    // Hostnames the plan routes that stay routed
    hosts: Record<string, boolean>;
    // Variables, and whether each is stored as a secret
    secrets: Record<string, boolean>;
  }

  let step = $state<Step>("connect");
  let url = $state("");
  let token = $state("");
  let insecure = $state(false);
  let reading = $state(false);
  let error = $state("");

  let plan = $state<ImportPlan | null>(null);
  let choices = $state<Record<string, Choice>>({});
  let skipBackup = $state(false);
  let applying = $state(false);
  let run = $state<ImportRun | null>(null);
  let timer: ReturnType<typeof setTimeout> | undefined;

  onDestroy(() => clearTimeout(timer));

  let ready = $derived(plan?.items.filter((i) => i.status === "ready") ?? []);
  let imported = $derived(plan?.items.filter((i) => i.status === "imported") ?? []);
  let refused = $derived(
    (plan?.items.filter((i) => i.status === "refused") ?? []).sort((a, b) => a.name.localeCompare(b.name))
  );
  let picked = $derived(ready.filter((i) => choices[i.key]?.include));
  let redeploys = $derived(picked.filter((i) => choices[i.key].mode === "redeploy"));
  let keptVolumes = $derived(picked.reduce((n, i) => n + (i.volumes?.filter((v) => !v.anonymous).length ?? 0), 0));

  // Two items can't become the same environment
  let clash = $derived.by(() => {
    const seen = new Set<string>();
    for (const i of picked) {
      const c = choices[i.key];
      const name = `${c.app}/${c.environment}`;
      if (seen.has(name)) return name;
      seen.add(name);
    }
    return "";
  });
  let badName = $derived(
    picked.find((i) => !/^[a-z0-9][a-z0-9-]*$/.test(choices[i.key].app) || !/^[a-z0-9][a-z0-9-]*$/.test(choices[i.key].environment))
  );

  function variables(item: ImportItem): string[] {
    const keys = new Set([...(item.secret_keys ?? []), ...Object.keys(item.spec?.env ?? {})]);
    return [...keys].sort();
  }

  async function connect(e: Event) {
    e.preventDefault();
    error = "";
    if (!url.trim() || !token.trim()) {
      error = "Enter Portainer's address and an access token.";
      return;
    }
    reading = true;
    try {
      plan = await api.imports.analyze({ url: url.trim(), token: token.trim(), insecure });
      // The server has what it needs; the token isn't kept here either
      token = "";
      const next: Record<string, Choice> = {};
      for (const i of plan.items) {
        if (i.status !== "ready") continue;
        next[i.key] = {
          include: true,
          app: i.app,
          environment: i.environment,
          mode: "adopt",
          hosts: Object.fromEntries((i.hostnames ?? []).filter((h) => h.used).map((h) => [h.host, true])),
          secrets: Object.fromEntries(variables(i).map((k) => [k, (i.secret_keys ?? []).includes(k)])),
        };
      }
      choices = next;
      step = "review";
    } catch (err) {
      error = err instanceof ApiError ? err.message : String(err);
    } finally {
      reading = false;
    }
  }

  function selection(i: ImportItem): ImportSelection {
    const c = choices[i.key];
    const s: ImportSelection = { key: i.key, mode: c.mode };
    if (c.app !== i.app) s.app = c.app;
    if (c.environment !== i.environment) s.environment = c.environment;
    const hosts = Object.entries(c.hosts);
    if (hosts.some(([, on]) => !on)) s.hostnames = hosts.filter(([, on]) => on).map(([h]) => h);
    const secret = Object.entries(c.secrets).filter(([, on]) => on).map(([k]) => k).sort();
    if (secret.join() !== [...(i.secret_keys ?? [])].sort().join()) s.secret_keys = secret;
    return s;
  }

  async function apply() {
    if (!plan || !picked.length || clash || badName) return;
    error = "";
    applying = true;
    try {
      run = await api.imports.apply({ plan_id: plan.id, items: picked.map(selection), skip_backup: skipBackup });
      step = "apply";
      poll();
    } catch (err) {
      error = err instanceof ApiError ? err.message : String(err);
    } finally {
      applying = false;
    }
  }

  function poll() {
    clearTimeout(timer);
    if (!run || run.status !== "running") return;
    timer = setTimeout(async () => {
      try {
        run = await api.imports.run(run!.id);
      } catch (err) {
        error = err instanceof ApiError ? err.message : String(err);
      }
      poll();
    }, 1500);
  }

  function startOver() {
    clearTimeout(timer);
    plan = null;
    run = null;
    choices = {};
    skipBackup = false;
    error = "";
    step = "connect";
  }

  const runStatus: Record<string, string> = {
    pending: "Waiting",
    checking: "Checking it still runs as planned",
    adopting: "Taking over",
    backing_up: "Backing up the volumes",
    deploying: "Redeploying",
    done: "Imported",
    failed: "Failed",
  };

  const steps: { id: Step; label: string }[] = [
    { id: "connect", label: "Connect" },
    { id: "review", label: "Review" },
    { id: "apply", label: "Import" },
  ];
</script>

{#snippet listing(Icon: typeof Info, cls: string, lines: string[])}
  <ul class="space-y-1.5 text-sm">
    {#each lines as line}
      <li class="flex gap-2"><Icon class="w-4 h-4 mt-0.5 shrink-0 {cls}" /><span>{line}</span></li>
    {/each}
  </ul>
{/snippet}

{#if !$canEverywhere("import.run")}
  <Alert>Importing from Portainer needs the admin role on every server.</Alert>
{:else}
  <header class="mb-8">
    <a href="#/apps" class="text-sm text-muted-foreground hover:text-brass inline-flex items-center gap-1"><ArrowLeft class="w-3.5 h-3.5" /> Apps</a>
    <h1 class="page-title mt-1">Import from Portainer</h1>
    <p class="text-muted-foreground mt-1.5 max-w-2xl">
      Take over the stacks and containers Portainer runs, without stopping them or touching their data. Nothing
      changes until you've reviewed the plan and pressed Import.
    </p>
    <ol class="flex gap-6 mt-5 text-sm" aria-label="Steps">
      {#each steps as s, n}
        {@const at = steps.findIndex((x) => x.id === step)}
        <li class="flex items-center gap-2 {n === at ? 'text-foreground font-semibold' : 'text-muted-foreground'}" aria-current={n === at ? "step" : undefined}>
          <span class="w-6 h-6 rounded-full grid place-items-center text-[12px] border-2 {n < at ? 'border-success text-success' : n === at ? 'border-brass text-brass' : 'border-border'}">{n + 1}</span>
          {s.label}
        </li>
      {/each}
    </ol>
  </header>

  {#if step === "connect"}
    <form class="grid lg:grid-cols-[minmax(0,1fr)_20rem] gap-6 items-start" onsubmit={connect} novalidate>
      <section class="riveted px-6 sm:px-8 py-6 space-y-5">
        <h2 class="section-title">Connect to Portainer</h2>
        <div>
          <label for="pt-url" class="label">Address</label>
          <input id="pt-url" class="input font-mono" placeholder="https://portainer.example.com:9443" bind:value={url} autocomplete="url" />
        </div>
        <div>
          <label for="pt-token" class="label">Access token</label>
          <input id="pt-token" class="input font-mono" type="password" placeholder="ptr_…" bind:value={token} autocomplete="off" />
          <p class="hint">An administrator's token, from My account → Access tokens in Portainer. Docktrine uses it to read, never to change anything, and doesn't keep it.</p>
        </div>
        <label class="flex items-start gap-2.5 text-sm">
          <input type="checkbox" bind:checked={insecure} class="w-4 h-4 mt-0.5 accent-[rgb(var(--brass))]" />
          <span>Accept a self-signed certificate <span class="block hint mt-0.5">Portainer's default HTTPS certificate is self-signed.</span></span>
        </label>
        {#if error}<Alert>{error}</Alert>{/if}
        <Button type="submit" disabled={reading}>
          {#if reading}<LoaderCircle class="animate-spin" /> Reading Portainer…{:else}<PlugZap /> Read Portainer{/if}
        </Button>
      </section>
      <aside class="riveted px-6 py-6 text-sm space-y-3">
        <h2 class="section-title">What stays safe</h2>
        {@render listing(ShieldCheck, "text-success", [
          "Volumes are never removed, recreated or renamed. Stacks keep their compose project, so their volumes stay theirs.",
          "Taking over restarts nothing. Redeploying right away is your choice, per item, and backs up the volumes first.",
          "Portainer is left as it is. Stacks there keep working until you remove Portainer.",
        ])}
      </aside>
    </form>
  {:else if step === "review" && plan}
    <div class="grid lg:grid-cols-[minmax(0,1fr)_20rem] gap-6 items-start">
      <div class="space-y-6 min-w-0">
        <section class="riveted px-6 sm:px-8 py-6">
          <h2 class="section-title">Portainer {plan.source.version}</h2>
          <p class="text-sm text-muted-foreground mt-1 font-mono break-all">{plan.source.url}</p>
          <ul class="mt-4 space-y-2 text-sm">
            {#each plan.endpoints as e (e.id)}
              <li class="flex gap-2">
                {#if e.server}
                  <CircleCheck class="w-4 h-4 mt-0.5 text-success shrink-0" />
                  <span>Environment <span class="font-semibold">{e.name}</span> ({e.type}) is the node <span class="engraved">{e.server}</span>, matched by {e.matched_by}.</span>
                {:else}
                  <CircleX class="w-4 h-4 mt-0.5 text-destructive shrink-0" />
                  <span>Environment <span class="font-semibold">{e.name}</span> ({e.type}): {e.problem}</span>
                {/if}
              </li>
              {#each e.notes ?? [] as n}
                <li class="flex gap-2 pl-6 text-muted-foreground"><Info class="w-4 h-4 mt-0.5 shrink-0" />{n}</li>
              {/each}
            {/each}
          </ul>
        </section>

        {#if ready.length}
          <h2 class="section-title">Ready to import <span class="text-muted-foreground font-normal text-base">{ready.length}</span></h2>
        {/if}
        {#each ready as item (item.key)}
          {@const c = choices[item.key]}
          <section class="riveted px-6 sm:px-8 py-6 {c.include ? '' : 'opacity-60'}" aria-labelledby="item-{item.key}">
            <div class="flex flex-wrap items-start gap-3">
              <label class="flex items-center gap-2.5 min-w-0">
                <input type="checkbox" bind:checked={c.include} class="w-4 h-4 accent-[rgb(var(--brass))]" aria-label="Import {item.name}" />
                <AppIcon app={item.name} image={(item.containers ?? []).map((x) => x.image).join(",")} class="size-4 text-brass" />
                <span id="item-{item.key}" class="font-semibold break-all">{item.name}</span>
              </label>
              <span class="text-[13px] text-muted-foreground mt-px">{item.kind} on {item.server}{#if item.kind === "stack"}, compose project <span class="font-mono">{item.project}</span>{/if}</span>
            </div>

            {#if c.include}
              <div class="grid sm:grid-cols-[1fr_1fr_auto] gap-3 mt-5">
                <div>
                  <label for="app-{item.key}" class="label">App</label>
                  <input id="app-{item.key}" class="input" bind:value={c.app} />
                </div>
                <div>
                  <label for="env-{item.key}" class="label">Environment</label>
                  <input id="env-{item.key}" class="input" bind:value={c.environment} />
                </div>
                <fieldset>
                  <legend class="label">Then</legend>
                  <div class="flex rounded-md border border-input overflow-hidden text-sm h-10">
                    {#each [["adopt", "Leave running"], ["redeploy", "Redeploy now"]] as [m, label]}
                      <button type="button" aria-pressed={c.mode === m} onclick={() => (c.mode = m as ImportMode)}
                        class="px-3 {c.mode === m ? 'bg-brass/15 text-foreground font-semibold' : 'text-muted-foreground hover:bg-muted'}">{label}</button>
                    {/each}
                  </div>
                </fieldset>
              </div>
              <p class="hint">
                {#if c.mode === "adopt"}
                  Docktrine records what runs now. Its containers keep running untouched until you next deploy {c.app}/{c.environment}.
                {:else}
                  Docktrine backs up the volumes, checks the backup, then deploys {c.app}/{c.environment} itself, replacing the running containers.
                {/if}
              </p>

              <div class="grid md:grid-cols-2 gap-x-8 gap-y-5 mt-5 text-sm">
                {#if item.volumes?.length || item.binds?.length}
                  <div class="md:col-span-2 rounded-md border-2 border-success/40 bg-success/[0.06] px-4 py-3">
                    <p class="font-semibold flex items-center gap-2 text-success"><ShieldCheck class="w-4 h-4" /> Data kept where it is</p>
                    <ul class="mt-2 space-y-1">
                      {#each item.volumes ?? [] as v}
                        <li class="flex gap-2">
                          <Database class="w-4 h-4 mt-0.5 shrink-0 text-muted-foreground" />
                          {#if v.anonymous}
                            <span>Anonymous volume at <span class="font-mono">{v.targets.join(", ")}</span> <span class="text-muted-foreground">kept by compose, not backed up</span></span>
                          {:else}
                            <span><span class="font-mono">{v.name}</span> <span class="text-muted-foreground">at {v.targets.join(", ")}, used as it is{#if c.mode === "redeploy"}, backed up first{/if}</span></span>
                          {/if}
                        </li>
                      {/each}
                      {#each item.binds ?? [] as b}
                        <li class="flex gap-2">
                          <FolderOpen class="w-4 h-4 mt-0.5 shrink-0 text-muted-foreground" />
                          <span><span class="font-mono break-all">{b.source}</span> <span class="text-muted-foreground">at {b.target}{b.read_only ? ", read-only" : ""}, same directory</span></span>
                        </li>
                      {/each}
                    </ul>
                  </div>
                {/if}

                <div>
                  <p class="label">Containers</p>
                  <ul class="space-y-1">
                    {#each item.containers ?? [] as ct}
                      <li><AppIcon image={ct.image} service={ct.name} class="inline size-3.5 -mt-0.5 mr-1.5 text-muted-foreground" /><span class="font-mono">{ct.name}</span> <span class="text-muted-foreground">{ct.image}, {ct.state}</span></li>
                    {/each}
                  </ul>
                </div>

                <div>
                  <p class="label">Hostnames</p>
                  {#if item.hostnames?.length}
                    <ul class="space-y-1">
                      {#each item.hostnames as h}
                        <li>
                          {#if h.used}
                            <label class="flex items-start gap-2">
                              <input type="checkbox" bind:checked={c.hosts[h.host]} class="w-4 h-4 mt-0.5 accent-[rgb(var(--brass))]" />
                              <span><Globe class="w-3.5 h-3.5 inline -mt-0.5" /> {h.host} <span class="text-muted-foreground">→ {h.service ? `${h.service}:` : ""}{h.port}, from {h.from}</span></span>
                            </label>
                          {:else}
                            <span class="text-muted-foreground pl-6 block">{h.host}, from {h.from}: not routed{h.port ? ` (port ${h.port} isn't the one routed)` : " (no port found)"}</span>
                          {/if}
                        </li>
                      {/each}
                    </ul>
                  {:else}
                    <p class="text-muted-foreground">None found; it keeps its published ports.</p>
                  {/if}
                </div>

                {#if variables(item).length}
                  <div class="md:col-span-2">
                    <p class="label">Variables <span class="text-muted-foreground font-normal">checked ones are stored encrypted, as secrets</span></p>
                    <div class="flex flex-wrap gap-x-5 gap-y-1.5">
                      {#each variables(item) as k}
                        <label class="flex items-center gap-2 font-mono text-[13px]">
                          <input type="checkbox" bind:checked={c.secrets[k]} class="w-4 h-4 accent-[rgb(var(--brass))]" />
                          {#if c.secrets[k]}<KeyRound class="w-3.5 h-3.5 text-brass" />{/if}{k}
                        </label>
                      {/each}
                    </div>
                  </div>
                {/if}

                {#if item.changes?.length}
                  <div class="md:col-span-2">
                    <p class="label">What Docktrine changes on its next deploy</p>
                    {@render listing(Info, "text-brass", item.changes)}
                  </div>
                {/if}
                {#if item.warnings?.length}
                  <div class="md:col-span-2">
                    <p class="label">Worth knowing</p>
                    {@render listing(TriangleAlert, "text-amber", item.warnings)}
                  </div>
                {/if}
              </div>
            {/if}
          </section>
        {/each}

        {#if imported.length}
          <section class="riveted px-6 sm:px-8 py-6">
            <h2 class="section-title">Already imported</h2>
            <ul class="mt-3 space-y-1 text-sm">
              {#each imported as i}
                <li class="flex gap-2"><CircleCheck class="w-4 h-4 mt-0.5 text-success shrink-0" /><span><span class="font-mono">{i.name}</span> is <a class="text-link hover:underline" href="#/apps/{i.imported_as}">{i.imported_as}</a></span></li>
              {/each}
            </ul>
          </section>
        {/if}

        {#if refused.length}
          <section class="riveted px-6 sm:px-8 py-6">
            <h2 class="section-title">Not imported</h2>
            <p class="text-sm text-muted-foreground mt-1">These stay with Portainer. Fix what's described, then read Portainer again.</p>
            <ul class="mt-4 space-y-3 text-sm">
              {#each refused as i}
                <li class="flex gap-2">
                  <CircleX class="w-4 h-4 mt-0.5 text-destructive shrink-0" />
                  <span><span class="font-mono font-semibold">{i.name}</span> <span class="text-muted-foreground">({i.kind})</span><br />{(i.reasons ?? []).join(" ")}</span>
                </li>
              {/each}
            </ul>
          </section>
        {/if}

        {#each plan.notes ?? [] as n}
          <Alert kind="warning">{n}</Alert>
        {/each}
      </div>

      <aside class="lg:sticky lg:top-[calc(var(--header)+1.5rem)] riveted px-6 py-6">
        <h2 class="section-title">Import</h2>
        <dl class="mt-4 space-y-3 text-sm">
          <div>
            <dt class="text-[13px] text-muted-foreground">Items</dt>
            <dd class="mt-0.5">{picked.length} of {ready.length} ready{#if refused.length}, {refused.length} not importable{/if}</dd>
          </div>
          <div>
            <dt class="text-[13px] text-muted-foreground">Volumes</dt>
            <dd class="mt-0.5">{keptVolumes} kept as they are</dd>
          </div>
          <div>
            <dt class="text-[13px] text-muted-foreground">Restarted now</dt>
            <dd class="mt-0.5">{redeploys.length ? redeploys.map((i) => i.name).join(", ") : "Nothing"}</dd>
          </div>
        </dl>

        {#if redeploys.length}
          <label class="flex items-start gap-2.5 text-sm mt-5">
            <input type="checkbox" bind:checked={skipBackup} class="w-4 h-4 mt-0.5 accent-[rgb(var(--brass))]" />
            <span>Redeploy without a backup <span class="block hint mt-0.5">Not recommended: if something goes wrong, there is nothing to restore.</span></span>
          </label>
          {#if skipBackup}<Alert kind="warning" class="mt-3">The volumes won't be backed up before the redeploy.</Alert>{/if}
        {/if}

        {#if clash}<Alert class="mt-4">Two items would both be {clash}. Rename one.</Alert>{/if}
        {#if badName}<Alert class="mt-4">Names use lowercase letters, digits and dashes ({badName.name}).</Alert>{/if}
        {#if error}<Alert class="mt-4">{error}</Alert>{/if}

        <Button size="lg" class="w-full mt-6" disabled={applying || !picked.length || !!clash || !!badName} onclick={apply}>
          {#if applying}<LoaderCircle class="animate-spin" /> Starting…{:else}<ImportIcon /> Import {picked.length} {picked.length === 1 ? "item" : "items"}{/if}
        </Button>
        <button type="button" class="w-full mt-3 text-sm text-muted-foreground hover:text-foreground" onclick={startOver}>Start over</button>
        <p class="hint text-center">The plan is good for 30 minutes.</p>
      </aside>
    </div>
  {:else if step === "apply" && run}
    <section class="riveted px-6 sm:px-8 py-6 max-w-4xl">
      <h2 class="section-title flex items-center gap-2">
        {#if run.status === "running"}<LoaderCircle class="w-5 h-5 animate-spin text-brass" /> Importing…
        {:else if run.status === "succeeded"}<CircleCheck class="w-5 h-5 text-success" /> Imported
        {:else}<CircleX class="w-5 h-5 text-destructive" /> Some items weren't imported{/if}
      </h2>
      <ul class="mt-5 space-y-5">
        {#each run.items as it (it.key)}
          <li>
            <div class="flex flex-wrap items-baseline gap-x-3">
              <span class="font-semibold font-mono">{it.name}</span>
              <span class="text-muted-foreground">→</span>
              {#if it.status === "done"}
                <a class="engraved text-link hover:underline" href="#/apps/{encodeURIComponent(it.app)}/{encodeURIComponent(it.environment)}">{it.app}/{it.environment}</a>
              {:else}
                <span class="engraved">{it.app}/{it.environment}</span>
              {/if}
              <span class="text-sm {it.status === 'failed' ? 'text-destructive' : it.status === 'done' ? 'text-success' : 'text-muted-foreground'}">
                {runStatus[it.status] ?? it.status}{#if it.backup_id}, backup #{it.backup_id}{/if}{#if it.deployment_id}, deployment #{it.deployment_id}{/if}
              </span>
            </div>
            {#if it.message}<p class="text-sm text-destructive mt-1">{it.message}</p>{/if}
            {#if it.log?.length}
              <pre class="terminal rounded-md px-4 py-3 text-[12px] mt-2 whitespace-pre-wrap max-h-60 overflow-auto">{it.log.join("\n")}</pre>
            {/if}
          </li>
        {/each}
      </ul>
      {#if error}<Alert class="mt-4">{error}</Alert>{/if}

      {#if run.status !== "running"}
        <div class="mt-8 border-t border-border pt-5 text-sm space-y-2 max-w-2xl">
          <h3 class="font-semibold">Finishing the move</h3>
          {@render listing(Info, "text-brass", [
            "Imported items now show in Apps. Their next deploy, from here or the CLI, is Docktrine's, under the same compose project and volumes.",
            "Don't delete imported stacks in Portainer: Portainer would stop them, and the containers Docktrine now runs with them. When everything is imported, remove the Portainer container instead.",
          ])}
        </div>
        <div class="flex gap-3 mt-6">
          <a href="#/apps" class="brass-fill font-semibold inline-flex items-center gap-2 h-10 px-4 rounded-md text-sm">Go to apps</a>
          <Button variant="outline" onclick={startOver}>Import more</Button>
        </div>
      {/if}
    </section>
  {/if}
{/if}
