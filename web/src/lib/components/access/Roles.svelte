<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type Permission, type PermissionInfo, type RoleDef } from "$lib/api";
  import { expand, implied, needs, permissionGroups } from "$lib/access";
  import { toast } from "$lib/toast";
  import { confirmAction } from "$lib/confirm";
  import { loadMe } from "$lib/session";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Loading from "../ui/Loading.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import ViewAsButton from "../ViewAsButton.svelte";
  import LoadError from "./LoadError.svelte";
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
  let removed = $state<string | undefined>();

  let groups = $derived(permissionGroups(catalog));
  let label = $derived(new Map(catalog.map((p) => [p.id, p.label])));
  // Custom roles saved before some permissions existed
  let outdated = $derived(roles.filter((r) => r.new_permissions?.length));
  let isNewTo = $derived(new Set(current?.new_permissions ?? []));
  // What the form's role will have, with what comes with each permission
  let held = $derived(expand(formPerms));
  const cameWith = (p: Permission) => formPerms.find((q) => implied[q]?.includes(p));

  // Descriptions make rows tall: off to begin with on a narrow screen
  let descriptions = $state(window.matchMedia("(min-width: 1024px)").matches);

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
    const body = { name: formName.trim(), description: formDescription.trim(), permissions: held };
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
      removed = String(r.id);
      toast(`Role ${r.name} deleted`);
      location.hash = "#/access/roles";
      await load();
    } catch (e) {
      formError = e instanceof ApiError ? e.message : "Couldn't delete the role";
    }
  }
</script>

