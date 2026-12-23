<script lang="ts">
  import { api, ApiError, type Confirm } from "$lib/api";
  import { identityRequest } from "$lib/identity";
  import { me } from "$lib/session";
  import { askPasskey, passkeysWork, PasskeyError } from "$lib/passkeys";
  import Button from "../ui/Button.svelte";
  import { Fingerprint } from "lucide-svelte";

  let dialog: HTMLDialogElement;
  let password = $state("");
  let code = $state("");
  let error = $state<string | null>(null);
  let busy = $state(false);

  let factor = $derived($me?.second_factor);
  let passkeyHere = $derived(passkeysWork() && !!factor?.passkeys.some((p) => p.hostname === location.hostname));

  $effect(() => {
    if ($identityRequest && !dialog.open) {
      password = code = "";
      error = null;
      dialog.showModal();
    }
    if (!$identityRequest && dialog.open) dialog.close();
  });
  // Signed out meanwhile: the sign-in page takes over
  $effect(() => {
    if (!$me) $identityRequest?.done(false);
  });

  const sentence = (reason: string) => (reason ? `${reason[0].toUpperCase()}${reason.slice(1)}. ` : "");
  const cancel = () => $identityRequest?.done(false);

  async function confirm(who: () => Promise<Confirm>) {
    // Closed and opened again while this ran, it's for another request
    const request = $identityRequest;
    busy = true;
    error = null;
    try {
      await api.me.confirm(await who());
      request?.done(true);
    } catch (e) {
      error = e instanceof ApiError || e instanceof PasskeyError ? e.message : "Couldn't reach the Docktrine API";
    } finally {
      busy = false;
    }
  }

  function withPassword(e: SubmitEvent) {
    e.preventDefault();
    confirm(async () => ({ password, code }));
  }
  const withPasskey = () => confirm(async () => ({ passkey: await askPasskey(await api.me.passkeyOptions()) }));
</script>

<dialog
  bind:this={dialog}
  onclose={cancel}
  aria-labelledby="identity-title"
  class="w-[min(28rem,calc(100vw-2rem))] rounded-lg border bg-card text-foreground p-0 shadow-2xl backdrop:bg-[rgb(var(--terminal)/0.55)] backdrop:backdrop-blur-[2px]"
>
  {#if $identityRequest}
    <form class="p-6 border-t-4 border-t-brass rounded-t-lg space-y-4" onsubmit={withPassword}>
      <div>
        <h2 id="identity-title" class="text-lg font-semibold">Confirm it's you</h2>
        <p class="text-sm text-muted-foreground mt-2 break-words">
          {sentence($identityRequest.reason)}This is a sensitive action, and you last signed in or confirmed a while ago. You won't be asked again for 5 minutes.
        </p>
      </div>
      {#if passkeyHere}
        <!-- svelte-ignore a11y_autofocus -->
        <Button type="button" autofocus disabled={busy} onclick={withPasskey}><Fingerprint /> Use a passkey</Button>
        <p class="text-sm text-muted-foreground">Or with your password:</p>
      {/if}
      <input type="text" autocomplete="username" value={$me?.user?.username} hidden />
      <div>
        <label for="identity-password" class="label">Your password</label>
        <!-- svelte-ignore a11y_autofocus -->
        <input id="identity-password" type="password" bind:value={password} required autofocus={!passkeyHere} autocomplete="current-password" class="input" />
      </div>
      {#if factor?.enabled}
        <div>
          <label for="identity-code" class="label">{factor.codes ? "Code from your authenticator app" : "Recovery code"}</label>
          <input id="identity-code" bind:value={code} required autocomplete="one-time-code" autocapitalize="none" spellcheck="false" class="input font-mono" aria-describedby="identity-code-help" />
          <p id="identity-code-help" class="hint">
            {factor.codes ? "Or a recovery code. If you just used a code, wait for the next one." : "One of those you saved. Each works once."}
          </p>
        </div>
      {/if}
      {#if error}<p class="text-sm text-destructive" role="alert">{error}</p>{/if}
      <div class="flex justify-end gap-2">
        <Button type="button" variant="outline" onclick={cancel}>Cancel</Button>
        <Button type="submit" variant={passkeyHere ? "outline" : "default"} disabled={busy}>Confirm</Button>
      </div>
    </form>
  {/if}
</dialog>
