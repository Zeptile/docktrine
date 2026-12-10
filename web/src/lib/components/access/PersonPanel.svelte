<script lang="ts">
  import { api, ApiError, type AuditEvent, type NewGrant, type PermissionInfo, type RoleDef, type Team, type UserView } from "$lib/api";
  import { scopeLabel, permissionGroups, appliesAt } from "$lib/access";
  import { me, loadMe, canEverywhere } from "$lib/session";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { timeAgo } from "$lib/format";
  import { verb, targetLabel } from "$lib/audit";
  import Drawer from "../ui/Drawer.svelte";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Avatar from "./Avatar.svelte";
  import GrantChip from "./GrantChip.svelte";
  import GrantForm from "./GrantForm.svelte";
  import InviteLink from "./InviteLink.svelte";
  import { personState, name, statusLine, inviteURL } from "./status";
  import { KeyRound, Ban, RotateCcw, Trash2, Plus, X, ChevronRight, ShieldAlert } from "lucide-svelte";

  interface Props {
    person: UserView | null;
    roles: RoleDef[];
    teams: Team[];
    catalog: PermissionInfo[];
    onchange: () => Promise<void>;
    onclose: () => void;
  }
  let { person, roles, teams, catalog, onchange, onclose }: Props = $props();

  let error = $state<string | null>(null);
  let link = $state<{ url: string; reset: boolean } | null>(null);
  let displayName = $state("");
  let suspending = $state(false);
  let reason = $state("");
  let addTeam = $state("");
  let activity = $state<AuditEvent[]>([]);
  let showEffective = $state(false);
  let lastId = 0;

  let isMe = $derived(!!person && person.id === $me?.user?.id);
  let pstate = $derived(person ? personState(person) : "active");
  let memberOf = $derived(person ? teams.filter((t) => person.teams.includes(t.id)) : []);
  let notIn = $derived(person ? teams.filter((t) => !person.teams.includes(t.id)) : []);
  let teamGrants = $derived(person ? person.access.grants.filter((g) => g.team) : []);

  // Each permission held, and where
  let effective = $derived.by(() => {
    if (!person) return [];
    return permissionGroups(catalog)
      .map((group) => ({
        name: group.name,
        items: group.items
          .map((p) => {
            const where = person.access.grants
              // A permission a grant's scope can't reach adds nothing
              .filter((g) => g.permissions.includes(p.id) && appliesAt(p, g.scope.kind))
              .map((g) => (g.scope.kind === "global" ? "everywhere" : scopeLabel(g.scope)));
            // Anything narrower than everywhere adds nothing next to it
            return { p, where: where.includes("everywhere") ? ["everywhere"] : [...new Set(where)] };
          })
          .filter((x) => x.where.length),
      }))
      .filter((g) => g.items.length);
  });

  $effect(() => {
    if (person && person.id !== lastId) {
      lastId = person.id;
      displayName = person.display_name;
      error = null;
      link = null;
      suspending = false;
      reason = "";
      showEffective = false;
      activity = [];
      if ($canEverywhere("audit.view")) {
        api.audit.list({ actor_id: person.id, limit: 8 }).then((r) => (activity = r.events), () => {});
      }
    }
  });

  async function run(what: string, fn: () => Promise<unknown>, done?: string) {
    error = null;
    try {
      await fn();
      if (done) toast(done);
      await onchange();
      if (isMe) await loadMe();
    } catch (e) {
      error = e instanceof ApiError ? e.message : `Couldn't ${what}`;
    }
  }

  const grant = (g: NewGrant) => run("add the grant", () => api.users.grant(person!.id, g), `Granted ${g.role}`);

  async function removeGrant(id: number, role: string) {
    if (isMe && role === "admin") {
      const ok = await confirmAction({
        title: "Remove your own admin grant?",
        message: "You may lose access to this page. Another admin can give it back.",
        confirmLabel: "Remove",
        danger: true,
      });
      if (!ok) return;
    }
    run("remove the grant", () => api.grants.remove(id), "Grant removed");
  }

  async function saveName(e: SubmitEvent) {
    e.preventDefault();
    run("rename", () => api.users.update(person!.id, displayName.trim()), "Name saved");
  }

  async function reset() {
    const ok = await confirmAction({
      title: `Reset ${name(person!)}'s password?`,
      message: "Signs them out everywhere and makes a new link for choosing a password. Their API keys keep working.",
      confirmLabel: "Reset password",
    });
    if (!ok) return;
    error = null;
    try {
      const r = await api.users.reset(person!.id);
      link = { url: inviteURL(r.invite_token), reset: !person!.invited };
      await onchange();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't reset the password";
    }
  }

  async function suspend(e: SubmitEvent) {
    e.preventDefault();
    await run("suspend", () => api.users.suspend(person!.id, reason.trim()), `${name(person!)} suspended`);
    suspending = false;
  }

  async function remove() {
    const ok = await confirmAction({
      title: `Remove ${name(person!)}?`,
      message:
        "Their grants, team memberships and API keys go with them. Deploy history and the audit log keep their name. To keep all that and only lock them out, suspend them instead.",
      confirmLabel: "Remove user",
      danger: true,
    });
    if (!ok) return;
    error = null;
    try {
      await api.users.remove(person!.id);
      toast(`${name(person!)} removed`);
      onclose();
      await onchange();
      if (isMe) await loadMe();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't remove the user";
    }
  }
