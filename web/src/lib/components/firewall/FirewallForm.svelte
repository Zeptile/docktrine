<script lang="ts">
  // Changes the firewall's global default, or one route's. Like any route
  // change it's checked first (dry run): what each route will run, then
  // Apply.
  import { api, ApiError, type LocalPatch, type WAFPatch, type Firewall, type FirewallMode, type LBRoute, type LBSettings, type RoutePlan } from "$lib/api";
  import { toast } from "$lib/toast";
  import Drawer from "../ui/Drawer.svelte";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { LoaderCircle } from "lucide-svelte";
  import { MODES, HANDLER_DEFAULTS, bytes, parseBytes, describe, effective, inspectable } from "./util";

  let { open, route, settings, routes, onclose, onsaved }: {
    open: boolean;
    // The route to change; without one, the global default
    route?: LBRoute;
    settings: LBSettings;
    // Every route, to say which ones a new default changes
    routes: LBRoute[];
    onclose: () => void;
    onsaved: () => void;
  } = $props();

  type Form = { mode: FirewallMode | ""; paranoia: string; limit: string; uploads: string; others: string; exclusions: string; patchesOff: string[] };
  let form = $state<Form>(blank());
  let error = $state<string | null>(null);
  let saving = $state(false);
  // The checked change: the route's plan, or the default as it would be
  let plan = $state<RoutePlan | null>(null);
  let next = $state<LBSettings | null>(null);
  // What the form was when checked; editing it again asks for a new check
  let checked = $state("");

  let def = $derived(settings.firewall ?? {});
  // What a field left blank on a route falls back to
  let inherited = $derived(route ? effective({ ...route, firewall: undefined }, def) : null);

  // The virtual patches the gateway runs, for a route to turn some off
  let patches = $state<WAFPatch[]>([]);
  let local = $state<LocalPatch[]>([]);
  $effect(() => {
    if (!open || !route) return;
    if (!patches.length) api.firewall.patches().then((l) => (patches = l)).catch(() => {});
    api.firewall.localPatches().then((l) => (local = l)).catch(() => {});
  });

  $effect(() => {
    if (open) {
      form = blank();
      error = null;
      plan = null;
      next = null;
    }
  });

  function blank(): Form {
    const f: Firewall = (route ? route.firewall : settings?.firewall) ?? {};
    return {
      mode: f.mode ?? "",
      paranoia: f.paranoia ? String(f.paranoia) : "",
      limit: f.body_limit ? bytes(f.body_limit) : "",
      uploads: f.over_limit?.uploads ?? "",
      others: f.over_limit?.others ?? "",
      exclusions: (f.exclusions ?? []).map((x) => (x.path ? `${x.rule} ${x.path}` : String(x.rule))).join("\n"),
      patchesOff: [...(f.patches_off ?? [])],
    };
  }

  // The form as the API takes it; a string when it doesn't add up
  function build(): Firewall | string {
    const f: Firewall = {};
    if (form.mode) f.mode = form.mode;
    if (form.paranoia) f.paranoia = Number(form.paranoia);
    if (form.limit.trim()) {
      const n = parseBytes(form.limit);
      if (!(n >= 1) || n > 1 << 30) return "The body limit is a size from 1 byte to 1 GiB, like 16 KiB";
      f.body_limit = n;
    }
    if (form.uploads || form.others) {
      f.over_limit = {};
      if (form.uploads) f.over_limit.uploads = form.uploads as "pass" | "refuse";
      if (form.others) f.over_limit.others = form.others as "pass" | "refuse";
    }
    if (route) {
      const ex: { rule: number; path?: string }[] = [];
      for (const line of form.exclusions.split("\n").map((l) => l.trim()).filter(Boolean)) {
        const m = line.match(/^(\d+)(?:\s+(\/\S*))?$/);
        if (!m) return `"${line}" isn't a rule ID, or a rule ID and a path like 942100 /search`;
        ex.push(m[2] ? { rule: Number(m[1]), path: m[2] } : { rule: Number(m[1]) });
      }
      if (ex.length) f.exclusions = ex;
      if (form.patchesOff.length) f.patches_off = [...form.patchesOff].sort();
    }
    return f;
  }

  let built = $derived(build());
  let problem = $derived(typeof built === "string" ? built : !route && !form.mode ? "Choose a mode for the default" : "");

  async function send(dryRun: boolean) {
    if (typeof built === "string") return;
    if (route) {
      const p = await api.routes.setFirewall(route.id, Object.keys(built).length ? built : null, dryRun);
      if (dryRun) plan = p;
      else toast(p.loaded ? `The firewall of ${route.name} is changed` : `The firewall of ${route.name} is saved; the load balancer will load it when it can`);
    } else {
      // Every field, so a blank one goes back to the handler's default (the
      // server merges the change into the default, and keeps upload_types)
      const over = { uploads: form.uploads, others: form.others } as Firewall["over_limit"];
      const s = await api.lb.updateSettings({ firewall: { paranoia: 0, body_limit: 0, ...built, over_limit: over } }, dryRun);
      if (dryRun) next = s;
      else toast("The firewall's default is changed");
    }
  }

  async function submit() {
    saving = true;
    error = null;
    try {
      const now = JSON.stringify(form);
      if ((plan || next) && checked === now) {
        await send(false);
        onsaved();
      } else {
        await send(true);
        checked = now;
      }
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't change the firewall";
    } finally {
      saving = false;
    }
  }

  // The routes whose firewall the new default changes
  let changes = $derived.by(() => {
    if (!next) return [];
    return routes
      .filter(inspectable)
      .map((r) => ({ r, from: describe(effective(r, def)), to: describe(effective(r, next!.firewall)) }))
      .filter((c) => c.from !== c.to);
  });
  let before = $derived(route && plan ? describe(effective(route, def)) : "");
