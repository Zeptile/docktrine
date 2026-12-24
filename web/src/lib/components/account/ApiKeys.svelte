<script lang="ts">
  // One's API keys (everyone's with keys.manage): made, renewed, limited to
  // addresses, given an owner and revoked here
  import { onMount } from "svelte";
  import { api, type ApiKeyInfo, type ApiKeyChange, type UserView, ApiError } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { expiryLabel, lifetimes, lifetimeLabel, parseAddresses } from "$lib/keys";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { canEverywhere } from "$lib/session";
  import Button from "../ui/Button.svelte";
  import ViewAsButton from "../ViewAsButton.svelte";
  import Alert from "../ui/Alert.svelte";
  import { Plus, Trash2, Pencil, Copy, Check, RefreshCw, UserPlus } from "lucide-svelte";

  // The key just made, shown once; the MCP command on the page uses it too
  let { created = $bindable() }: { created: { name: string; key: string } | null } = $props();

  let error = $state<string | null>(null);
  let keys = $state<ApiKeyInfo[]>([]);
  let loaded = $state(false);
  // Admins see everyone's keys, and set how long new ones last
  let manager = $derived($canEverywhere("keys.manage"));

  // Days new keys last by default; 0: they don't expire
  let defaultDays = $state(90);
  let editingDefault = $state(false);
  let defaultChoice = $state("90");

  let name = $state("");
  let lasts = $state("default");
  let from = $state("");
  let unattended = $state(false);
  let creating = $state(false);
  let copied = $state(false);

  let editing = $state<number | null>(null);
  let edit = $state({ name: "", lasts: "keep", from: "", unattended: false });
  let busy = $state<number | null>(null);

  // Keys without an owner, from before there were users: each can be given
  // to one. Without users.manage there's no list to choose from
  let hasUsers = $state(false);
  let people = $state<UserView[] | null>(null);
  let assigning = $state<number | null>(null);
  let assignee = $state("");
  let ownerless = $derived(hasUsers ? keys.filter((k) => !k.owner).length : 0);

  // The usual lengths, and the default when it's another
  let choices = $derived([...new Set([...lifetimes, ...(defaultDays ? [defaultDays] : [])])].sort((a, b) => a - b));

  const message = (e: unknown, fallback: string) => (e instanceof ApiError ? e.message : fallback);

  onMount(() => {
    load();
    api.keys.settings().then((s) => (defaultDays = s.expiry_days), () => {});
    if (manager) api.auth.status().then((s) => (hasUsers = s.has_users), () => {});
    if (manager && $canEverywhere("users.manage")) {
      api.users.list().then((list) => (people = list.filter((u) => !u.suspended_at)), () => {});
    }
  });

  async function load() {
    try {
      keys = await api.keys.list();
      loaded = true;
    } catch (e) {
      error = message(e, "Couldn't load API keys");
    }
  }

  async function create(e: SubmitEvent) {
    e.preventDefault();
    creating = true;
    error = null;
    copied = false;
    try {
      const k = await api.keys.create(name.trim(), {
        ...(lasts === "default" ? {} : { expires_in_days: Number(lasts) }),
        allowed_addresses: parseAddresses(from),
        unattended,
      });
      created = { name: k.name, key: k.key };
      name = from = "";
      lasts = "default";
      unattended = false;
      await load();
    } catch (e) {
      error = message(e, "Couldn't create the API key");
    } finally {
      creating = false;
    }
  }

  async function copyKey() {
    if (!created) return;
    try {
      await navigator.clipboard.writeText(created.key);
      copied = true;
    } catch {
      // Clipboard blocked; the key stays selectable on screen
    }
  }

  function startAssign(k: ApiKeyInfo) {
    editing = null;
    assigning = k.id;
    assignee = "";
  }

  async function assign(e: SubmitEvent, k: ApiKeyInfo) {
    e.preventDefault();
    if (await change(k, { owner: assignee.trim() }, (u) => `${u.name} belongs to ${u.owner} now`)) assigning = null;
  }

  function startEdit(k: ApiKeyInfo) {
    assigning = null;
    editing = k.id;
    edit = { name: k.name, lasts: "keep", from: k.allowed_addresses.join(", "), unattended: k.unattended };
  }

  async function change(k: ApiKeyInfo, body: ApiKeyChange, done: (k: ApiKeyInfo) => string) {
    busy = k.id;
    error = null;
    try {
      const updated = await api.keys.update(k.id, body);
      editing = null;
      toast(done(updated));
      await load();
      return true;
    } catch (e) {
      error = message(e, "Couldn't change the API key");
      return false;
    } finally {
      busy = null;
    }
  }

  function save(e: SubmitEvent, k: ApiKeyInfo) {
    e.preventDefault();
    const body: ApiKeyChange = {};
    const addresses = parseAddresses(edit.from);
    if (edit.name.trim() !== k.name) body.name = edit.name.trim();
    if (edit.lasts !== "keep") body.expires_in_days = Number(edit.lasts);
    if (addresses.join() !== k.allowed_addresses.join()) body.allowed_addresses = addresses;
    if (edit.unattended !== k.unattended) body.unattended = edit.unattended;
    if (!Object.keys(body).length) {
      editing = null;
      return;
    }
    change(k, body, (u) => `${u.name} saved`);
  }

  const renew = (k: ApiKeyInfo) => change(k, { expires_in_days: defaultDays }, (u) => `${u.name} renewed: ${expiryLabel(u)}`);

  async function saveDefault(e: SubmitEvent) {
    e.preventDefault();
    error = null;
    try {
      defaultDays = (await api.keys.setDefaultExpiry(Number(defaultChoice))).expiry_days;
      editingDefault = false;
      toast(defaultDays ? `New keys last ${defaultDays} days` : "New keys don't expire");
    } catch (e) {
      error = message(e, "Couldn't save");
    }
  }

  async function revoke(k: ApiKeyInfo) {
    const ok = await confirmAction({
      title: `Revoke ${k.name}?`,
      message: k.current
        ? "It's the key this browser is signed in with, so you'll be signed out."
        : `Anything using ${k.prefix}… stops working right away. This can't be undone.`,
      confirmLabel: "Revoke key",
      danger: true,
    });
    if (!ok) return;
    error = null;
    try {
      await api.keys.revoke(k.id);
      toast(`${k.name} revoked`);
      // Revoking our own key signs us out on the next request
      await load();
    } catch (e) {
      error = message(e, "Couldn't revoke the API key");
    }
  }