</script>

<Drawer open={!!person} title={person ? name(person) : ""} {onclose}>
  {#snippet header()}
    {#if person}
      <div class="flex items-center gap-3.5">
        <Avatar name={name(person)} state={pstate === "suspended" ? "suspended" : pstate === "active" ? "active" : "invited"} size="lg" />
        <div class="min-w-0">
          <h2 class="font-slab text-xl font-bold truncate">
            {name(person)}
            {#if isMe}<span class="text-xs font-sans font-normal text-iron-muted ml-1">you</span>{/if}
          </h2>
          <p class="text-sm text-iron-muted truncate font-mono">{person.username}</p>
          <p class="text-[12px] text-iron-muted mt-0.5">{statusLine(person)} · joined {timeAgo(person.created_at)}</p>
        </div>
      </div>
    {/if}
  {/snippet}

  {#if person}
    <div class="space-y-9">
      {#if error}<Alert>{error}</Alert>{/if}
      {#if link}<InviteLink url={link.url} who={name(person)} reset={link.reset} ondone={() => (link = null)} />{/if}

      {#if pstate === "suspended"}
        <div class="rounded-lg border-l-[3px] border-destructive bg-destructive/5 px-4 py-3 flex flex-wrap items-center gap-3">
          <Ban class="w-5 h-5 text-destructive shrink-0" />
          <div class="flex-1 min-w-48 text-sm">
            <div class="font-semibold">Suspended {timeAgo(person.suspended_at)}{person.suspended_by ? ` by ${person.suspended_by}` : ""}</div>
            <div class="text-muted-foreground">
              {person.suspend_reason || "No reason given."} They can't sign in and their API keys are refused. Their access is kept for when they return.
            </div>
          </div>
          <Button size="sm" variant="outline" onclick={() => run("reinstate", () => api.users.reinstate(person.id), `${name(person)} reinstated`)}>
            <RotateCcw /> Reinstate
          </Button>
        </div>
      {:else if pstate === "invited" || pstate === "expired"}
        <div class="rounded-lg border-l-[3px] border-brass bg-brass/5 px-4 py-3 flex flex-wrap items-center gap-3 text-sm">
          <div class="flex-1 min-w-48">
            <div class="font-semibold">{pstate === "expired" ? "Their invite expired" : "Waiting for them to choose a password"}</div>
            <div class="text-muted-foreground">{pstate === "expired" ? "Make a new link and send it to them." : statusLine(person) + "."}</div>
          </div>
          <Button size="sm" variant="outline" onclick={reset}><KeyRound /> New link</Button>
        </div>
      {/if}

      <!-- Access -->
      <section>
        <div class="flex items-baseline justify-between gap-3 mb-3">
          <h3 class="section-title">Access</h3>
          <span class="text-[13px] text-muted-foreground">
            {person.summary === "custom" ? "custom access" : person.summary === "none" ? "no access yet" : `${person.summary} everywhere`}
          </span>
        </div>
        {#if person.grants.length}
          <div class="flex flex-wrap gap-1.5 mb-3">
            {#each person.grants as g (g.id)}
              <GrantChip role={g.role} scope={g.scope} onremove={() => removeGrant(g.id, g.role)} />
            {/each}
          </div>
        {:else}
          <p class="text-sm text-muted-foreground mb-3">No grants of their own{teamGrants.length ? "; everything comes from their teams" : ""}.</p>
        {/if}
        {#if teamGrants.length}
          <p class="text-[12.5px] text-muted-foreground mb-1.5">Through teams</p>
          <div class="flex flex-wrap gap-1.5 mb-3">
            {#each teamGrants as g}<GrantChip role={g.role} scope={g.scope} team={g.team} />{/each}
          </div>
        {/if}
        <GrantForm {roles} onadd={grant} />

        {#if effective.length}
          <button
            class="mt-4 flex items-center gap-1 text-[13px] text-link hover:underline"
            onclick={() => (showEffective = !showEffective)}
            aria-expanded={showEffective}
          >
            <ChevronRight class="w-3.5 h-3.5 transition-transform {showEffective ? 'rotate-90' : ''}" />
            What this adds up to
          </button>
          {#if showEffective}
            <dl class="mt-3 rounded-md border bg-card divide-y text-[13px]">
              {#each effective as group}
                <div class="px-3 py-2">
                  <dt class="text-[11px] uppercase tracking-wider text-muted-foreground mb-1">{group.name}</dt>
                  {#each group.items as { p, where }}
                    <dd class="flex gap-3 py-0.5">
                      <span class="w-40 shrink-0 {p.id.startsWith('servers.shell') || p.global_only ? 'font-semibold' : ''}">{p.label}</span>
                      <span class="text-muted-foreground font-mono text-[12px] min-w-0 break-words">{where.join(", ")}</span>
                    </dd>
                  {/each}
                </div>
              {/each}
            </dl>
          {/if}
        {/if}
      </section>

      <!-- Teams -->
      <section>
        <h3 class="section-title mb-3">Teams</h3>
        <div class="flex flex-wrap items-center gap-1.5">
          {#each memberOf as t (t.id)}
            <span class="inline-flex items-center h-7 rounded-full border bg-card pl-3 pr-1 text-[13px]">
              <a href="#/access/teams/{t.id}" class="hover:underline">{t.name}</a>
              <button
                class="ml-1 h-5 w-5 grid place-items-center rounded-full text-muted-foreground hover:bg-destructive hover:text-destructive-foreground"
                aria-label="Remove from {t.name}"
                title="Remove from {t.name}"
                onclick={() => run("leave the team", () => api.teams.removeMember(t.id, person.id), `Removed from ${t.name}`)}
              ><X class="w-3 h-3" /></button>
            </span>
          {:else}
            <span class="text-sm text-muted-foreground mr-2">Not in any team.</span>
          {/each}
          {#if notIn.length}
            <form
              class="inline-flex items-center gap-1"
              onsubmit={(e) => {
                e.preventDefault();
                const t = teams.find((x) => x.id === +addTeam);
                if (t) run("join the team", () => api.teams.addMember(t.id, person.id), `Added to ${t.name}`).then(() => (addTeam = ""));
              }}
            >
              <select bind:value={addTeam} class="input h-7 py-0 text-[13px] w-auto" aria-label="Add to a team">
                <option value="">Add to team…</option>
                {#each notIn as t}<option value={String(t.id)}>{t.name}</option>{/each}
              </select>
              <Button type="submit" size="sm" variant="ghost" class="h-7" disabled={!addTeam} aria-label="Add"><Plus /></Button>
            </form>
          {/if}
        </div>
      </section>

      <!-- Profile -->
      <section>
        <h3 class="section-title mb-3">Profile</h3>
        <form class="flex flex-wrap items-end gap-2" onsubmit={saveName}>
          <div class="flex-1 min-w-48">
            <label for="person-name" class="label text-[13px]">Display name</label>
            <input id="person-name" bind:value={displayName} class="input h-9" placeholder={person.username} />
          </div>
          <Button type="submit" size="sm" variant="outline" class="h-9" disabled={displayName.trim() === person.display_name}>Save</Button>
        </form>
        <p class="hint">{person.keys} API {person.keys === 1 ? "key" : "keys"}; they act with this access.</p>
      </section>

      {#if $canEverywhere("audit.view")}
        <section>
          <div class="flex items-baseline justify-between mb-2">
            <h3 class="section-title">Recent activity</h3>
            <a href="#/access/audit/actor_id={person.id}" class="text-[13px] text-link hover:underline">Full history</a>
          </div>
          {#if activity.length}
            <ol class="text-[13px] divide-y border-y">
              {#each activity as e (e.id)}
                <li class="py-1.5 flex items-baseline gap-2">
                  <span class="light {e.outcome === 'ok' ? 'light-live' : 'light-failed'} self-center"></span>
                  <span class="min-w-0 flex-1 truncate">
                    {#if e.outcome !== "ok" && !e.action.startsWith("auth.")}<span class="text-destructive">{e.outcome === "denied" ? "refused:" : "failed:"}</span>{/if}
                    {verb(e.action)}
                    {#if e.target !== `user:${e.actor}`}<span class="font-mono text-[12px]">{targetLabel(e.target)}</span>{/if}
                  </span>
                  <span class="text-muted-foreground whitespace-nowrap text-[12px]">{timeAgo(e.at)}</span>
                </li>
              {/each}
            </ol>
          {:else}
            <p class="text-sm text-muted-foreground">Nothing recorded yet.</p>
          {/if}
        </section>
      {/if}

      <!-- Account actions -->
      <section class="border-t pt-6">
        <h3 class="section-title mb-1 flex items-center gap-2"><ShieldAlert class="w-4 h-4" /> Account</h3>
        <p class="text-[13px] text-muted-foreground mb-4">Suspending keeps their access and history, and can be undone. Removing can't.</p>
        {#if suspending}
          <form class="rounded-md border border-destructive/50 bg-card p-3 space-y-2" onsubmit={suspend}>
            <label for="suspend-reason" class="label text-[13px]">Reason <span class="font-normal text-muted-foreground">(optional, shown to admins)</span></label>
            <input id="suspend-reason" bind:value={reason} class="input h-9" placeholder="Left the company" maxlength="200" />
            <div class="flex gap-2 justify-end">
              <Button size="sm" variant="ghost" onclick={() => (suspending = false)}>Cancel</Button>
              <Button size="sm" variant="destructive" type="submit"><Ban /> Suspend {name(person)}</Button>
            </div>
          </form>
        {:else}
          <div class="flex flex-wrap gap-2">
            {#if pstate === "active"}
              <Button size="sm" variant="outline" onclick={reset}><KeyRound /> Reset password</Button>
            {/if}
            {#if pstate !== "suspended" && !isMe}
              <Button size="sm" variant="outline" class="hover:text-destructive hover:border-destructive" onclick={() => (suspending = true)}>
                <Ban /> Suspend
              </Button>
            {/if}
            <Button size="sm" variant="ghost" class="hover:text-destructive" onclick={remove}><Trash2 /> Remove</Button>
          </div>
        {/if}
      </section>
    </div>
  {/if}
</Drawer>