{#if error}<LoadError {error} retry={loaded ? undefined : load} />{/if}

{#if !loaded}
  {#if !error}<Loading label="Loading roles" />{/if}
{:else}
  {#if open && !editing && open !== removed}
    {@const builtin = roles.find((r) => String(r.id) === open)}
    <Alert kind="warning" class="mb-6">
      {builtin ? `${builtin.name} is built in and can't be changed. Make a new role and start from it.` : "There is no such role. It may have been deleted."}
    </Alert>
  {/if}
  <div class="flex flex-wrap items-end justify-between gap-4 mb-6">
    <p class="text-muted-foreground max-w-2xl text-sm">
      A role is a set of permissions. Grant it everywhere, or only on a node, an app or one environment. Built-in roles
      are fixed; make your own for anything in between.
    </p>
    <a href="#/access/roles/new" class="inline-flex items-center gap-2 h-10 px-3.5 rounded-md text-sm brass-fill font-semibold [&_svg]:size-4">
      <Plus /> New role
    </a>
  </div>

  {#if outdated.length}
    <Alert kind="warning" class="mb-6">
      <p>
        <strong class="font-semibold">Some permissions are newer than {outdated.length === 1 ? "a custom role" : `${outdated.length} custom roles`}.</strong>
        Custom roles never get new permissions by themselves. Open a role to add them, or save it as it is to clear this.
      </p>
      <ul class="mt-1.5 flex flex-wrap gap-x-4 gap-y-1">
        {#each outdated as r (r.id)}
          <li><a href="#/access/roles/{r.id}" class="text-link hover:underline">{r.name}</a> <span class="text-muted-foreground">{r.new_permissions?.length} new</span></li>
        {/each}
      </ul>
    </Alert>
  {/if}

  <div class="flex items-center justify-between gap-3 mb-2 text-[13px] text-muted-foreground">
    <span>{catalog.length} permissions, {roles.length} roles</span>
    <label class="flex items-center gap-2 cursor-pointer">
      <input type="checkbox" bind:checked={descriptions} class="accent-[rgb(var(--brass))]" /> Descriptions
    </label>
  </div>

  <!-- Every role against every permission. It scrolls in its own box, so that
       the roles and the permissions' names can both stay in view -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div
    class="relative rounded-lg border bg-card overflow-auto overscroll-x-contain max-h-[calc(100dvh-var(--header)-2rem)]
      focus-visible:ring-offset-0 scroll-pt-20 scroll-pl-[9rem] sm:scroll-pl-[16rem]"
    role="region"
    aria-label="Permissions of each role"
    tabindex="0"
  >
    <table class="w-full text-sm border-separate border-spacing-0">
      <thead>
        <tr>
          <th scope="col" class="sticky top-0 left-0 z-[3] bg-card border-b border-r text-left align-bottom py-2.5 pl-3 sm:pl-5 pr-3 font-medium text-[12px] uppercase tracking-wider text-muted-foreground w-[9rem] min-w-[9rem] sm:w-[16rem] sm:min-w-[16rem] lg:w-[24rem] lg:min-w-[20rem]">
            Permission
          </th>
          {#each roles as r (r.id)}
            <th scope="col" class="sticky top-0 z-[2] bg-card border-b py-2.5 px-1.5 text-center align-bottom w-[6.5rem] min-w-[5.75rem] max-w-[7.5rem] leading-tight">
              {#if r.builtin}
                <span class="font-semibold break-words" title={r.description}>
                  <Lock class="w-3 h-3 inline align-[-1px] text-muted-foreground" aria-hidden="true" /><span class="sr-only">Built-in role</span>
                  {r.name}
                </span>
              {:else}
                <a href="#/access/roles/{r.id}" class="font-semibold text-link hover:underline break-words" title={r.description || undefined}>
                  <span class="sr-only">Edit</span>
                  {r.name} <Pencil class="w-3 h-3 inline align-[-1px]" aria-hidden="true" />
                </a>
              {/if}
              <span class="block text-[11px] font-normal text-muted-foreground mt-0.5">{r.grants} {r.grants === 1 ? "grant" : "grants"}</span>
              <span class="block mt-1 font-normal normal-case tracking-normal"><ViewAsButton kind="role" id={r.id} name="the role {r.name}" icon /></span>
            </th>
          {/each}
        </tr>
      </thead>
      {#each groups as group (group.name)}
        <tbody>
          <tr>
            <th scope="rowgroup" colspan={roles.length + 1} class="bg-muted border-b text-left p-0 text-[12px] font-semibold text-muted-foreground">
              <span class="sticky left-0 inline-flex items-center gap-1.5 pl-3 sm:pl-5 pr-3 py-1.5">
                {group.name}
                {#if group.globalOnly}<span class="font-normal inline-flex items-center gap-1"><Globe class="w-3 h-3" aria-hidden="true" /> only when granted everywhere</span>{/if}
              </span>
            </th>
          </tr>
          {#each group.items as p (p.id)}
            <tr class="group">
              <th scope="row" class="sticky left-0 z-[1] bg-card group-hover:bg-muted border-b border-r text-left font-normal py-2 pl-3 sm:pl-5 pr-3">
                <span class="font-medium" title={descriptions ? undefined : p.description}>{p.label}</span>
                {#if descriptions}<span class="block text-[12px] text-muted-foreground">{p.description}</span>{/if}
              </th>
              {#each roles as r (r.id)}
                <td class="text-center border-b group-hover:bg-muted">
                  {#if r.permissions.includes(p.id)}
                    <Check class="w-4 h-4 mx-auto {r.builtin ? 'text-foreground' : 'text-brass'}" aria-hidden="true" /><span class="sr-only">Yes</span>
                  {:else if r.new_permissions?.includes(p.id)}
                    <span class="inline-block px-1.5 rounded bg-amber/15 text-warning text-[11px] font-semibold">new</span><span class="sr-only">, not granted</span>
                  {:else}
                    <span class="text-muted-foreground/50" aria-hidden="true">·</span><span class="sr-only">No</span>
                  {/if}
                </td>
              {/each}
            </tr>
          {/each}
        </tbody>
      {/each}
    </table>
  </div>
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
      {#if isNewTo.size}
        <Alert kind="warning">
          <strong class="font-semibold">New since this role was last saved:</strong>
          {[...isNewTo].map((p) => label.get(p) ?? p).join(", ")}. It doesn't have {isNewTo.size === 1 ? "it" : "them"}. Tick what it should have;
          saving it, even unchanged, clears this.
        </Alert>
      {/if}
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
          <legend class="text-[13px] font-semibold text-muted-foreground mb-2">
            {group.name}
            {#if group.globalOnly}<span class="font-normal"><Globe class="w-3 h-3 inline align-[-1px] ml-1" aria-hidden="true" /> only when granted everywhere</span>{/if}
          </legend>
          <div class="space-y-1">
            {#each group.items as p (p.id)}
              {@const from = cameWith(p.id)}
              {@const need = needs[p.id]}
              <label class="flex items-start gap-3 rounded-md px-3 py-2 {from ? '' : 'cursor-pointer hover:bg-muted'} has-[:checked]:bg-brass/10">
                {#if from}
                  <input type="checkbox" checked disabled class="mt-1 accent-[rgb(var(--brass))]" />
                {:else}
                  <input type="checkbox" value={p.id} bind:group={formPerms} class="mt-1 accent-[rgb(var(--brass))]" />
                {/if}
                <span class="min-w-0">
                  <span class="font-medium text-sm flex flex-wrap items-center gap-x-1.5">
                    {p.label}
                    <code class="text-[11px]">{p.id}</code>
                    {#if isNewTo.has(p.id)}<span class="px-1.5 rounded bg-amber/15 text-warning text-[11px] font-semibold">new</span>{/if}
                  </span>
                  <span class="block text-[12.5px] text-muted-foreground">{p.description}</span>
                  {#if from}<span class="block text-[12.5px]">Comes with {label.get(from)}.</span>{/if}
                  {#if need && held.includes(p.id) && !held.includes(need)}
                    <span class="block text-[12.5px] text-warning">Does nothing without {label.get(need)}.</span>
                  {/if}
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
          aria-describedby={current.grants > 0 ? "role-in-use" : undefined}
          onclick={() => current && remove(current)}><Trash2 /> Delete</Button
        >
        {#if current.grants > 0}<span id="role-in-use" class="text-[12.5px] text-muted-foreground whitespace-nowrap">Still granted</span>{/if}
      {/if}
      <span class="ml-auto hidden sm:inline text-[13px] text-muted-foreground">{held.length} {held.length === 1 ? "permission" : "permissions"}</span>
      <Button type="submit" form="role-form" class="max-sm:ml-auto" disabled={saving || !formName.trim() || !formPerms.length}>
        {isNew ? "Create role" : "Save role"}
      </Button>
    </div>
  {/snippet}
</Drawer>
