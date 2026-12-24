<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type Grant, type RoleDef, type Team, type UserView } from "$lib/api";
  import { toast } from "$lib/toast";
  import { confirmAction } from "$lib/confirm";
  import { loadMe } from "$lib/session";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import LoadError from "./LoadError.svelte";
  import Loading from "../ui/Loading.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import ViewAsButton from "../ViewAsButton.svelte";
  import Avatar from "./Avatar.svelte";
  import GrantChip from "./GrantChip.svelte";
  import GrantForm from "./GrantForm.svelte";
  import { name, personState } from "./status";
  import { Plus, Trash2, X, UsersRound, Search } from "lucide-svelte";

  interface Props {
    open?: string;
  }
  let { open }: Props = $props();

  let teams = $state<Team[]>([]);
  let users = $state<UserView[]>([]);
  let roles = $state<RoleDef[]>([]);
  let loaded = $state(false);
  let error = $state<string | null>(null);

  let creating = $state(false);
  let newName = $state("");
  let newDescription = $state("");

  // Panel state
  let panelError = $state<string | null>(null);
  let editName = $state("");
  let editDescription = $state("");
  let memberQuery = $state("");
  let lastOpen = 0;
  let removed = $state<string | undefined>();

  let team = $derived(open ? (teams.find((t) => String(t.id) === open) ?? null) : null);
  // As a member holds it
  let teamGrants = $derived<Grant[]>(
    (team?.grants ?? []).map((g) => ({ role: g.role, scope: g.scope, permissions: roles.find((r) => r.name === g.role)?.permissions ?? [], team: team?.name }))
  );
  let byId = $derived(new Map(users.map((u) => [u.id, u])));
  let candidates = $derived.by(() => {
    if (!team) return [];
    const q = memberQuery.trim().toLowerCase();
    return users
      .filter((u) => !team.members.includes(u.id))
      .filter((u) => !q || u.username.includes(q) || u.display_name.toLowerCase().includes(q))
      .slice(0, 8);
  });

  $effect(() => {
    if (team && team.id !== lastOpen) {
      lastOpen = team.id;
      editName = team.name;
      editDescription = team.description;
      memberQuery = "";
      panelError = null;
    }
  });

  const avatarState = (u: UserView) => {
    const s = personState(u);
    return s === "expired" ? "invited" : s;
  };

  onMount(load);

  async function load() {
    try {
      [teams, users, roles] = await Promise.all([api.teams.list(), api.users.list(), api.roles.list()]);
      error = null;
      loaded = true;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load teams";
    }
  }

  async function create(e: SubmitEvent) {
    e.preventDefault();
    error = null;
    try {
      const t = await api.teams.create(newName.trim(), newDescription.trim());
      newName = "";
      newDescription = "";
      creating = false;
      await load();
      location.hash = `#/access/teams/${t.id}`;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't create the team";
    }
  }

  async function run(what: string, fn: () => Promise<unknown>, done?: string) {
    panelError = null;
    try {
      await fn();
      if (done) toast(done);
      await load();
      await loadMe();
    } catch (e) {
      panelError = e instanceof ApiError ? e.message : `Couldn't ${what}`;
    }
  }

  async function remove() {
    if (!team) return;
    const ok = await confirmAction({
      title: `Delete the team ${team.name}?`,
      message: `Its ${team.members.length === 1 ? "member loses" : team.members.length + " members lose"} what its grants gave them. Their own grants stay.`,
      confirmLabel: "Delete team",
      danger: true,
    });
    if (!ok) return;
    const id = team.id;
    await run("delete the team", () => api.teams.remove(id).then(() => (removed = String(id))), `Team ${team.name} deleted`);
    if (!panelError) location.hash = "#/access/teams";
  }
</script>

