<script lang="ts">
  import { api, ApiError, type TOTPSetup } from "$lib/api";
  import { createPasskey, passkeysWork, PasskeyError, type PasskeyOptions } from "$lib/passkeys";
  import Button from "../ui/Button.svelte";
  import NewApp from "./NewApp.svelte";
  import NewPasskey from "./NewPasskey.svelte";
  import RecoveryCodes from "./RecoveryCodes.svelte";
  import { Fingerprint, Smartphone } from "lucide-svelte";

  // Setting up a second factor to finish signing in, where everyone needs one
  interface Props {
    username: string;
    onfinish: () => Promise<void>;
    // Back to the password, with why
    oncancel: (reason?: string) => void;
  }
  let { username, onfinish, oncancel }: Props = $props();

  let setup = $state<TOTPSetup | null>(null);
  let options = $state<PasskeyOptions | null>(null);
  let codes = $state<string[]>([]);
  let error = $state<string | null>(null);
  let busy = $state(false);
  const canPasskey = passkeysWork();

  async function run(fn: () => Promise<void>) {
    busy = true;
    error = null;
    try {
      await fn();
    } catch (e) {
      if (e instanceof ApiError && e.status === 410) return oncancel(e.message);
      error = e instanceof ApiError || e instanceof PasskeyError ? e.message : "Couldn't reach the Docktrine API";
    } finally {
      busy = false;
    }
  }

  const back = () => {
    setup = options = error = null;
  };
  function cancel() {
    api.auth.cancelCode().catch(() => {});
    oncancel();
  }
</script>

{#if codes.length}
  <RecoveryCodes {codes} {username} ondone={onfinish} />
{:else if setup}
  <NewApp {setup} {busy} {error} button="Turn on" oncancel={back} onconfirm={(code) => run(async () => { codes = (await api.auth.enrol.confirmTOTP(code)).recovery_codes; })} />
{:else if options}
  <NewPasskey
    {busy}
    {error}
    oncancel={back}
    oncreate={(name) => run(async () => { codes = (await api.auth.enrol.confirmPasskey(name, await createPasskey(options!))).recovery_codes; })}
  />
{:else}
  <div class="space-y-4" data-testid="enrol">
    <div>
      <h2 class="font-semibold">Set up a second factor</h2>
      <p class="text-sm text-muted-foreground mt-1">Everyone needs one here, so that a stolen password isn't enough. It takes a minute.</p>
    </div>
    {#if canPasskey}
      <div>
        <Button size="lg" class="w-full" disabled={busy} onclick={() => run(async () => { options = await api.auth.enrol.startPasskey(); })}><Fingerprint /> Create a passkey</Button>
        <p class="hint">Sign in with your fingerprint, face or PIN, without the password.</p>
      </div>
    {/if}
    <div>
      <Button size="lg" variant={canPasskey ? "outline" : "default"} class="w-full" disabled={busy} onclick={() => run(async () => { setup = await api.auth.enrol.startTOTP(); })}><Smartphone /> Use an authenticator app</Button>
      <p class="hint">A code from your phone, after your password.</p>
    </div>
    {#if error}<p class="text-sm text-destructive" role="alert">{error}</p>{/if}
    <button type="button" class="text-sm text-link hover:underline" onclick={cancel}>Cancel</button>
  </div>
{/if}
