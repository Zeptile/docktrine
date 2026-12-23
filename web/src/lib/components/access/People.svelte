<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type PermissionInfo, type RoleDef, type Team, type UserView } from "$lib/api";
  import { me } from "$lib/session";
  import { toast } from "$lib/toast";
  import { confirmAction } from "$lib/confirm";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import LoadError from "./LoadError.svelte";
  import Loading from "../ui/Loading.svelte";
  import Avatar from "./Avatar.svelte";
  import GrantChip from "./GrantChip.svelte";
  import GrantForm from "./GrantForm.svelte";
  import PersonPanel from "./PersonPanel.svelte";
  import SignInPolicy from "./SignInPolicy.svelte";
  import InvitePanel from "./InvitePanel.svelte";
  import { personState, name, statusLine, type PersonState } from "./status";
  import { UserPlus, Search, ChevronRight, Ban, UsersRound, ShieldPlus, X } from "lucide-svelte";

  interface Props {
    // The person whose panel is open, by id
    open?: string;
  }
  let { open }: Props = $props();

  let users = $state<UserView[]>([]);
  let teams = $state<Team[]>([]);
  let roles = $state<RoleDef[]>([]);
  let catalog = $state<PermissionInfo[]>([]);
  let loaded = $state(false);
  let error = $state<string | null>(null);
  let inviting = $state(false);

  let query = $state("");
  let status = $state<"" | PersonState>("");
  let roleFilter = $state("");
  let teamFilter = $state("");
  let sort = $state<"name" | "seen">("name");

  // Bulk actions on the checked people
  let checked = $state<number[]>([]);
  let bulk = $state<"" | "team" | "grant">("");
  let bulkTeam = $state("");

  let myId = $derived($me?.user?.id);
  let person = $derived(open ? (users.find((u) => String(u.id) === open) ?? null) : null);
  let teamName = $derived(new Map(teams.map((t) => [t.id, t.name])));

  let counts = $derived({
    all: users.length,
    active: users.filter((u) => personState(u) === "active").length,
    invited: users.filter((u) => ["invited", "expired"].includes(personState(u))).length,
    suspended: users.filter((u) => personState(u) === "suspended").length,
    recent: users.filter((u) => u.last_seen_at && Date.now() - +new Date(u.last_seen_at) < 7 * 864e5).length,
  });

  let visible = $derived.by(() => {
    const q = query.trim().toLowerCase();
    const list = users.filter((u) => {
      const st = personState(u);
      if (status && (status === "invited" ? !["invited", "expired"].includes(st) : st !== status)) return false;
      if (roleFilter && !u.access.grants.some((g) => g.role === roleFilter)) return false;
      if (teamFilter && !u.teams.includes(+teamFilter)) return false;
      if (q && ![u.username, u.display_name, ...u.teams.map((t) => teamName.get(t) ?? "")].some((f) => f.toLowerCase().includes(q)))
        return false;
      return true;
    });
    return list.sort((a, b) =>
      sort === "name"
        ? name(a).localeCompare(name(b))
        : (b.last_seen_at ?? "").localeCompare(a.last_seen_at ?? "")
    );
  });
  let allChecked = $derived(visible.length > 0 && visible.every((u) => checked.includes(u.id)));

  onMount(load);

  async function load() {
    try {
      [users, teams, roles, catalog] = await Promise.all([
        api.users.list(),
        api.teams.list(),
        api.roles.list(),
        api.roles.permissions(),
      ]);
      checked = checked.filter((id) => users.some((u) => u.id === id));
      error = null;
      loaded = true;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load people";
    }
  }

  function toggleAll() {
    checked = allChecked ? [] : visible.map((u) => u.id);
  }

  // Runs one call per checked person, and says how it went
  async function forEach(what: string, fn: (u: UserView) => Promise<unknown>) {
    const targets = users.filter((u) => checked.includes(u.id));
    const failed: string[] = [];
    for (const u of targets) {
      try {
        await fn(u);
      } catch (e) {
        failed.push(`${name(u)}: ${e instanceof ApiError ? e.message : "failed"}`);
      }
    }
    await load();
    if (failed.length) error = `Couldn't ${what} for ${failed.length} of ${targets.length}: ${failed.join("; ")}`;
    else toast(`Done for ${targets.length} ${targets.length === 1 ? "person" : "people"}`);
    bulk = "";
  }

  async function bulkSuspend() {
    const n = checked.filter((id) => id !== myId).length;
    const ok = await confirmAction({
      title: `Suspend ${n} ${n === 1 ? "person" : "people"}?`,
      message: "They're signed out, and can't sign in or use their API keys until reinstated. You're skipped if checked.",
      confirmLabel: "Suspend",
      danger: true,
    });
    if (!ok) return;
    checked = checked.filter((id) => id !== myId);
    forEach("suspend", (u) => (u.suspended_at ? Promise.resolve() : api.users.suspend(u.id, "")));
  }

  const openPerson = (u: UserView) => (location.hash = `#/access/people/${u.id}`);
  const closePerson = () => (location.hash = "#/access/people");
