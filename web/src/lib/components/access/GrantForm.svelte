<script lang="ts">
  import { api, type Grant, type NewGrant, type PermissionInfo, type RoleDef } from "$lib/api";
  import { countsWhere, isPowerful, preview, scopePhrase } from "$lib/access";
  import { parseScope } from "./scope";
  import { onMount } from "svelte";
  import Button from "../ui/Button.svelte";
  import { Plus, TriangleAlert } from "lucide-svelte";

  interface Props {
    roles: RoleDef[];
    // Add (on a person or team) or collect (in the invite form)
    onadd: (g: NewGrant) => Promise<void> | void;
    label?: string;
    // What they hold already, to show only what a grant would add
    current?: Grant[];
  }
  let { roles, onadd, label = "Grant", current = [] }: Props = $props();

  type Kind = "global" | "server" | "app" | "env" | "db";
  const kinds: { id: Kind; label: string; hint: string }[] = [
    { id: "global", label: "Everywhere", hint: "Every node, app and environment, now and later" },
    { id: "server", label: "Node", hint: "The node, and every app and container on it" },
    { id: "app", label: "App", hint: "Every environment of one app, on any node" },
    { id: "env", label: "Environment", hint: "One environment of one app" },
    { id: "db", label: "Database", hint: "One managed database, on any node" },
  ];

  let role = $state("deployer");
  let kind = $state<Kind>("app");
  let target = $state("");
  let busy = $state(false);

  // Known names to pick from; any name is accepted (grants can come first)
  let servers = $state<string[]>([]);
  let apps = $state<string[]>([]);
  let envs = $state<string[]>([]);
  let databases = $state<string[]>([]);
  let catalog = $state<PermissionInfo[]>([]);
  const id = Math.random().toString(36).slice(2, 8);

  onMount(async () => {
    const [s, a, c, d] = await Promise.allSettled([api.servers.list(), api.apps.list(), api.roles.permissions(), api.databases.list()]);
    if (d.status === "fulfilled") databases = d.value.map((x) => x.name);
    if (c.status === "fulfilled") catalog = c.value;
    if (s.status === "fulfilled") servers = s.value.map((x) => x.name);
    if (a.status === "fulfilled") {
      apps = [...new Set(a.value.map((x) => x.environment.app))].sort();
      envs = a.value.map((x) => `${x.environment.app}/${x.environment.name}`).sort();
    }
  });

  let options = $derived(kind === "server" ? servers : kind === "app" ? apps : kind === "env" ? envs : kind === "db" ? databases : []);
  let placeholder = $derived(kind === "server" ? "local" : kind === "app" ? "shop" : kind === "db" ? "shop-db" : "shop/production");
  let valid = $derived(
    kind === "global" ||
      (kind === "env" ? /^[A-Za-z0-9][\w.-]*\/[A-Za-z0-9][\w.-]*$/.test(target.trim()) : /^[A-Za-z0-9][\w.-]*$/.test(target.trim()))
  );
  let selected = $derived(roles.find((r) => r.name === role));
  let scope = $derived(kind === "global" ? "*" : `${kind}:${target.trim()}`);
  let what = $derived(preview(current, selected?.permissions ?? [], parseScope(scope), catalog));
  // "on app shop", or "on an app" until it's named
  let place = $derived(valid ? scopePhrase(parseScope(scope)) : kind === "server" ? "on a node" : kind === "app" ? "on an app" : kind === "db" ? "on a database" : "on an environment");
  let strong = $derived(kind === "global" ? what.adds.filter((p) => isPowerful(p.id)) : []);
  // The permissions that do nothing here, by where they would
  let inert = $derived(
    [...new Set(what.inert.map(countsWhere))].map((where) => [where, what.inert.filter((p) => countsWhere(p) === where)] as const)
  );
  const list = (ps: PermissionInfo[]) => ps.map((p) => p.label).join(", ");

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    if (!valid) return;
    busy = true;
    try {
      await onadd({ role, scope });
      target = "";
    } finally {
      busy = false;
    }
  }
</script>

<form class="rounded-md border bg-card p-3 space-y-3" onsubmit={submit}>
  <div class="grid gap-3 sm:grid-cols-2">
    <div>
      <label for="grant-role-{id}" class="label text-[13px]">Role</label>
      <select id="grant-role-{id}" bind:value={role} class="input h-9">
        {#each roles as r}<option value={r.name}>{r.name}{r.builtin ? "" : " (custom)"}</option>{/each}
      </select>
    </div>
    <div>
      <label class="label text-[13px]" for="grant-kind-{id}">Where</label>
      <select id="grant-kind-{id}" bind:value={kind} class="input h-9">
        {#each kinds as k (k.id)}<option value={k.id}>{k.label}</option>{/each}
      </select>
    </div>
  </div>
  <div class="flex flex-wrap items-end gap-2">
    {#if kind !== "global"}
      <div class="flex-1 min-w-40">
        <label for="grant-target-{id}" class="sr-only">{kinds.find((k) => k.id === kind)?.label}</label>
        <input
          id="grant-target-{id}"
          bind:value={target}
          list="grant-options-{id}"
          class="input h-9 font-mono text-[13px]"
          {placeholder}
          autocomplete="off"
          autocapitalize="off"
        />
        <datalist id="grant-options-{id}">
          {#each options as o}<option value={o}></option>{/each}
        </datalist>
      </div>
    {:else}
      <p class="flex-1 text-[13px] text-muted-foreground">{kinds[0].hint}.</p>
    {/if}
    <Button type="submit" size="sm" class="h-9" disabled={busy || !valid}><Plus /> {label}{kind === "global" ? " everywhere" : ""}</Button>
  </div>
  {#if strong.length}
    <div class="flex gap-2.5 rounded-r-md border-l-[3px] border-l-amber bg-amber/10 px-3 py-2.5 text-[13px]">
      <TriangleAlert class="w-4 h-4 mt-0.5 shrink-0 text-warning" />
      <p class="min-w-0"><strong class="font-semibold">On every node and app, now and later,</strong> {role} can: {list(strong)}.</p>
    </div>
  {/if}
  <!-- What it would do, before it's saved -->
  {#if selected && catalog.length}
    <div class="border-t pt-2.5 text-[13px] space-y-1" aria-live="polite">
      {#if what.adds.length}
        <p><span class="font-semibold">Adds {place}:</span> {list(what.adds)}.</p>
      {:else if what.already.length}
        <p><span class="font-semibold">Adds nothing {place}:</span> all of it is held there already.</p>
      {:else}
        <p class="text-warning"><span class="font-semibold">Does nothing {place}:</span> none of {role}'s permissions count there.</p>
      {/if}
      {#if what.already.length && what.adds.length}
        <p class="text-muted-foreground">Already held there: {list(what.already)}.</p>
      {/if}
      {#each inert as [where, ps]}
        <p class="text-warning">Does nothing here, only {where}: {list(ps)}.</p>
      {/each}
    </div>
  {/if}
</form>
