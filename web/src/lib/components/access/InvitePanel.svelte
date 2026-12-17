<script lang="ts">
  import { api, ApiError, type Grant, type NewGrant, type RoleDef, type Team } from "$lib/api";
  import { scopePhrase } from "$lib/access";
  import { parseScope } from "./scope";
  import Drawer from "../ui/Drawer.svelte";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import GrantForm from "./GrantForm.svelte";
  import GrantChip from "./GrantChip.svelte";
  import InviteLink from "./InviteLink.svelte";
  import { inviteURL } from "./status";
  import { UserPlus } from "lucide-svelte";

  interface Props {
    open: boolean;
    roles: RoleDef[];
    teams: Team[];
    // The first account, made with an API key, should be an admin
    firstUser?: boolean;
    onclose: () => void;
    oninvited: () => void;
  }
  let { open, roles, teams, firstUser = false, onclose, oninvited }: Props = $props();

  let username = $state("");
  let displayName = $state("");
  let grants = $state<NewGrant[]>([]);
  let chosenTeams = $state<number[]>([]);
  let busy = $state(false);
  let error = $state<string | null>(null);
  let link = $state<{ url: string; who: string } | null>(null);

  // Common starting points
  const presets = [
    { label: "Viewer everywhere", grants: [{ role: "viewer", scope: "*" }] },
    { label: "Deployer everywhere", grants: [{ role: "deployer", scope: "*" }] },
    { label: "Admin everywhere", grants: [{ role: "admin", scope: "*" }] },
  ];

  $effect(() => {
    if (open) {
      username = "";
      displayName = "";
      grants = firstUser ? [{ role: "admin", scope: "*" }] : [];
      chosenTeams = [];
      error = null;
      link = null;
    }
  });

  // What the invite gives so far, teams included
  let current = $derived.by(() => {
    const held = (role: string, scope: Grant["scope"], team?: string): Grant => ({
      role, scope, team, permissions: roles.find((r) => r.name === role)?.permissions ?? [],
    });
    return [
      ...grants.map((g) => held(g.role, parseScope(g.scope))),
      ...teams.filter((t) => chosenTeams.includes(t.id)).flatMap((t) => t.grants.map((g) => held(g.role, g.scope, t.name))),
    ];
  });

  function addGrant(g: NewGrant) {
    if (!grants.some((x) => x.role === g.role && x.scope === g.scope)) grants = [...grants, g];
  }

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    error = null;
    try {
      const u = await api.users.create({
        username: username.trim(),
        display_name: displayName.trim(),
        grants,
        teams: chosenTeams,
      });
      link = { url: inviteURL(u.invite_token), who: u.display_name || u.username };
      oninvited();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't create the invite";
    } finally {
      busy = false;
    }
  }
</script>

<Drawer {open} title="Invite someone" subtitle="They choose their password from a one-time link" {onclose}>
  {#if link}
    <InviteLink url={link.url} who={link.who} />
    <div class="flex gap-2 mt-6">
      <Button variant="outline" onclick={() => { link = null; username = ""; displayName = ""; }}>
        <UserPlus /> Invite another
      </Button>
      <Button variant="ghost" onclick={onclose}>Close</Button>
    </div>
  {:else}
    <form id="invite-form" class="space-y-7" onsubmit={submit}>
      {#if error}<Alert>{error}</Alert>{/if}
      <div class="grid sm:grid-cols-2 gap-4">
        <div>
          <label for="inv-username" class="label">Username</label>
          <input
            id="inv-username"
            bind:value={username}
            required
            pattern="[a-z0-9][a-z0-9._\-]*"
            maxlength="32"
            title="Lowercase letters, digits, dots, dashes and underscores"
            class="input"
            placeholder="alex"
            autocomplete="off"
            autocapitalize="off"
          />
        </div>
        <div>
          <label for="inv-name" class="label">Name <span class="text-muted-foreground font-normal">(optional)</span></label>
          <input id="inv-name" bind:value={displayName} class="input" placeholder="Alex Martin" autocomplete="off" />
        </div>
      </div>

      <section>
        <h3 class="font-semibold">Access</h3>
        <p class="text-[13px] text-muted-foreground mb-3">
          What they may do, and where. Teams add their own grants. Without any, they can sign in but see nothing.
        </p>
        <div class="flex flex-wrap gap-1.5 mb-3">
          {#each presets as p}
            <button
              type="button"
              class="h-7 px-2.5 rounded-full border text-[12.5px] hover:border-brass hover:bg-brass/10"
              onclick={() => (grants = [...p.grants])}>{p.label}</button
            >
          {/each}
        </div>
        {#if grants.length}
          <div class="flex flex-wrap gap-1.5 mb-3">
            {#each grants as g, i}
              <GrantChip role={g.role} scope={parseScope(g.scope)} onremove={() => (grants = grants.filter((_, j) => j !== i))} />
            {/each}
          </div>
        {/if}
        <GrantForm {roles} onadd={addGrant} label="Add" {current} />
      </section>

      {#if teams.length}
        <section>
          <h3 class="font-semibold">Teams</h3>
          <p class="text-[13px] text-muted-foreground mb-3">They get every grant of the teams they're in.</p>
          <div class="grid sm:grid-cols-2 gap-2">
            {#each teams as t}
              <label class="flex items-start gap-2.5 rounded-md border bg-card px-3 py-2 cursor-pointer hover:border-foreground/30 has-[:checked]:border-brass">
                <input type="checkbox" class="mt-1 accent-[rgb(var(--brass))]" value={t.id} bind:group={chosenTeams} />
                <span class="min-w-0">
                  <span class="font-medium text-sm">{t.name}</span>
                  <span class="block text-[12px] text-muted-foreground truncate">
                    {t.grants.length ? t.grants.map((g) => `${g.role} ${scopePhrase(g.scope)}`).join(", ") : "no grants yet"}
                  </span>
                </span>
              </label>
            {/each}
          </div>
        </section>
      {/if}
    </form>
  {/if}
  {#snippet footer()}
    {#if !link}
      <div class="flex justify-end gap-2">
        <Button variant="ghost" onclick={onclose}>Cancel</Button>
        <Button type="submit" form="invite-form" disabled={busy || !username.trim()}><UserPlus /> Create invite link</Button>
      </div>
    {/if}
  {/snippet}
</Drawer>
