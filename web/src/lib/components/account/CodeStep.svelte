<script lang="ts">
  import { api, ApiError, type SecondStep } from "$lib/api";
  import { askPasskey, passkeysWork, PasskeyError } from "$lib/passkeys";
  import Button from "../ui/Button.svelte";
  import { Fingerprint } from "lucide-svelte";

  // The second step of signing in, after a password that was right: a
  // passkey, a code from the app or a recovery code
  interface Props {
    step: SecondStep;
    onfinish: () => Promise<void>;
    // Back to the password, with why
    oncancel: (reason?: string) => void;
  }
  let { step, onfinish, oncancel }: Props = $props();

  type Way = "passkey" | "app" | "recovery";
  const labels: Record<Way, string> = { passkey: "Use a passkey", app: "Use the authenticator app", recovery: "Use a recovery code" };
  // svelte-ignore state_referenced_locally
  const ways: Way[] = [
    ...(step.passkeys && passkeysWork() ? (["passkey"] as const) : []),
    ...(step.codes ? (["app"] as const) : []),
    "recovery",
  ];

  let way = $state<Way>(ways[0]);
  let recovery = $derived(way === "recovery");
  let code = $state("");
  let error = $state<string | null>(null);
  let busy = $state(false);
  let input = $state<HTMLInputElement>();

  $effect(() => input?.focus());

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    error = null;
    try {
      if (way === "passkey") await api.auth.passkey(await askPasskey(await api.auth.passkeyOptions(true)));
      else await api.auth.code(code);
      await onfinish();
    } catch (e) {
      if (e instanceof ApiError && e.status === 410) return oncancel(e.message);
      error = e instanceof ApiError || e instanceof PasskeyError ? e.message : "Couldn't reach the Docktrine API";
      input?.select();
    } finally {
      busy = false;
    }
  }

  function cancel() {
    api.auth.cancelCode().catch(() => {});
    oncancel();
  }

  function swap(to: Way) {
    way = to;
    code = "";
    error = null;
  }
</script>

<form class="space-y-4" onsubmit={submit}>
  {#if way === "passkey"}
    <p class="text-sm">Your password is right. Now confirm it's you with a passkey.</p>
  {:else}
    {#if step.passkey_hosts?.length && !step.codes}
      <p class="text-sm">
        Your passkeys only work at <strong class="break-words">{step.passkey_hosts.join(", ")}</strong>. Sign in there, or use a recovery code and add one for this hostname.
      </p>
    {/if}
    <div>
      <label for="code" class="label">{recovery ? "Recovery code" : "Code from your authenticator app"}</label>
      <input
        id="code"
        bind:this={input}
        bind:value={code}
        required
        autocomplete={recovery ? "off" : "one-time-code"}
        inputmode={recovery ? "text" : "numeric"}
        autocapitalize="none"
        spellcheck="false"
        placeholder={recovery ? "xxxx-xxxx-xxxx-xxxx" : "123456"}
        class="input font-mono {recovery ? '' : 'tracking-[0.3em]'}"
        aria-describedby="code-help"
      />
      <p id="code-help" class="hint">
        {recovery ? "One of the ten you saved when you set up your second factor. Each works once." : "It changes every 30 seconds."}
      </p>
    </div>
  {/if}
  {#if error}
    <p class="text-sm text-destructive" role="alert">{error}</p>
  {/if}
  <Button type="submit" size="lg" class="w-full" disabled={busy}>
    {#if way === "passkey"}<Fingerprint /> {busy ? "Waiting…" : "Use a passkey"}{:else}{busy ? "Signing in…" : "Sign in"}{/if}
  </Button>
</form>
<div class="mt-5 flex flex-wrap justify-between gap-x-4 gap-y-2 text-sm">
  {#each ways.filter((w) => w !== way) as w}
    <button type="button" class="text-link hover:underline" onclick={() => swap(w)}>{labels[w]}</button>
  {/each}
  <button type="button" class="text-link hover:underline" onclick={cancel}>Cancel</button>
</div>
{#if recovery}
  <p class="hint">No codes left either? Whoever runs this server can reset it there.</p>
{/if}