{#if error}<LoadError {error} retry={loaded ? undefined : load} />{/if}

{#if !loaded}
  {#if !error}<Loading label="Loading teams" />{/if}
{:else}
  {#if open && !team && open !== removed}
    <Alert kind="warning" class="mb-6">There is no such team. It may have been deleted.</Alert>
  {/if}
  <div class="flex flex-wrap items-end justify-between gap-4 mb-6">
    <p class="text-muted-foreground max-w-xl text-sm">
      Grant a role to a team and every member has it. People can be in several teams; leaving one takes its access away.
    </p>
    {#if !creating}<Button onclick={() => (creating = true)}><Plus /> New team</Button>{/if}
  </div>

  {#if creating}
    <form class="rounded-lg bg-plate/70 p-4 mb-6 grid sm:grid-cols-[14rem_1fr_auto_auto] gap-3 items-end" onsubmit={create}>
      <div>
        <label for="team-name" class="label">Name</label>
        <input id="team-name" bind:value={newName} required pattern="[a-z0-9][a-z0-9._\-]*" maxlength="32" class="input" placeholder="platform" autocomplete="off" autocapitalize="off" title="Lowercase letters, digits, dots, dashes and underscores" />
      </div>
      <div>
        <label for="team-desc" class="label">Description <span class="font-normal text-muted-foreground">(optional)</span></label>
        <input id="team-desc" bind:value={newDescription} class="input" placeholder="Runs the shared infrastructure" />
      </div>
      <Button type="submit" disabled={!newName.trim()}>Create</Button>
      <Button variant="ghost" onclick={() => (creating = false)}>Cancel</Button>
    </form>
  {/if}

  {#if !teams.length && !creating}
    <div class="riveted px-7 py-10 text-center">
      <UsersRound class="w-8 h-8 mx-auto text-muted-foreground mb-3" />
      <p class="font-semibold">No teams yet</p>
      <p class="text-muted-foreground mt-1 text-sm max-w-md mx-auto">
        Teams make access manageable as people come and go: give the team "deployer on app shop", then add and remove people.
      </p>
    </div>
  {:else}
    <div class="grid md:grid-cols-2 xl:grid-cols-3 gap-4">
      {#each teams as t (t.id)}
        <a href="#/access/teams/{t.id}" class="riveted block px-5 py-4 hover:border-brass/60 transition-colors">
          <div class="flex items-baseline justify-between gap-3">
            <h3 class="font-slab text-lg font-semibold truncate">{t.name}</h3>
            <span class="text-[12.5px] text-muted-foreground whitespace-nowrap">{t.members.length} {t.members.length === 1 ? "member" : "members"}</span>
          </div>
          {#if t.description}<p class="text-[13px] text-muted-foreground truncate">{t.description}</p>{/if}
          <div class="flex -space-x-1.5 mt-3 h-7">
            {#each t.members.slice(0, 8) as id}
              {@const u = byId.get(id)}
              {#if u}<span class="ring-2 ring-card rounded-full"><Avatar name={name(u)} size="sm" state={avatarState(u)} /></span>{/if}
            {/each}
            {#if t.members.length > 8}<span class="text-[12px] text-muted-foreground self-center pl-3">+{t.members.length - 8}</span>{/if}
          </div>
          <div class="flex flex-wrap gap-1 mt-3">
            {#each t.grants as g}<GrantChip size="sm" role={g.role} scope={g.scope} />{:else}<span class="text-[12.5px] text-warning">No grants: membership gives nothing yet</span>{/each}
          </div>
        </a>
      {/each}
    </div>
  {/if}
{/if}

<Drawer open={!!team} title={team?.name ?? ""} subtitle={team ? `${team.members.length} ${team.members.length === 1 ? "member" : "members"}` : ""} onclose={() => (location.hash = "#/access/teams")}>
  {#if team}
    <div class="space-y-9">
      {#if panelError}<Alert>{panelError}</Alert>{/if}

      <section>
        <div class="flex items-start justify-between gap-3 mb-1">
          <h3 class="section-title">Access</h3>
          <ViewAsButton kind="team" id={team.id} name="a member of {team.name}" />
        </div>
        <p class="text-[13px] text-muted-foreground mb-3">Every member has these.</p>
        {#if team.grants.length}
          <div class="flex flex-wrap gap-1.5 mb-3">
            {#each team.grants as g (g.id)}
              <GrantChip role={g.role} scope={g.scope} onremove={() => run("remove the grant", () => api.grants.remove(g.id), "Grant removed")} />
            {/each}
          </div>
        {/if}
        <GrantForm {roles} current={teamGrants} onadd={(g) => run("add the grant", () => api.teams.grant(team.id, g), `Granted ${g.role} to ${team.name}`)} />
      </section>

      <section>
        <h3 class="section-title mb-3">Members</h3>
        <div class="relative mb-2">
          <Search class="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground pointer-events-none" />
          <input bind:value={memberQuery} class="input pl-9 h-9" placeholder="Find someone to add" aria-label="Find someone to add" />
        </div>
        {#if memberQuery.trim() && candidates.length}
          <ul class="rounded-md border bg-card divide-y mb-4">
            {#each candidates as u (u.id)}
              <li class="flex items-center gap-3 px-3 py-2">
                <Avatar name={name(u)} size="sm" />
                <span class="flex-1 min-w-0 truncate text-sm">{name(u)} <span class="text-muted-foreground font-mono text-[12px]">{u.username}</span></span>
                <Button size="sm" variant="outline" onclick={() => run("add the member", () => api.teams.addMember(team.id, u.id), `${name(u)} added`)}>
                  <Plus /> Add
                </Button>
              </li>
            {/each}
          </ul>
        {:else if memberQuery.trim()}
          <p class="text-sm text-muted-foreground mb-4">No one else matches.</p>
        {/if}
        <ul class="divide-y border-y">
          {#each team.members as id (id)}
            {@const u = byId.get(id)}
            {#if u}
              <li class="flex items-center gap-3 py-2">
                <Avatar name={name(u)} size="sm" state={avatarState(u)} />
                <a href="#/access/people/{u.id}" class="flex-1 min-w-0 truncate text-sm hover:underline">
                  {name(u)} <span class="text-muted-foreground font-mono text-[12px]">{u.username}</span>
                </a>
                <button
                  class="h-7 w-7 grid place-items-center rounded-md text-muted-foreground hover:text-destructive hover:bg-muted"
                  title="Remove {name(u)} from {team.name}"
                  aria-label="Remove {name(u)} from {team.name}"
                  onclick={() => run("remove the member", () => api.teams.removeMember(team.id, u.id), `${name(u)} removed`)}
                ><X class="w-4 h-4" /></button>
              </li>
            {/if}
          {:else}
            <li class="py-3 text-sm text-muted-foreground">No members yet.</li>
          {/each}
        </ul>
      </section>

      <section>
        <h3 class="section-title mb-3">Details</h3>
        <form
          class="space-y-3"
          onsubmit={(e) => {
            e.preventDefault();
            run("save the team", () => api.teams.update(team.id, editName.trim(), editDescription.trim()), "Team saved");
          }}
        >
          <div class="grid sm:grid-cols-[12rem_1fr] gap-3">
            <div>
              <label for="edit-team-name" class="label text-[13px]">Name</label>
              <input id="edit-team-name" bind:value={editName} class="input h-9" pattern="[a-z0-9][a-z0-9._\-]*" maxlength="32" />
            </div>
            <div>
              <label for="edit-team-desc" class="label text-[13px]">Description</label>
              <input id="edit-team-desc" bind:value={editDescription} class="input h-9" />
            </div>
          </div>
          <div class="flex justify-between">
            <Button size="sm" variant="ghost" class="hover:text-destructive" onclick={remove}><Trash2 /> Delete team</Button>
            <Button size="sm" variant="outline" type="submit" disabled={editName === team.name && editDescription === team.description}>Save</Button>
          </div>
        </form>
      </section>
    </div>
  {/if}
</Drawer>