</script>

<Drawer
  {open}
  title={route ? `Firewall of ${route.name}` : "The firewall's default"}
  subtitle={route ? "What this route leaves blank follows the default" : "For every HTTP route that doesn't set its own"}
  {onclose}
>
  <form id="firewall-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); submit(); }} oninput={() => { plan = null; next = null; }}>
    <fieldset>
      <legend class="label">Mode</legend>
      <div class="grid gap-2 {route ? 'sm:grid-cols-4' : 'sm:grid-cols-3'}" role="radiogroup" aria-label="Mode">
        {#if route}
          {@render choice("", `Default (${inherited?.mode})`, route.source === "system" ? "Docktrine's own routes start off" : "Follow the default")}
        {/if}
        {#each MODES as m}{@render choice(m.id, m.label, m.hint)}{/each}
      </div>
    </fieldset>

    <div class="grid sm:grid-cols-2 gap-4">
      <div>
        <label class="label" for="fw-paranoia">Paranoia level</label>
        <select id="fw-paranoia" class="input" bind:value={form.paranoia} onchange={() => { plan = null; next = null; }}>
          <option value="">{route ? `Default (${inherited?.paranoia})` : `Default (${HANDLER_DEFAULTS.paranoia})`}</option>
          {#each [1, 2, 3, 4] as n}<option value={String(n)}>{n}</option>{/each}
        </select>
        <p class="text-[13px] text-muted-foreground mt-1">Higher catches more, and trips on more ordinary traffic.</p>
      </div>
      <div>
        <label class="label" for="fw-limit">Body inspected</label>
        <input id="fw-limit" class="input font-mono" bind:value={form.limit} spellcheck="false"
          placeholder={route ? `Default (${bytes(inherited?.body_limit ?? HANDLER_DEFAULTS.body_limit)})` : `Default (${bytes(HANDLER_DEFAULTS.body_limit)})`} />
        {#if settings.firewall_suggestion}
          <p class="text-[13px] text-muted-foreground mt-1" data-testid="suggestion">
            Suggested for the gateway: {settings.firewall_suggestion.reason}.
            {#if form.limit !== bytes(settings.firewall_suggestion.bytes)}
              <button type="button" class="text-link hover:underline" onclick={() => { form.limit = bytes(settings.firewall_suggestion!.bytes); plan = null; next = null; }}>Use it</button>
            {/if}
          </p>
        {/if}
      </div>
    </div>

    <fieldset class="grid sm:grid-cols-2 gap-4">
      <legend class="label sm:col-span-2">Bodies over the limit</legend>
      {@render over("uploads", "Uploads (multipart, octet-stream)", inherited?.over_limit?.uploads ?? HANDLER_DEFAULTS.uploads)}
      {@render over("others", "Others (JSON, forms, XML)", inherited?.over_limit?.others ?? HANDLER_DEFAULTS.others)}
      <p class="text-[13px] text-muted-foreground sm:col-span-2 -mt-2">Passed on: inspected up to the limit. Refused: 413 in block mode, logged in detect. An attacker can pad an exploit past the limit, so refusing is safer for anything that isn't an upload.</p>
    </fieldset>

    {#if route}
      <div>
        <label class="label" for="fw-exclusions">Rules turned off (optional)</label>
        <textarea id="fw-exclusions" class="input font-mono h-20 py-2" bind:value={form.exclusions} placeholder="942100 /search" spellcheck="false"></textarea>
        <p class="text-[13px] text-muted-foreground mt-1">A rule ID a line, everywhere on the route or only under a path.</p>
      </div>
      {#if patches.length || local.length}
        <fieldset data-testid="fw-patches">
          <legend class="label">Virtual patches</legend>
          <p class="text-[13px] text-muted-foreground mb-2">Rules for known, exploited CVEs, on whenever the firewall is: they follow its mode. Turn one off only if it catches this app's own requests.</p>
          <div class="flex flex-col gap-1.5">
            {#each patches as p (p.id)}{@render patch(p)}{/each}
          </div>
          {#if local.length}
            <p class="text-[13px] font-medium mt-4 mb-2">Local patches</p>
            <div class="flex flex-col gap-1.5" data-testid="fw-local-patches">
              {#each local as p (p.id)}{@render patch(p.file, p.enabled ? "" : "off on every route")}{/each}
            </div>
          {/if}
        </fieldset>
      {/if}
    {/if}

    {#if problem && (form.mode || route)}<Alert>{problem}</Alert>{/if}
    {#if error}<Alert>{error}</Alert>{/if}

    {#if plan && route}
      <Alert kind="success">
        <div data-testid="firewall-plan">
          {#if plan.action === "none"}Nothing changes.
          {:else}Route <strong>{route.name}</strong>: {before} → <strong>{describe(plan.firewall ?? { mode: "off" })}</strong>.
            <br />The load balancer's config changes; it's kept in its history, and can be rolled back.{/if}
          {#if plan.warning}<br />Note: {plan.warning}.{/if}
        </div>
      </Alert>
      {#if plan.block_preview}
        {@const bp = plan.block_preview}
        <Alert kind={bp.requests ? "warning" : "success"}>
          <div data-testid="block-preview">
            {#if bp.requests}
              In the last 7 days, block mode would have refused <strong>{bp.requests} request{bp.requests === 1 ? "" : "s"}</strong>:
              <ul class="mt-1 list-disc pl-5">
                {#each bp.rules.slice(0, 8) as r}
                  <li><span class="font-mono">{r.key === "0" ? "body limit" : r.key}</span> {r.message} ({r.requests})</li>
                {/each}
                {#if bp.rules.length > 8}<li>and {bp.rules.length - 8} more rules</li>{/if}
              </ul>
              <a class="text-link hover:underline" href="#/firewall/events?route={route.id}&action=would_block&window=7d" onclick={onclose}>See the requests</a>;
              if they are legitimate, turn their rules off for this route first.
            {:else}
              In the last 7 days, block mode would have refused none of this route's requests{effective(route, def).mode === "off" ? ", but its firewall was off: it saw nothing" : ""}.
            {/if}
          </div>
        </Alert>
      {/if}
    {/if}
    {#if next}
      <Alert kind="success">
        <div data-testid="firewall-plan">
          The default: {describe({ ...def, mode: def.mode ?? "off" })} → <strong>{describe(next.firewall)}</strong>.
          {#if changes.length}
            <br />{changes.length} route{changes.length === 1 ? "" : "s"} change:
            <ul class="mt-1 list-disc pl-5">
              {#each changes.slice(0, 8) as c}<li><strong>{c.r.name}</strong>: {c.from} → {c.to}</li>{/each}
              {#if changes.length > 8}<li>and {changes.length - 8} more</li>{/if}
            </ul>
          {:else}
            <br />No route changes: they all set their own.
          {/if}
        </div>
      </Alert>
    {/if}
  </form>
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={onclose}>Cancel</Button>
      <Button type="submit" form="firewall-form" disabled={saving || !!problem || plan?.action === "none"}>
        {#if saving}<LoaderCircle class="animate-spin" />{/if}
        {plan || next ? "Apply" : "Check"}
      </Button>
    </div>
  {/snippet}
</Drawer>

{#snippet patch(p: WAFPatch, note = "")}
  <label class="flex items-start gap-2 text-sm cursor-pointer">
    <input type="checkbox" class="mt-1" checked={!form.patchesOff.includes(p.id)}
      onchange={(e) => (form.patchesOff = e.currentTarget.checked ? form.patchesOff.filter((x) => x !== p.id) : [...form.patchesOff, p.id])} />
    <span><span class="font-mono">{p.id}</span> {p.title} <span class="text-muted-foreground">({p.cves.join(", ")}; {p.software}{note ? `; ${note}` : ""})</span></span>
  </label>
{/snippet}

{#snippet choice(id: FirewallMode | "", label: string, hint: string)}
  <label class="flex flex-col gap-0.5 rounded-md border px-3 py-2 cursor-pointer text-sm {form.mode === id ? 'border-brass bg-brass/10' : 'border-input hover:bg-muted'}">
    <span class="flex items-center gap-2 font-medium"><input type="radio" name="fw-mode" value={id} bind:group={form.mode} class="accent-[rgb(var(--brass))]" /> {label}</span>
    <span class="text-[12px] text-muted-foreground">{hint}</span>
  </label>
{/snippet}

{#snippet over(key: "uploads" | "others", label: string, fallback: string)}
  <div>
    <label class="label" for="fw-{key}">{label}</label>
    <select id="fw-{key}" class="input" bind:value={form[key]} onchange={() => { plan = null; next = null; }}>
      <option value="">Default ({fallback === "pass" ? "passed on" : "refused"})</option>
      <option value="pass">Passed on</option>
      <option value="refuse">Refused</option>
    </select>
  </div>
{/snippet}
