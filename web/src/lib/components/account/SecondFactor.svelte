<script lang="ts">
  import { api, ApiError, type Passkey, type TOTPSetup } from "$lib/api";
  import { me, loadMe } from "$lib/session";
  import { createPasskey, passkeysWork, PasskeyError, type PasskeyOptions } from "$lib/passkeys";
  import { toast } from "$lib/toast";
  import { confirmAction } from "$lib/confirm";
  import { timeAgo } from "$lib/format";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import NewApp from "./NewApp.svelte";
  import NewPasskey from "./NewPasskey.svelte";
  import RecoveryCodes from "./RecoveryCodes.svelte";
  import { Fingerprint, Plus, ShieldCheck, Smartphone, Trash2 } from "lucide-svelte";

  let setup = $state<TOTPSetup | null>(null);
  // Moving to another app, not setting up the first
  let moving = $state(false);
  let options = $state<PasskeyOptions | null>(null);
  let codes = $state<string[]>([]);
  let error = $state<string | null>(null);
  let busy = $state(false);

  let factor = $derived($me?.second_factor);
  const canPasskey = passkeysWork();
  const here = (p: Passkey) => p.hostname === location.hostname;
  let factors = $derived((factor?.passkeys.length ?? 0) + (factor?.codes ? 1 : 0));
  // The API refuses to remove the only one while everyone needs one
  let stuck = $derived(!!factor?.required && factors === 1);

  function close() {
    setup = options = null;
    error = null;
  }

  async function run(fn: () => Promise<void>) {
    busy = true;
    error = null;
    try {
      await fn();
    } catch (e) {
      error = e instanceof ApiError || e instanceof PasskeyError ? e.message : "Couldn't reach the Docktrine API";
    } finally {
      busy = false;
    }
  }

  const startApp = () =>
    run(async () => {
      moving = !!factor?.codes;
      setup = await api.me.startTOTP();
    });
  const startPasskey = () => run(async () => void (options = await api.me.startPasskey()));

  // Said before removing one
  const after = () => (factors === 1 ? "Your password will be enough to sign in. Admins get an alert if a channel is set up for it. " : "") + "Your other sessions are signed out.";

  async function turnOff() {
    if (!(await confirmAction({ title: "Turn off authenticator codes?", message: after(), confirmLabel: "Turn off", danger: true }))) return;
    await run(async () => {
      await api.me.disableTOTP();
      toast("Authenticator codes are off. Your other sessions were signed out.");
      await loadMe();
    });
  }
  async function remove(p: Passkey) {
    if (!(await confirmAction({ title: `Remove ${p.name}?`, message: after(), confirmLabel: "Remove", danger: true }))) return;
    await run(async () => {
      await api.me.removePasskey(p.id);
      toast(`Removed ${p.name}. Your other sessions were signed out. You can delete it from the device that holds it too.`);
      await loadMe();
    });
  }
  async function renew() {
    if (!(await confirmAction({ title: "Make new recovery codes?", message: "The ones you have stop working. Your other sessions are signed out.", confirmLabel: "Make new codes" }))) return;
    await run(async () => {
      codes = (await api.me.renewRecoveryCodes()).recovery_codes;
      await loadMe();
    });
  }

  const confirmApp = (c: string) =>
    run(async () => {
      codes = (await api.me.confirmTOTP(c)).recovery_codes;
      close();
      await loadMe();
    });

  const confirmPasskey = (name: string) =>
    run(async () => {
      codes = (await api.me.confirmPasskey(name, await createPasskey(options!))).recovery_codes;
      close();
      toast(`Added ${name.trim()}. Your other sessions were signed out.`);
      await loadMe();
    });
</script>

