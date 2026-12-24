<script lang="ts">
  // One user: its connections, its password, and the way out
  import { api, ApiError, type DatabaseContents, type DatabaseDetails, type DatabaseUser, type NewDatabasePassword } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { mayWords } from "$lib/databases";
  import { timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Section from "../ui/Section.svelte";
  import Setting from "../ui/Setting.svelte";
  import NewPassword from "./NewPassword.svelte";

  interface Props {
    db: DatabaseDetails;
    base: string;
    inside: DatabaseContents;
    user?: DatabaseUser;
    may: boolean;
    busy: boolean;
    onclose: () => void;
    onchange: () => void;
  }
  let { db, base, inside, user, may, busy, onclose, onchange }: Props = $props();

  let limit = $state<number | null>(null);
  let sending = $state(false);
  let refused = $state("");
  let made = $state<NewDatabasePassword | null>(null);
  let name = $derived(user?.name);
  let had = $derived(user?.limit || null);
  $effect(() => {
    name;
    limit = had;
  });
  $effect(() => {
    name;
    made = null;
    refused = "";
  });

  async function run<T>(ask: () => Promise<T>): Promise<T | undefined | false> {
    sending = true;
    refused = "";
    try {
      const got = await ask();
      onchange();
      return got;
    } catch (e) {
      refused = e instanceof ApiError ? e.message : "Couldn't do that: the server didn't answer";
      return false;
    } finally {
      sending = false;
    }
  }

  async function setLimit(u: DatabaseUser) {
    const most = limit ?? 0;
    if ((await run(() => api.databases.setUserLimit(db.name, u.name, most))) !== false) toast(most ? `${u.name} can have ${most} connections` : `${u.name} has no limit of its own`);
  }
  async function password(u: DatabaseUser) {
    if (u.password_at && !(await confirmAction({
      title: `Give ${u.name} a new password?`, confirmLabel: "Make a new one",
      message: "The old one stops working at once. Connections that are open stay.",
    }))) return;
    const got = await run(() => api.databases.setUserPassword(db.name, u.name));
    if (got) made = got;
  }
  async function remove(u: DatabaseUser) {
    if (await confirmAction({
      title: `Remove ${u.name}?`, confirmLabel: "Remove it", danger: true,
      message: `It can't sign in any more, and ${u.connections ? `its ${u.connections === 1 ? "connection is" : `${u.connections} connections are`} cut now` : "has no connections now"}. The data stays.`,
    })) {
      if ((await run(() => api.databases.removeUser(db.name, u.name))) === false) return;
      onclose();
      toast(`${u.name} is removed`);
    }
  }
</script>

<Drawer open={!!user} title={user?.name ?? ""} subtitle={user ? `In ${db.name}` : ""} {onclose} footer={made ? copied : undefined}>
  {#if user && made}
    <NewPassword {made} server={db.name} />
  {:else if user}
    <div class="space-y-7">
      <dl class="grid grid-cols-2 gap-x-6 gap-y-3 text-sm">
        <div class="min-w-0"><dt class="text-[13px] text-muted-foreground">For</dt><dd class="mt-0.5 break-words">{user.kind === "app" ? user.app || "an app" : user.kind === "person" ? "a person" : "made in the console"}</dd></div>
        <div class="min-w-0"><dt class="text-[13px] text-muted-foreground">May</dt><dd class="mt-0.5 break-words">{mayWords(user)}</dd></div>
        <div><dt class="text-[13px] text-muted-foreground">Connected</dt><dd class="mt-0.5 tabular-nums">{user.connections}{user.limit ? ` of ${user.limit}` : ""}</dd></div>
        <div><dt class="text-[13px] text-muted-foreground">Password</dt><dd class="mt-0.5">{user.password_at ? `from ${timeAgo(user.password_at)}` : user.kind === "person" ? "none yet, so it can't sign in" : "unknown"}</dd></div>
      </dl>
      {#if user.kind === "other"}
        <p class="text-sm text-muted-foreground">Docktrine didn't make it, so it's changed in the console too.</p>
      {:else if may}
        <Section title="Connections" level={3}>
          <form class="flex gap-2" onsubmit={(e) => { e.preventDefault(); if (user) setLimit(user); }}>
            <input class="input max-w-40" type="number" min="1" max={inside.max_connections} aria-label="Connections, at most" placeholder="no limit" bind:value={limit} />
            <Button type="submit" variant="outline" disabled={sending || busy || (limit || null) === had}>Set the limit</Button>
          </form>
          <p class="hint">Of the {inside.max_connections} that {db.name} takes. Empty for no limit. Connections that are open stay.</p>
        </Section>
        <div class="space-y-3">
          {#if user.kind === "person"}
            <Setting title={user.password_at ? "New password" : "Password"}>Shown once. {user.password_at ? "The old one stops working at once." : "With it they can sign in."}
              {#snippet action()}<Button size="sm" variant="outline" disabled={sending || busy} onclick={() => password(user)}>Make one</Button>{/snippet}</Setting>
            <Setting title="Remove">It can't sign in any more. The data stays.
              {#snippet action()}<Button size="sm" variant="outline" class="hover:text-destructive" disabled={sending || busy} onclick={() => remove(user)}>Remove</Button>{/snippet}</Setting>
          {:else if user.app}
            <Setting title="Password and link">Its password is in the app's secret, and changes with it.
              {#snippet action()}<Button size="sm" variant="outline" href="{base}/overview/link/{user.app}">Open the link</Button>{/snippet}</Setting>
          {/if}
        </div>
      {/if}
      {#if refused}<Alert>{refused}</Alert>{/if}
    </div>
  {/if}
</Drawer>
{#snippet copied()}<div class="flex justify-end"><Button onclick={onclose}>I've copied it</Button></div>{/snippet}
