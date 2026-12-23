<script lang="ts">
  import { api, ApiError, type Confirm, type Passkey, type TOTPSetup } from "$lib/api";
  import { me, loadMe } from "$lib/session";
  import { askPasskey, createPasskey, passkeysWork, PasskeyError, type PasskeyOptions } from "$lib/passkeys";
  import { toast } from "$lib/toast";
  import { timeAgo } from "$lib/format";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import NewApp from "./NewApp.svelte";
  import NewPasskey from "./NewPasskey.svelte";
  import RecoveryCodes from "./RecoveryCodes.svelte";
  import { Fingerprint, Plus, ShieldCheck, Smartphone, Trash2 } from "lucide-svelte";

  type Action = "on" | "move" | "renew" | "off" | "add" | "remove";
  const actions: Record<Action, { title: string; button: string; note?: string }> = {
    on: { title: "Set up authenticator codes", button: "Continue" },
    move: { title: "Move to another app", button: "Continue", note: "The app you use now keeps working until the new one is set up." },
    renew: { title: "Make new recovery codes", button: "Make new codes", note: "The ones you have stop working." },
    off: { title: "Turn off authenticator codes", button: "Turn off" },
    add: { title: "Add a passkey", button: "Continue" },
    remove: { title: "Remove", button: "Remove" },
  };

  let action = $state<Action | null>(null);
  // The one being removed
  let target = $state<Passkey | null>(null);
  let password = $state("");
  let code = $state("");
  let setup = $state<TOTPSetup | null>(null);
  let options = $state<PasskeyOptions | null>(null);
  let codes = $state<string[]>([]);
  let error = $state<string | null>(null);
  let busy = $state(false);

  let factor = $derived($me?.second_factor);
  const canPasskey = passkeysWork();
  const here = (p: Passkey) => p.hostname === location.hostname;
  let passkeyHere = $derived(canPasskey && !!factor?.passkeys.some(here));
  let factors = $derived((factor?.passkeys.length ?? 0) + (factor?.codes ? 1 : 0));
  let danger = $derived(action === "off" || action === "remove");
  // Removing the only one
  let last = $derived(danger && factors === 1);
  // The API refuses that while everyone needs one
  let stuck = $derived(!!factor?.required && factors === 1);

  function start(a: Action, p: Passkey | null = null) {
    action = a;
    target = p;
    reset();
  }
  function reset() {
    password = code = "";
    error = null;
    setup = options = null;
  }
  function close() {
    action = target = null;
    reset();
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

  async function perform(who: Confirm) {
    switch (action) {
      case "off":
        await api.me.disableTOTP(who);
        close();
        toast("Authenticator codes are off. Your other sessions were signed out.");
        break;
      case "remove": {
        const name = target!.name;
        await api.me.removePasskey(target!.id, who);
        close();
        toast(`Removed ${name}. Your other sessions were signed out. You can delete it from the device that holds it too.`);
        break;
      }
      case "renew":
        codes = (await api.me.renewRecoveryCodes(who)).recovery_codes;
        close();
        break;
      case "add":
        options = await api.me.startPasskey(who);
        password = code = "";
        return;
      default:
        setup = await api.me.startTOTP(who);
        password = code = "";
        return;
    }
    await loadMe();
  }

  function withPassword(e: SubmitEvent) {
    e.preventDefault();
    run(() => perform({ password, code }));
  }
  const withPasskey = () => run(async () => perform({ passkey: await askPasskey(await api.me.passkeyOptions()) }));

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
    <NewApp {setup} {busy} {error} button={action === "move" ? "Use this app" : "Turn on"} onconfirm={confirmApp} oncancel={close} />
  {:else if options}
    <NewPasskey {busy} {error} oncreate={confirmPasskey} oncancel={close} />
  {:else if action}
    <form class="space-y-4" onsubmit={withPassword}>
      <div>
        <h3 class="font-semibold break-words">{actions[action].title}{target ? ` ${target.name}` : ""}</h3>
        {#if last}
          <p class="text-sm text-muted-foreground mt-1">Your password will be enough to sign in. Admins get an alert if a channel is set up for it.</p>
        {:else if actions[action].note}
          <p class="text-sm text-muted-foreground mt-1">{actions[action].note}</p>
        {/if}
      </div>
      {#if passkeyHere}
        <Button variant={danger ? "destructive" : "default"} disabled={busy} onclick={withPasskey}><Fingerprint /> {actions[action].button} with a passkey</Button>
        <p class="text-sm text-muted-foreground">Or with your password:</p>
      {/if}
      <input type="text" autocomplete="username" value={$me?.user?.username} hidden />
      <div>
        <label for="factor-password" class="label">Your password</label>
        <!-- svelte-ignore a11y_autofocus -->
        <input id="factor-password" type="password" bind:value={password} required autofocus={!passkeyHere} autocomplete="current-password" class="input" />
      </div>
      {#if factor?.enabled}
        <div>
          <label for="factor-code" class="label">{factor.codes ? "Code from the app you use now" : "Recovery code"}</label>
          <input id="factor-code" bind:value={code} required autocomplete="one-time-code" autocapitalize="none" spellcheck="false" class="input font-mono" aria-describedby="factor-code-help" />
          <p id="factor-code-help" class="hint">
            {factor.codes ? "Or a recovery code. If you just used a code, wait for the next one." : "One of those you saved. Each works once."}
          </p>
        </div>
      {/if}
      {#if error}<p class="text-sm text-destructive" role="alert">{error}</p>{/if}
      <div class="flex gap-2">
        <Button type="submit" variant={passkeyHere ? "outline" : danger ? "destructive" : "default"} disabled={busy}>{actions[action].button}</Button>
        <Button variant="ghost" onclick={close}>Cancel</Button>
      </div>
    </form>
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
            <Button variant="ghost" size="icon" class="hover:text-destructive" aria-label="Remove {p.name}" title="Remove" onclick={() => start("remove", p)}><Trash2 /></Button>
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
            <Button variant="ghost" size="sm" onclick={() => start("move")}>Move to another app</Button>
            {#if !stuck}<Button variant="ghost" size="sm" class="hover:text-destructive" onclick={() => start("off")}>Turn off</Button>{/if}
          </div>
        {:else}
          <Button variant="outline" size="sm" onclick={() => start("on")}>Set up<span class="sr-only"> authenticator codes</span></Button>
        {/if}
      </li>
    </ul>

    <div class="flex flex-wrap gap-2">
      {#if canPasskey}<Button variant="outline" onclick={() => start("add")}><Plus /> Add a passkey</Button>{/if}
      {#if factor.enabled}<Button variant="outline" onclick={() => start("renew")}>New recovery codes</Button>{/if}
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