<div class="space-y-4 max-w-lg min-w-0">
  {#if codes.length}
    <RecoveryCodes {codes} username={$me?.user?.username} ondone={() => (codes = [])} />
  {:else if setup}
    <NewApp {setup} {busy} {error} button={moving ? "Use this app" : "Turn on"} onconfirm={confirmApp} oncancel={close} />
  {:else if options}
    <NewPasskey {busy} {error} oncreate={confirmPasskey} oncancel={close} />
  {:else if factor}
    {#if factor.enabled}
      <p class="text-sm flex items-start gap-2">
        <ShieldCheck class="w-4 h-4 mt-0.5 shrink-0 text-success" />
        <span>Your password alone isn't enough to sign in. {factor.recovery_codes_left} of 10 recovery codes left.</span>
      </p>
      {#if factor.recovery_codes_left <= 3}
        <Alert kind="warning">
          {factor.recovery_codes_left ? "You're running out of recovery codes." : "You have no recovery codes left."} Make new ones, or losing your device locks you out.
        </Alert>
      {/if}
    {:else}
      <p class="text-sm text-muted-foreground">
        Off: your password is enough to sign in. With a passkey or codes, a stolen password isn't.
      </p>
      {#if factor.required}
        <Alert kind="warning">Everyone needs a second factor here. Set one up now, or you're asked to at your next sign-in.</Alert>
      {/if}
    {/if}

    {#if error}<p class="text-sm text-destructive" role="alert">{error}</p>{/if}
    <ul class="divide-y border-y" data-testid="factors">
      {#each factor.passkeys as p (p.id)}
        <li class="flex items-center gap-3 py-2.5">
          <Fingerprint class="w-4 h-4 shrink-0 text-muted-foreground" />
          <div class="min-w-0 flex-1">
            <p class="text-sm font-medium break-words">{p.name}</p>
            <p class="text-[13px] text-muted-foreground break-words">
              Passkey, {p.last_used_at ? `used ${timeAgo(p.last_used_at)}` : `added ${timeAgo(p.created_at)}`}{#if !here(p)}. Only works at {p.hostname}{/if}
            </p>
          </div>
          {#if !stuck}
            <Button variant="ghost" size="icon" class="hover:text-destructive" aria-label="Remove {p.name}" title="Remove" disabled={busy} onclick={() => remove(p)}><Trash2 /></Button>
          {/if}
        </li>
      {/each}
      <li class="flex flex-wrap items-center gap-x-3 gap-y-2 py-2.5">
        <Smartphone class="w-4 h-4 shrink-0 text-muted-foreground" />
        <div class="min-w-0 flex-1">
          <p class="text-sm font-medium">Authenticator codes</p>
          <p class="text-[13px] text-muted-foreground">{factor.codes ? `On${factor.since ? `, set up ${timeAgo(factor.since)}` : ""}` : "Off"}</p>
        </div>
        {#if factor.codes}
          <div class="flex flex-wrap gap-1">
            <Button variant="ghost" size="sm" disabled={busy} onclick={startApp}>Move to another app</Button>
            {#if !stuck}<Button variant="ghost" size="sm" class="hover:text-destructive" disabled={busy} onclick={turnOff}>Turn off</Button>{/if}
          </div>
        {:else}
          <Button variant="outline" size="sm" disabled={busy} onclick={startApp}>Set up<span class="sr-only"> authenticator codes</span></Button>
        {/if}
      </li>
    </ul>

    <div class="flex flex-wrap gap-2">
      {#if canPasskey}<Button variant="outline" disabled={busy} onclick={startPasskey}><Plus /> Add a passkey</Button>{/if}
      {#if factor.enabled}<Button variant="outline" disabled={busy} onclick={renew}>New recovery codes</Button>{/if}
    </div>
    <p class="hint">
      {#if canPasskey}
        A passkey signs you in with a fingerprint, face or PIN, without your password. It only works at {location.hostname}: if Docktrine moves to another hostname, you add new ones.
      {:else}
        Passkeys need Docktrine opened at a hostname over HTTPS, in a browser that supports them.
      {/if}
      {#if stuck}Everyone needs a second factor here, so add another before you remove this one.{/if}
    </p>
  {/if}
</div>
