<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type Permission, type PermissionInfo, type RoleDef } from "$lib/api";
  import { permissionGroups } from "$lib/access";
  import { toast } from "$lib/toast";
  import { confirmAction } from "$lib/confirm";
  import { loadMe } from "$lib/session";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Loading from "../ui/Loading.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import { Plus, Check, Lock, Pencil, Trash2, Globe } from "lucide-svelte";

  interface Props {
    // A role id, or "new"
    open?: string;
  }
  let { open }: Props = $props();

  let roles = $state<RoleDef[]>([]);
  let catalog = $state<PermissionInfo[]>([]);
  let loaded = $state(false);
  let error = $state<string | null>(null);

  // Editor
  let isNew = $derived(open === "new");
  let current = $derived(roles.find((r) => String(r.id) === open && !r.builtin) ?? null);
  let editing = $derived(isNew || !!current);
  let formName = $state("");
  let formDescription = $state("");
  let formPerms = $state<Permission[]>([]);
  let formError = $state<string | null>(null);
  let saving = $state(false);
  let lastOpen: string | undefined;

  let groups = $derived(permissionGroups(catalog));

  $effect(() => {
    if (open !== lastOpen && loaded) {
      lastOpen = open;
      formError = null;
      if (isNew) {
        formName = "";
        formDescription = "";
        formPerms = ["apps.view"];
      } else if (current) {
        formName = current.name;
        formDescription = current.description;
        formPerms = [...current.permissions];
      }
    }
  });

  onMount(load);

  async function load() {
    try {
      [roles, catalog] = await Promise.all([api.roles.list(), api.roles.permissions()]);
      error = null;
      loaded = true;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load roles";
    }
  }

  function startFrom(r: RoleDef) {
    formPerms = [...r.permissions];
  }

  async function save(e: SubmitEvent) {
    e.preventDefault();
    saving = true;
    formError = null;
    const body = { name: formName.trim(), description: formDescription.trim(), permissions: formPerms };
    try {
      if (isNew) {
        await api.roles.create(body);
        toast(`Role ${body.name} created`);
      } else if (current) {
        await api.roles.update(current.id, body);
        toast(`Role ${body.name} saved`);
      }
      await load();
      await loadMe();
      location.hash = "#/access/roles";
    } catch (e) {
      formError = e instanceof ApiError ? e.message : "Couldn't save the role";
    } finally {
      saving = false;
    }
  }

  async function remove(r: RoleDef) {
    const ok = await confirmAction({
      title: `Delete the role ${r.name}?`,
      message: "It isn't granted to anyone, so no one loses access.",
      confirmLabel: "Delete role",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.roles.remove(r.id);
      toast(`Role ${r.name} deleted`);
      location.hash = "#/access/roles";
      await load();
    } catch (e) {
      formError = e instanceof ApiError ? e.message : "Couldn't delete the role";
    }
  }
</script>

{#if error}<Alert class="mb-6">{error}</Alert>{/if}

{#if !loaded}
  {#if !error}<Loading label="Loading roles" />{/if}
{:else}
  <div class="flex flex-wrap items-end justify-between gap-4 mb-6">
    <p class="text-muted-foreground max-w-2xl text-sm">
      A role is a set of permissions. Grant it everywhere, or only on a server, an app or one environment. Built-in roles
      are fixed; make your own for anything in between.
    </p>
    <a href="#/access/roles/new" class="inline-flex items-center gap-2 h-10 px-3.5 rounded-md text-sm brass-fill font-semibold [&_svg]:size-4">
      <Plus /> New role
    </a>
  </div>

  <!-- Every role against every permission -->
  <div class="riveted overflow-x-auto">
    <table class="w-full text-sm">
      <thead>
        <tr class="border-b">
          <th class="text-left py-3 pl-5 pr-4 font-medium text-[12px] uppercase tracking-wider text-muted-foreground w-[22rem]">Permission</th>
          {#each roles as r (r.id)}
            <th class="py-3 px-2 text-center align-bottom min-w-[6.5rem]">
              {#if r.builtin}
                <span class="inline-flex items-center gap-1 font-semibold" title={r.description}>
                  <Lock class="w-3 h-3 text-muted-foreground" />{r.name}
                </span>
              {:else}
                <a href="#/access/roles/{r.id}" class="inline-flex items-center gap-1 font-semibold text-link hover:underline" title="Edit {r.name}">
                  {r.name}<Pencil class="w-3 h-3" />
                </a>
              {/if}
              <span class="block text-[11px] font-normal text-muted-foreground">{r.grants} {r.grants === 1 ? "grant" : "grants"}</span>
            </th>
          {/each}
        </tr>
      </thead>
      <tbody>
        {#each groups as group}
          <tr class="bg-plate/40">
            <th colspan={roles.length + 1} class="text-left pl-5 py-1.5 text-[11px] uppercase tracking-wider text-muted-foreground font-semibold">
              {group.name}
            </th>
          </tr>
          {#each group.items as p}
            <tr class="border-b last:border-0">
              <td class="py-2 pl-5 pr-4">
                <div class="font-medium flex items-center gap-1.5">
                  {p.label}
                  {#if p.global_only}<span title="Only applies when granted everywhere"><Globe class="w-3 h-3 text-muted-foreground" /></span>{/if}
                </div>
                <div class="text-[12px] text-muted-foreground">{p.description}</div>
              </td>
              {#each roles as r (r.id)}
                <td class="text-center">
                  {#if r.permissions.includes(p.id)}
                    <Check class="w-4 h-4 mx-auto {r.builtin ? 'text-foreground' : 'text-brass'}" aria-label="{r.name} can {p.label.toLowerCase()}" />
                  {:else}
                    <span class="text-border" aria-label="{r.name} can't {p.label.toLowerCase()}">·</span>
                  {/if}
                </td>
              {/each}
            </tr>
          {/each}
        {/each}
      </tbody>
    </table>
  </div>
  <p class="text-[12.5px] text-muted-foreground mt-2 flex items-center gap-1">
    <Globe class="w-3 h-3" /> Administration permissions only count in grants made everywhere.
  </p>
{/if}

<Drawer
  open={editing}
  title={isNew ? "New role" : current ? `Edit ${current.name}` : ""}
  subtitle={current ? `Changes apply at once to its ${current.grants} ${current.grants === 1 ? "grant" : "grants"}` : "Choose what it allows"}
  onclose={() => (location.hash = "#/access/roles")}
>
  {#if editing}
    <form id="role-form" class="space-y-6" onsubmit={save}>
      {#if formError}<Alert>{formError}</Alert>{/if}
      <div class="grid sm:grid-cols-[12rem_1fr] gap-3">
        <div>
          <label for="role-name" class="label">Name</label>
          <input id="role-name" bind:value={formName} required pattern="[a-z0-9][a-z0-9._\-]*" maxlength="32" class="input" placeholder="release-manager" autocapitalize="off" />
        </div>
        <div>
          <label for="role-desc" class="label">Description</label>
          <input id="role-desc" bind:value={formDescription} class="input" placeholder="Deploys and rolls back, nothing else" />
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-1.5 text-[13px]">
        <span class="text-muted-foreground mr-1">Start from</span>
        {#each roles.filter((r) => r.builtin) as r}
          <button type="button" class="h-7 px-2.5 rounded-full border hover:border-brass hover:bg-brass/10" onclick={() => startFrom(r)}>{r.name}</button>
        {/each}
      </div>
      {#each groups as group}
        <fieldset>
          <legend class="text-[12px] uppercase tracking-wider text-muted-foreground font-semibold mb-2">{group.name}</legend>
          <div class="space-y-1">
            {#each group.items as p}
              <label class="flex items-start gap-3 rounded-md px-3 py-2 cursor-pointer hover:bg-muted has-[:checked]:bg-brass/10">
                <input type="checkbox" value={p.id} bind:group={formPerms} class="mt-1 accent-[rgb(var(--brass))]" />
                <span>
                  <span class="font-medium text-sm flex items-center gap-1.5">
                    {p.label}
                    <code class="text-[11px]">{p.id}</code>
                    {#if p.global_only}<Globe class="w-3 h-3 text-muted-foreground" />{/if}
                  </span>
                  <span class="block text-[12.5px] text-muted-foreground">{p.description}</span>
                </span>
              </label>
            {/each}
          </div>
        </fieldset>
      {/each}
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex items-center gap-2">
      {#if current}
        <Button
          variant="ghost"
          class="hover:text-destructive"
          disabled={current.grants > 0}
          title={current.grants > 0 ? "Remove its grants first" : undefined}
          onclick={() => current && remove(current)}><Trash2 /> Delete</Button
        >
      {/if}
      <span class="ml-auto text-[13px] text-muted-foreground">{formPerms.length} permissions</span>
      <Button type="submit" form="role-form" disabled={saving || !formName.trim() || !formPerms.length}>
        {isNew ? "Create role" : "Save role"}
      </Button>
    </div>
  {/snippet}
</Drawer>