</script>

{#if error}<LoadError {error} retry={loaded ? undefined : load} />{/if}

{#if !loaded}
  {#if !error}<Loading label="Loading people" />{/if}
{:else}
  {#if open && !person}
    <Alert kind="warning" class="mb-6">There is no such person. They may have been removed.</Alert>
  {/if}
  <!-- Who's here, at a glance; each figure filters the list -->
  <div class="flex flex-wrap items-end justify-between gap-4 mb-6">
    <dl class="flex flex-wrap gap-x-8 gap-y-2">
      {#each [
        { id: "", label: "People", n: counts.all },
        { id: "active", label: "Active", n: counts.active },
        { id: "invited", label: "Invited", n: counts.invited },
        { id: "suspended", label: "Suspended", n: counts.suspended },
      ] as stat}
        <button
          class="text-left group"
          onclick={() => (status = stat.id as typeof status)}
          aria-pressed={status === stat.id}
        >
          <dt class="text-[12px] uppercase tracking-wider {status === stat.id ? 'text-foreground font-semibold' : 'text-muted-foreground group-hover:text-foreground'}">{stat.label}</dt>
          <dd class="font-slab text-2xl font-bold tabular-nums {status === stat.id ? 'underline decoration-brass decoration-2 underline-offset-4' : ''}">{stat.n}</dd>
        </button>
      {/each}
      <div class="text-left">
        <dt class="text-[12px] uppercase tracking-wider text-muted-foreground">Seen this week</dt>
        <dd class="font-slab text-2xl font-bold tabular-nums text-muted-foreground">{counts.recent}</dd>
      </div>
    </dl>
    <Button onclick={() => (inviting = true)}><UserPlus /> Invite someone</Button>
  </div>

  {#if users.length === 0}
    <div class="riveted px-7 py-10 text-center">
      <p class="font-semibold">No one can sign in with a password yet.</p>
      <p class="text-muted-foreground mt-1 mb-5">Invite yourself first, as an admin, then open the link to choose your password.</p>
      <Button onclick={() => (inviting = true)}><UserPlus /> Invite yourself</Button>
    </div>
  {:else}
    <SignInPolicy {users} />
    <!-- Filters -->
    <div class="flex flex-wrap items-center gap-2 mb-3">
      <div class="relative flex-1 min-w-56 max-w-sm">
        <Search class="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground pointer-events-none" />
        <input bind:value={query} class="input pl-9 h-9" placeholder="Search names, usernames, teams" aria-label="Search people" />
      </div>
      <select bind:value={roleFilter} class="input h-9 w-auto text-[13px]" aria-label="Filter by role">
        <option value="">Any role</option>
        {#each roles as r}<option value={r.name}>{r.name}</option>{/each}
      </select>
      {#if teams.length}
        <select bind:value={teamFilter} class="input h-9 w-auto text-[13px]" aria-label="Filter by team">
          <option value="">Any team</option>
          {#each teams as t}<option value={String(t.id)}>{t.name}</option>{/each}
        </select>
      {/if}
      <select bind:value={sort} class="input h-9 w-auto text-[13px]" aria-label="Sort">
        <option value="name">By name</option>
        <option value="seen">Recently seen</option>
      </select>
      {#if query || status || roleFilter || teamFilter}
        <Button size="sm" variant="ghost" onclick={() => { query = ""; status = ""; roleFilter = ""; teamFilter = ""; }}>
          <X /> Clear
        </Button>
      {/if}
    </div>

    <!-- Bulk actions -->
    {#if checked.length}
      <div class="sticky top-[calc(var(--header)+0.5rem)] z-10 mb-3 rounded-md bg-iron text-iron-foreground px-4 py-2 flex flex-wrap items-center gap-2 text-sm shadow-md">
        <span class="font-semibold mr-2">{checked.length} selected</span>
        <Button size="sm" variant="ghost" class="text-iron-foreground hover:bg-white/10 hover:text-iron-foreground" onclick={() => (bulk = bulk === "team" ? "" : "team")}>
          <UsersRound /> Add to team
        </Button>
        <Button size="sm" variant="ghost" class="text-iron-foreground hover:bg-white/10 hover:text-iron-foreground" onclick={() => (bulk = bulk === "grant" ? "" : "grant")}>
          <ShieldPlus /> Grant a role
        </Button>
        <Button size="sm" variant="ghost" class="text-iron-foreground hover:bg-white/10 hover:text-iron-foreground" onclick={bulkSuspend}>
          <Ban /> Suspend
        </Button>
        <button class="ml-auto text-iron-muted hover:text-iron-foreground text-[13px]" onclick={() => { checked = []; bulk = ""; }}>Clear selection</button>
      </div>
      {#if bulk === "team"}
        <form
          class="mb-3 flex gap-2 items-center"
          onsubmit={(e) => {
            e.preventDefault();
            const t = teams.find((x) => x.id === +bulkTeam);
            if (t) forEach("add to the team", (u) => (u.teams.includes(t.id) ? Promise.resolve() : api.teams.addMember(t.id, u.id)));
          }}
        >
          <select bind:value={bulkTeam} class="input h-9 w-auto" aria-label="Team">
            <option value="">Choose a team…</option>
            {#each teams as t}<option value={String(t.id)}>{t.name}</option>{/each}
          </select>
          <Button type="submit" size="sm" class="h-9" disabled={!bulkTeam}>Add {checked.length}</Button>
          {#if !teams.length}<span class="text-sm text-muted-foreground">No teams yet: <a class="text-link hover:underline" href="#/access/teams">make one</a>.</span>{/if}
        </form>
      {:else if bulk === "grant"}
        <div class="mb-3 max-w-2xl">
          <GrantForm {roles} label="Grant to {checked.length}" onadd={(g) => forEach("grant", (u) => api.users.grant(u.id, g).catch((e) => {
            if (e instanceof ApiError && e.status === 409) return; // already held
            throw e;
          }))} />
        </div>
      {/if}
    {/if}

    <!-- The list -->
    <div class="relative riveted overflow-x-auto">
      <table class="w-full text-sm">
        <thead>
          <tr class="text-left text-[12px] uppercase tracking-wider text-muted-foreground border-b">
            <th class="w-11 pl-4 pr-2 py-2.5">
              <input type="checkbox" checked={allChecked} onchange={toggleAll} aria-label="Select all shown" class="accent-[rgb(var(--brass))]" />
            </th>
            <th class="py-2.5 pr-4 font-medium">Person</th>
            <th class="py-2.5 pr-4 font-medium hidden sm:table-cell">Access</th>
            <th class="py-2.5 pr-4 font-medium hidden lg:table-cell">Teams</th>
            <th class="py-2.5 pr-4 font-medium hidden md:table-cell">Status</th>
            <th class="w-8"><span class="sr-only">Open</span></th>
          </tr>
        </thead>
        <tbody>
          {#each visible as u (u.id)}
            {@const st = personState(u)}
            <tr
              class="border-b last:border-0 hover:bg-muted/50 cursor-pointer {checked.includes(u.id) ? 'bg-brass/5' : ''} {st === 'suspended' ? 'opacity-70' : ''}"
              onclick={() => openPerson(u)}
            >
              <td class="pl-4 pr-2 py-3" onclick={(e) => e.stopPropagation()}>
                <input type="checkbox" value={u.id} bind:group={checked} aria-label="Select {name(u)}" class="accent-[rgb(var(--brass))]" />
              </td>
              <td class="py-3 pr-4">
                <div class="flex items-center gap-3 min-w-0 max-sm:max-w-[calc(100vw-9rem)]">
                  <Avatar name={name(u)} state={st === "suspended" ? "suspended" : st === "active" ? "active" : "invited"} />
                  <div class="min-w-0">
                    <a href="#/access/people/{u.id}" class="font-medium truncate block hover:underline" onclick={(e) => e.stopPropagation()}>
                      {name(u)}
                      {#if u.id === myId}<span class="text-xs font-normal text-muted-foreground ml-1">you</span>{/if}
                    </a>
                    <div class="text-[12.5px] text-muted-foreground truncate font-mono">{u.username}</div>
                  </div>
                </div>
                <div class="sm:hidden mt-2 max-w-[calc(100vw-9rem)]">{@render access(u)}</div>
                {#if st !== "active"}<div class="sm:hidden mt-1.5 text-[12.5px] {st === 'suspended' ? 'text-destructive' : 'text-warning'}">{statusLine(u)}</div>{/if}
              </td>
              <td class="py-3 pr-4 hidden sm:table-cell">{@render access(u)}</td>
              <td class="py-3 pr-4 hidden lg:table-cell text-[13px] text-muted-foreground">
                {u.teams.map((t) => teamName.get(t)).filter(Boolean).join(", ") || "—"}
              </td>
              <td class="py-3 pr-4 hidden md:table-cell text-[13px] whitespace-nowrap">
                <span class="inline-flex items-center gap-1.5 {st === 'suspended' ? 'text-destructive' : st === 'active' ? 'text-muted-foreground' : 'text-warning'}">
                  {#if st === "suspended"}<Ban class="w-3.5 h-3.5" />{/if}
                  {statusLine(u)}
                </span>
              </td>
              <td class="pr-3 text-muted-foreground"><ChevronRight class="w-4 h-4" /></td>
            </tr>
          {:else}
            <tr><td colspan="6" class="py-10 text-center text-muted-foreground">No one matches these filters.</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    <p class="text-[12.5px] text-muted-foreground mt-2">
      {visible.length === users.length ? `${users.length} people` : `${visible.length} of ${users.length} people`}
    </p>
  {/if}
{/if}

<PersonPanel {person} {roles} {teams} {catalog} onchange={load} onclose={closePerson} />
<InvitePanel open={inviting} {roles} {teams} firstUser={loaded && users.length === 0 && !$me?.user} onclose={() => (inviting = false)} oninvited={load} />

{#snippet access(u: UserView)}
  {@const own = u.access.grants.filter((g) => !g.team)}
  {@const viaTeams = u.access.grants.filter((g) => g.team)}
  <div class="flex flex-wrap gap-1 max-w-md">
    {#each own.slice(0, 3) as g}<GrantChip size="sm" role={g.role} scope={g.scope} />{/each}
    {#if own.length > 3}<span class="text-[12px] text-muted-foreground self-center">+{own.length - 3} more</span>{/if}
    {#if viaTeams.length}
      <span class="text-[12px] text-muted-foreground self-center">{own.length ? "+" : ""}{viaTeams.length} via {new Set(viaTeams.map((g) => g.team)).size === 1 ? "team " + viaTeams[0].team : "teams"}</span>
    {/if}
    {#if !u.access.grants.length}<span class="text-[12.5px] text-warning">no access</span>{/if}
  </div>
{/snippet}
