<script lang="ts">
  import { onMount } from "svelte";
  import { api, type ApiKeyInfo, type AuditEvent, ApiError } from "$lib/api";
  import { verb, targetLabel } from "$lib/audit";
  import GrantChip from "./access/GrantChip.svelte";
  import { timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { me, canEverywhere, loadMe } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import BuildInfo from "./ui/BuildInfo.svelte";
  import { Plus, Trash2, Pencil, Copy, Check } from "lucide-svelte";

  let error = $state<string | null>(null);

  // Profile
  let displayName = $state($me?.user?.display_name ?? "");
  let savingName = $state(false);

  // Password
  let current = $state("");
  let next = $state("");
  let confirmNext = $state("");
  let savingPassword = $state(false);
  let passwordError = $state<string | null>(null);

  // API keys
  let keys = $state<ApiKeyInfo[]>([]);
  let keysLoaded = $state(false);
  let newKey = $state("");
  let creating = $state(false);
  let created = $state<{ name: string; key: string } | null>(null);
  let copied = $state(false);
  let renaming = $state<number | null>(null);
  let renameValue = $state("");

  let user = $derived($me?.user ?? null);
  // Admins see everyone's keys, grouped by owner
  let showOwners = $derived($canEverywhere("keys.manage"));

  // Your own recent sign-ins and changes
  let activity = $state<AuditEvent[]>([]);

  let grants = $derived($me?.access.grants ?? []);

  // The CLI comes from this server, so it's always the same version
  const origin = window.location.origin;
  const shells = [
    { id: "unix", label: "macOS / Linux", where: "a terminal" },
    { id: "powershell", label: "PowerShell", where: "PowerShell on Windows" },
    { id: "gitbash", label: "Git Bash", where: "Git Bash on Windows" },
  ];
  let cliShell = $state(/Windows/i.test(navigator.userAgent) ? "powershell" : "unix");
  const cliCommand = $derived(
    cliShell === "powershell" ? `irm ${origin}/cli.ps1 | iex` : `curl -fsSL ${origin}/cli.sh | sh`,
  );
  let serverVersion = $state("");
  let cliCopied = $state(false);

  async function copyCLICommand() {
    try {
      await navigator.clipboard.writeText(cliCommand);
      cliCopied = true;
      setTimeout(() => (cliCopied = false), 2000);
    } catch {
      // Clipboard blocked; the command stays selectable
    }
  }

  const loginCommand = `docktrine login ${origin}`;
  let loginCopied = $state(false);

  async function copyLoginCommand() {
    try {
      await navigator.clipboard.writeText(loginCommand);
      loginCopied = true;
      setTimeout(() => (loginCopied = false), 2000);
    } catch {
      // Clipboard blocked; the command stays selectable
    }
  }

  // Claude Code's command to add this server's MCP endpoint; uses the key
  // just created when there is one, so it can be pasted as is
  let mcpCommand = $derived(
    `claude mcp add --transport http docktrine ${origin}/mcp \\\n  --header "Authorization: Bearer ${created?.key ?? "<your key>"}"`,
  );
  let mcpCopied = $state(false);

  async function copyMCPCommand() {
    try {
      await navigator.clipboard.writeText(mcpCommand);
      mcpCopied = true;
      setTimeout(() => (mcpCopied = false), 2000);
    } catch {
      // Clipboard blocked; the command stays selectable
    }
  }

  onMount(() => {
    loadKeys();
    api.version().then((v) => (serverVersion = v.version), () => {});
    if ($me?.user) api.audit.list({ actor_id: $me.user.id, limit: 10 }).then((r) => (activity = r.events), () => {});
  });

  async function loadKeys() {
    try {
      keys = await api.keys.list();
      keysLoaded = true;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load API keys";
    }
  }

  async function saveName(e: SubmitEvent) {
    e.preventDefault();
    savingName = true;
    error = null;
    try {
      await api.me.update(displayName.trim());
      await loadMe();
      toast("Name saved");
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't save your name";
    } finally {
      savingName = false;
    }
  }

  async function changePassword(e: SubmitEvent) {
    e.preventDefault();
    passwordError = null;
    if (next !== confirmNext) {
      passwordError = "The two new passwords don't match.";
      return;
    }
    savingPassword = true;
    try {
      await api.me.changePassword(current, next);
      current = next = confirmNext = "";
      toast("Password changed. Your other sessions were signed out.");
    } catch (e) {
      passwordError = e instanceof ApiError ? e.message : "Couldn't change the password";
    } finally {
      savingPassword = false;
    }
  }

  async function createKey(e: SubmitEvent) {
    e.preventDefault();
    creating = true;
    error = null;
    copied = false;
    try {
      const k = await api.keys.create(newKey.trim());
      created = { name: k.name, key: k.key };
      newKey = "";
      await loadKeys();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't create the API key";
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

  async function saveRename(k: ApiKeyInfo) {
    error = null;
    try {
      await api.keys.rename(k.id, renameValue.trim());
      renaming = null;
      toast(`Renamed to ${renameValue.trim()}`);
      await loadKeys();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't rename the API key";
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
      await loadKeys();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't revoke the API key";
    }
  }
</script>

<header class="mb-10">
  <h1 class="page-title">Account</h1>
  <p class="text-muted-foreground mt-1.5">
    {#if user}
      Signed in as <strong class="text-foreground font-medium">{user.username}</strong>.
    {:else}
      Signed in with the API key {$me?.key_name}, which has no owner and may do everything. It has no profile or password.
    {/if}
  </p>
</header>

{#if error}
  <Alert class="mb-6">{error}</Alert>
{/if}

<div class="space-y-14">
  {#if user}
    <section class="grid md:grid-cols-[14rem_minmax(0,1fr)] gap-x-10 gap-y-4">
      <div>
        <h2 class="section-title">Your access</h2>
        <p class="text-sm text-muted-foreground mt-1">Granted by an admin, to you or your teams.</p>
      </div>
      <div>
        {#if grants.length}
          <div class="flex flex-wrap gap-1.5">
            {#each grants as g}<GrantChip role={g.role} scope={g.scope} team={g.team} />{/each}
          </div>
        {:else}
          <p class="text-sm text-muted-foreground">
            You have no access yet: you can sign in, but there's nothing to see. Ask an admin for a role.
          </p>
        {/if}
      </div>
    </section>

    <section class="grid md:grid-cols-[14rem_minmax(0,1fr)] gap-x-10 gap-y-4 border-t pt-10">
      <div>
        <h2 class="section-title">Profile</h2>
        <p class="text-sm text-muted-foreground mt-1">How you appear to other users.</p>
      </div>
      <form class="flex flex-wrap items-end gap-3 max-w-lg" onsubmit={saveName}>
        <div class="flex-1 min-w-56">
          <label for="display-name" class="label">Name</label>
          <input id="display-name" bind:value={displayName} class="input" placeholder={user.username} autocomplete="name" />
        </div>
        <Button type="submit" variant="outline" disabled={savingName || displayName.trim() === user.display_name}>Save name</Button>
      </form>
    </section>

    {#if $me?.via === "session"}
      <section class="grid md:grid-cols-[14rem_minmax(0,1fr)] gap-x-10 gap-y-4 border-t pt-10">
        <div>
          <h2 class="section-title">Password</h2>
          <p class="text-sm text-muted-foreground mt-1">Changing it signs out your other browsers.</p>
        </div>
        <form class="space-y-4 max-w-lg" onsubmit={changePassword}>
          <input type="text" autocomplete="username" value={user.username} hidden />
          <div>
            <label for="current" class="label">Current password</label>
            <input id="current" type="password" bind:value={current} required autocomplete="current-password" class="input" />
          </div>
          <div class="grid sm:grid-cols-2 gap-4">
            <div>
              <label for="next" class="label">New password</label>
              <input id="next" type="password" bind:value={next} required minlength="10" autocomplete="new-password" class="input" />
            </div>
            <div>
              <label for="confirm-next" class="label">Same again</label>
              <input id="confirm-next" type="password" bind:value={confirmNext} required autocomplete="new-password" class="input" />
            </div>
          </div>
          <p class="hint mt-0">At least 10 characters.</p>
          {#if passwordError}
            <p class="text-sm text-destructive" role="alert">{passwordError}</p>
          {/if}
          <Button type="submit" variant="outline" disabled={savingPassword}>Change password</Button>
        </form>
      </section>
    {/if}
  {/if}

  <section class="grid md:grid-cols-[14rem_minmax(0,1fr)] gap-x-10 gap-y-4 {user ? 'border-t pt-10' : ''}">
    <div>
      <h2 class="section-title">API keys</h2>
      <p class="text-sm text-muted-foreground mt-1">
        For the CLI, CI and AI assistants. A key acts with {user ? "your" : "its owner's"} access{showOwners ? "; you see everyone's" : ""}.
      </p>
    </div>
    <div class="min-w-0 space-y-6">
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

      <form class="flex flex-wrap items-end gap-3 max-w-lg" onsubmit={createKey}>
        <div class="flex-1 min-w-56">
          <label for="key-name" class="label">New key for</label>
          <input id="key-name" bind:value={newKey} required class="input" placeholder="laptop, ci, …" autocomplete="off" />
        </div>
        <Button type="submit" disabled={creating || !newKey.trim()}><Plus /> Create key</Button>
      </form>

      {#if keysLoaded && keys.length === 0}
        <p class="text-sm text-muted-foreground">No keys yet.</p>
      {:else if keysLoaded}
        <ul class="riveted px-5 py-1.5">
          {#each keys as k (k.id)}
            <li class="border-b last:border-0 py-3 px-1 flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
              {#if renaming === k.id}
                <form
                  class="flex flex-wrap gap-2"
                  onsubmit={(e) => {
                    e.preventDefault();
                    saveRename(k);
                  }}
                >
                  <!-- svelte-ignore a11y_autofocus -->
                  <input
                    bind:value={renameValue}
                    required
                    autofocus
                    aria-label="New name"
                    class="input h-8 w-56"
                    onkeydown={(e) => e.key === "Escape" && (renaming = null)}
                  />
                  <Button size="sm" type="submit">Save</Button>
                  <Button size="sm" variant="ghost" type="button" onclick={() => (renaming = null)}>Cancel</Button>
                </form>
              {:else}
                <div class="min-w-0">
                  <div class="font-medium truncate flex items-center gap-2">
                    {k.name}
                    {#if k.current}
                      <span class="text-xs font-normal text-brass">this browser</span>
                    {/if}
                  </div>
                  <div class="text-[13px] text-muted-foreground">
                    <span class="font-mono text-[12px]">{k.prefix}…</span>{#if showOwners}, {k.owner || "no owner, acts as admin"}{/if}
                  </div>
                </div>
              {/if}
              <div class="flex items-center gap-2 shrink-0 ml-auto">
                <span class="text-[13px] text-muted-foreground text-right leading-snug">
                  created {timeAgo(k.created_at)}<br />
                  {k.last_used_at ? `used ${timeAgo(k.last_used_at)}` : "never used"}
                </span>
                <Button
                  size="sm"
                  variant="ghost"
                  title="Rename"
                  aria-label="Rename {k.name}"
                  onclick={() => {
                    renaming = k.id;
                    renameValue = k.name;
                  }}
                >
                  <Pencil />
                </Button>
                <Button size="sm" variant="ghost" class="hover:text-destructive" title="Revoke" aria-label="Revoke {k.name}" onclick={() => revoke(k)}>
                  <Trash2 />
                </Button>
              </div>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  </section>
  <section class="grid md:grid-cols-[14rem_minmax(0,1fr)] gap-x-10 gap-y-4 border-t pt-10">
    <div>
      <h2 class="section-title">Command line</h2>
      <p class="text-sm text-muted-foreground mt-1">
        The <code>docktrine</code> CLI for macOS, Linux and Windows, the same version as this server{serverVersion ? ` (${serverVersion})` : ""}.
      </p>
    </div>
    <div class="min-w-0 space-y-3 max-w-2xl">
      <div class="inline-flex rounded-md border p-0.5 text-sm" role="group" aria-label="Where you'll use it">
        {#each shells as shell (shell.id)}
          <button
            type="button"
            class="px-3 py-1 rounded {cliShell === shell.id ? 'bg-muted font-medium' : 'text-muted-foreground'}"
            aria-pressed={cliShell === shell.id}
            onclick={() => (cliShell = shell.id)}>{shell.label}</button>
        {/each}
      </div>
      <div class="flex flex-wrap gap-2">
        <input
          readonly
          value={cliCommand}
          aria-label="CLI install command"
          class="input h-10 font-mono text-[12.5px] flex-1 min-w-64"
          onfocus={(e) => e.currentTarget.select()}
        />
        <Button class="h-10" onclick={copyCLICommand}>
          {#if cliCopied}<Check /> Copied{:else}<Copy /> Copy{/if}
        </Button>
      </div>
      <p class="text-sm text-muted-foreground">
        Run it in {shells.find((s) => s.id === cliShell)?.where}. It adds <code>docktrine</code> to your
        <code>PATH</code> and offers to log in to this server. It asks for a key, so create one above. To log in later:
      </p>
      <div class="relative">
        <pre class="terminal rounded-md px-5 py-4 pr-28 text-[13px] overflow-x-auto">{loginCommand}</pre>
        <Button size="sm" variant="secondary" class="absolute top-3 right-3" aria-label="Copy the login command" onclick={copyLoginCommand}>
          {#if loginCopied}<Check /> Copied{:else}<Copy /> Copy{/if}
        </Button>
      </div>
      <p class="hint mt-0">
        The key is saved on your computer, readable only by you, and only sent to this server. In CI, set
        <code>DOCKTRINE_API_URL</code> and <code>DOCKTRINE_API_KEY</code> instead.
      </p>
      <p class="hint mt-0">
        When this server is upgraded, <code>docktrine update</code> brings the CLI along.
      </p>
    </div>
  </section>

  <section class="grid md:grid-cols-[14rem_minmax(0,1fr)] gap-x-10 gap-y-4 border-t pt-10">
    <div>
      <h2 class="section-title">AI assistants</h2>
      <p class="text-sm text-muted-foreground mt-1">
        Let Claude Code or another MCP client list, deploy, roll back and back up your apps.
      </p>
    </div>
    <div class="min-w-0 space-y-3 max-w-2xl">
      <p class="text-sm text-muted-foreground">
        This server speaks the Model Context Protocol at <code>{origin}/mcp</code>. Create a key above, then add the server to Claude Code:
      </p>
      <div class="relative">
        <pre class="terminal rounded-md px-5 py-4 pr-28 text-[13px] overflow-x-auto">{mcpCommand}</pre>
        <Button size="sm" variant="secondary" class="absolute top-3 right-3" onclick={copyMCPCommand}>
          {#if mcpCopied}<Check /> Copied{:else}<Copy /> Copy{/if}
        </Button>
      </div>
      {#if created}
        <p class="hint mt-0">The command holds the key {created.name} you just created.</p>
      {/if}
      <p class="text-sm text-muted-foreground">
        Other clients work the same way: use the Streamable HTTP transport and send the key in an
        <code>Authorization: Bearer</code> (or <code>X-API-Key</code>) header.
      </p>
      <p class="hint mt-0">
        The assistant can do what the key can, and nothing more. Destroying, restoring and deleting backups ask for
        confirmation; shells, users, keys and node credentials stay out of reach. For less access than your own, create
        the key under a user with narrower grants. Revoke the key above if it leaks.
      </p>
    </div>
  </section>

  {#if user && activity.length}
    <section class="grid md:grid-cols-[14rem_minmax(0,1fr)] gap-x-10 gap-y-4 border-t pt-10">
      <div>
        <h2 class="section-title">Recent activity</h2>
        <p class="text-sm text-muted-foreground mt-1">Sign-ins and changes made as you. Don't recognize one? Change your password and tell an admin.</p>
      </div>
      <ol class="text-sm divide-y border-y max-w-2xl">
        {#each activity as e (e.id)}
          <li class="py-2 flex items-baseline gap-3">
            <span class="light self-center {e.outcome === 'ok' ? 'light-live' : 'light-failed'}"></span>
            <span class="flex-1 min-w-0 truncate">
              {verb(e.action)}{#if e.target && !e.target.startsWith("user:")} <span class="font-mono text-[13px]">{targetLabel(e.target)}</span>{/if}
              {#if e.key_name}<span class="text-muted-foreground"> with key {e.key_name}</span>{/if}
            </span>
            <span class="text-muted-foreground font-mono text-[12px] hidden sm:inline">{e.ip}</span>
            <span class="text-muted-foreground text-[12px] whitespace-nowrap">{timeAgo(e.at)}</span>
          </li>
        {/each}
      </ol>
    </section>
  {/if}
  <footer class="border-t pt-6 flex flex-wrap items-baseline gap-x-4 gap-y-1">
    <BuildInfo />
    <a href="#/docs" class="text-xs text-link hover:underline">Docs and API reference</a>
  </footer>
</div>
