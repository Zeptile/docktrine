<script lang="ts">
  import { api, type NewGrant, type PermissionInfo, type RoleDef } from "$lib/api";
  import { appliesAt } from "$lib/access";
  import { onMount } from "svelte";
  import Button from "../ui/Button.svelte";
  import { Plus } from "lucide-svelte";

  interface Props {
    roles: RoleDef[];
    // Add (on a person or team) or collect (in the invite form)
    onadd: (g: NewGrant) => Promise<void> | void;
    label?: string;
    compact?: boolean;
  }
  let { roles, onadd, label = "Grant", compact = false }: Props = $props();

  type Kind = "global" | "server" | "app" | "env";
  const kinds: { id: Kind; label: string; hint: string }[] = [
    { id: "global", label: "Everywhere", hint: "Every server, app and environment, now and later" },
    { id: "server", label: "Server", hint: "The server, and every app and container on it" },
    { id: "app", label: "App", hint: "Every environment of one app, on any server" },
    { id: "env", label: "Environment", hint: "One environment of one app" },
  ];

  let role = $state("deployer");
  let kind = $state<Kind>("app");
  let target = $state("");
  let busy = $state(false);

  // Known names to pick from; any name is accepted (grants can come first)
  let servers = $state<string[]>([]);
  let apps = $state<string[]>([]);
  let envs = $state<string[]>([]);
  let catalog = $state<PermissionInfo[]>([]);
  const id = Math.random().toString(36).slice(2, 8);

  onMount(async () => {
    const [s, a, c] = await Promise.allSettled([api.servers.list(), api.apps.list(), api.roles.permissions()]);
    if (c.status === "fulfilled") catalog = c.value;
    if (s.status === "fulfilled") servers = s.value.map((x) => x.name);
    if (a.status === "fulfilled") {
      apps = [...new Set(a.value.map((x) => x.environment.app))].sort();
      envs = a.value.map((x) => `${x.environment.app}/${x.environment.name}`).sort();
    }
  });

  let options = $derived(kind === "server" ? servers : kind === "app" ? apps : kind === "env" ? envs : []);
  let placeholder = $derived(kind === "server" ? "local" : kind === "app" ? "shop" : "shop/production");
  let valid = $derived(
    kind === "global" ||
      (kind === "env" ? /^[A-Za-z0-9][\w.-]*\/[A-Za-z0-9][\w.-]*$/.test(target.trim()) : /^[A-Za-z0-9][\w.-]*$/.test(target.trim()))
  );
  let selected = $derived(roles.find((r) => r.name === role));
  // The role's permissions this scope can't reach: granted here, they do nothing
  let inert = $derived(
    catalog.filter((p) => selected?.permissions.includes(p.id) && !appliesAt(p, kind))
  );
  const where = (p: PermissionInfo) =>
    p.global_only ? "everywhere" : p.applies === "server" ? "on a node or everywhere" : p.applies === "app" ? "on an app or everywhere" : "more widely";

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    if (!valid) return;
    busy = true;
    try {
      await onadd({ role, scope: kind === "global" ? "*" : `${kind}:${target.trim()}` });
      target = "";
    } finally {
      busy = false;
    }
  }
</script>

<form class="rounded-md border bg-card p-3 space-y-3" onsubmit={submit}>
  <div class="grid gap-3 {compact ? '' : 'sm:grid-cols-[10rem_1fr]'}">
    <div>
      <label for="grant-role-{id}" class="label text-[13px]">Role</label>
      <select id="grant-role-{id}" bind:value={role} class="input h-9">
        {#each roles as r}<option value={r.name}>{r.name}{r.builtin ? "" : " (custom)"}</option>{/each}
      </select>
    </div>
    <div>
      <span class="label text-[13px]" id="grant-kind-{id}">Where</span>
      <div class="flex rounded-md border border-input overflow-hidden h-9 text-[13px]" role="radiogroup" aria-labelledby="grant-kind-{id}">
        {#each kinds as k}
          <button
            type="button"
            role="radio"
            aria-checked={kind === k.id}
            title={k.hint}
            class="flex-1 px-2 border-r last:border-r-0 whitespace-nowrap {kind === k.id ? 'brass-fill font-semibold' : 'bg-card hover:bg-muted text-muted-foreground'}"
            onclick={() => (kind = k.id)}>{k.label}</button
          >
        {/each}
      </div>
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
    <Button type="submit" size="sm" class="h-9" disabled={busy || !valid}><Plus /> {label}</Button>
  </div>
  {#if inert.length}
    <p class="text-[12.5px] text-warning">
      On {kind === "server" ? "a node" : kind === "app" ? "an app" : "an environment"}, part of {role} does nothing:
      {inert.map((p) => `${p.label} (only ${where(p)})`).join(", ")}.
    </p>
  {/if}
</form>