</script>

<div class="min-w-0 space-y-6">
  {#if error}
    <Alert>{error}</Alert>
  {/if}
  {#if created}
    <div class="rounded-lg border-2 border-success/60 p-5">
      <h3 class="font-semibold">Key {created.name} created</h3>
      <p class="text-sm text-muted-foreground mt-1 mb-4">Copy it now. It can't be shown again.</p>
      <div class="flex flex-wrap gap-2">
        <input readonly value={created.key} aria-label="New API key" class="input font-mono text-[13px] flex-1 min-w-64" onfocus={(e) => e.currentTarget.select()} />
        <Button onclick={copyKey}>
          {#if copied}<Check /> Copied{:else}<Copy /> Copy key{/if}
        </Button>
        <Button variant="ghost" onclick={() => (created = null)}>Done</Button>
      </div>
    </div>
  {/if}

  <form class="max-w-2xl" onsubmit={create}>
    <div class="grid sm:grid-cols-2 gap-x-3 gap-y-4">
      <div>
        <label for="key-name" class="label">New key for</label>
        <input id="key-name" bind:value={name} required class="input" placeholder="laptop, ci, …" autocomplete="off" />
      </div>
      <div>
        <label for="key-lasts" class="label">Lasts</label>
        <select id="key-lasts" bind:value={lasts} class="input">
          <option value="default">{lifetimeLabel(defaultDays)} (default)</option>
          {#each choices.filter((d) => d !== defaultDays) as d (d)}<option value={String(d)}>{lifetimeLabel(d)}</option>{/each}
          {#if defaultDays}<option value="0">{lifetimeLabel(0)}</option>{/if}
        </select>
      </div>
      <div class="sm:col-span-2">
        <label for="key-from" class="label">Works from</label>
        <input id="key-from" bind:value={from} class="input" placeholder="any address" autocomplete="off" spellcheck="false" />
        <p class="hint">IP addresses or networks, such as 203.0.113.0/24, separated by commas. The key is refused from anywhere else.</p>
      </div>
      <div class="sm:col-span-2">
        <label class="flex items-start gap-2 text-sm">
          <input type="checkbox" bind:checked={unattended} class="w-4 h-4 mt-0.5 accent-[rgb(var(--brass))]" aria-describedby="key-unattended-help" />
          Unattended, for CI
        </label>
        <p id="key-unattended-help" class="hint">
          Sensitive actions, such as deploys that reach the node and new keys, wait for you to approve them in the browser. An
          unattended key doesn't wait.
        </p>
      </div>
    </div>
    <Button type="submit" class="mt-4" disabled={creating || !name.trim()}><Plus /> Create key</Button>
  </form>

  {#if manager}
    <div class="text-sm" data-testid="key-default">
      {#if editingDefault}
        <form class="flex flex-wrap items-center gap-2" onsubmit={saveDefault}>
          <label for="default-lasts">New keys last</label>
          <select id="default-lasts" bind:value={defaultChoice} class="input w-auto h-8 py-0">
            {#each choices as d (d)}<option value={String(d)}>{lifetimeLabel(d)}</option>{/each}
            <option value="0">{lifetimeLabel(0)}</option>
          </select>
          <Button size="sm" type="submit">Save</Button>
          <Button size="sm" variant="ghost" type="button" onclick={() => (editingDefault = false)}>Cancel</Button>
        </form>
      {:else}
        <span class="text-muted-foreground">
          {defaultDays ? `Everyone's new keys last ${defaultDays} days by default.` : "New keys don't expire by default."}
        </span>
        <button
          type="button"
          class="text-link hover:underline"
          onclick={() => {
            defaultChoice = String(defaultDays);
            editingDefault = true;
          }}>Change the default</button>
      {/if}
    </div>
  {/if}

  {#if ownerless}
    <Alert kind="warning">
      <span data-testid="ownerless">{ownerless === 1 ? "1 key has" : `${ownerless} keys have`} no owner and can do everything.
        Assign {ownerless === 1 ? "it to whoever uses it" : "each to whoever uses it"}, or revoke it.</span>
    </Alert>
  {/if}

  {#if loaded && keys.length === 0}
    <p class="text-sm text-muted-foreground">No keys yet.</p>
  {:else if loaded}
    <ul class="riveted px-5 py-1.5" data-testid="keys">
      {#each keys as k (k.id)}
        <li class="border-b last:border-0 py-3 px-1">
          {#if editing === k.id}
            <form class="grid sm:grid-cols-2 gap-3" onsubmit={(e) => save(e, k)}>
              <div>
                <label for="edit-name" class="label">Name</label>
                <!-- svelte-ignore a11y_autofocus -->
                <input id="edit-name" bind:value={edit.name} required autofocus class="input" autocomplete="off" />
              </div>
              <div>
                <label for="edit-lasts" class="label">Lasts</label>
                <select id="edit-lasts" bind:value={edit.lasts} class="input">
                  <option value="keep">No change: {expiryLabel(k)}</option>
                  {#each choices as d (d)}<option value={String(d)}>{lifetimeLabel(d)} from now</option>{/each}
                  {#if k.expires_at}<option value="0">{lifetimeLabel(0)}</option>{/if}
                </select>
              </div>
              <div class="sm:col-span-2">
                <label for="edit-from" class="label">Works from</label>
                <input id="edit-from" bind:value={edit.from} class="input" placeholder="any address" autocomplete="off" spellcheck="false" />
              </div>
              {#if k.owner}
                <label class="sm:col-span-2 flex items-start gap-2 text-sm">
                  <input type="checkbox" bind:checked={edit.unattended} class="w-4 h-4 mt-0.5 accent-[rgb(var(--brass))]" />
                  Unattended: sensitive actions don't wait for {manager ? `${k.owner}'s` : "your"} approval
                </label>
              {/if}
              <div class="flex gap-2 sm:col-span-2">
                <Button size="sm" type="submit" disabled={busy === k.id}>Save</Button>
                <Button size="sm" variant="ghost" type="button" onclick={() => (editing = null)}>Cancel</Button>
              </div>
            </form>
          {:else}
            <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
              <div class="min-w-0 max-w-full">
                <div class="font-medium flex items-center gap-2 min-w-0">
                  <span class="truncate">{k.name}</span>
                  {#if k.current}
                    <span class="text-xs font-normal text-brass whitespace-nowrap">this browser</span>
                  {/if}
                </div>
                <div class="text-[13px] text-muted-foreground">
                  <span class="font-mono text-[12px]">{k.prefix}…</span>{#if manager}, {#if k.owner}{k.owner}{:else}<span class="text-warning">no owner, can do everything</span>{/if}{/if}
                </div>
                <div class="text-[13px] text-muted-foreground break-words">
                  <span
                    class={k.expired ? "text-destructive" : k.expires_soon ? "text-warning" : ""}
                    title={k.expires_at ? new Date(k.expires_at).toLocaleString() : undefined}>{expiryLabel(k)}</span>{#if k.allowed_addresses.length}, only from
                    <span class="font-mono text-[12px]">{k.allowed_addresses.join(", ")}</span>{/if}{#if k.unattended && k.owner}, <span
                      title="Sensitive actions don't wait for approval">unattended</span>{/if}
                </div>
              </div>
              <div class="flex items-center gap-2 shrink-0 ml-auto">
                <span class="text-[13px] text-muted-foreground text-right leading-snug">
                  created {timeAgo(k.created_at)}<br />
                  {k.last_used_at ? `used ${timeAgo(k.last_used_at)}` : "never used"}
                </span>
                {#if hasUsers && manager && !k.owner && assigning !== k.id}
                  <Button size="sm" variant="outline" aria-label="Assign {k.name}" onclick={() => startAssign(k)}><UserPlus /> Assign</Button>
                {/if}
                {#if k.expires_soon}
                  <Button size="sm" variant="outline" aria-label="Renew {k.name}" disabled={busy === k.id} onclick={() => renew(k)}><RefreshCw /> Renew</Button>
                {/if}
                {#if !k.expired}<ViewAsButton kind="key" id={k.id} name="the API key {k.name}" icon />{/if}
                <Button size="sm" variant="ghost" title="Edit" aria-label="Edit {k.name}" onclick={() => startEdit(k)}>
                  <Pencil />
                </Button>
                <Button size="sm" variant="ghost" class="hover:text-destructive" title="Revoke" aria-label="Revoke {k.name}" onclick={() => revoke(k)}>
                  <Trash2 />
                </Button>
              </div>
            </div>
            {#if assigning === k.id}
              <form class="mt-3 border-t pt-3" onsubmit={(e) => assign(e, k)} data-testid="assign">
                <label for="assign-owner" class="label">Whose key is it?</label>
                <div class="flex flex-wrap gap-2">
                  {#if people}
                    <select id="assign-owner" bind:value={assignee} required class="input flex-1 min-w-48 max-w-xs">
                      <option value="" disabled>Choose a person</option>
                      {#each people as u (u.id)}
                        <option value={u.username}>{u.username}{u.summary === "none" ? " (no access)" : ` (${u.summary})`}</option>
                      {/each}
                    </select>
                  {:else}
                    <input id="assign-owner" bind:value={assignee} required class="input flex-1 min-w-48 max-w-xs" placeholder="username" autocomplete="off" autocapitalize="none" spellcheck="false" />
                  {/if}
                  <Button type="submit" disabled={busy === k.id || !assignee.trim()}>Assign key</Button>
                  <Button variant="ghost" type="button" onclick={() => (assigning = null)}>Cancel</Button>
                </div>
                <p class="hint">
                  From then on it can only do what they can, and it stops working if they're suspended or removed. What uses the key
                  needs no change. This can't be undone.
                </p>
              </form>
            {/if}
          {/if}
        </li>
      {/each}
    </ul>
  {/if}
</div>
