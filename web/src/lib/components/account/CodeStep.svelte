<script lang="ts">
  import { api, ApiError } from "$lib/api";
  import Button from "../ui/Button.svelte";

  // The second step of signing in, after a password that was right
  interface Props {
    onfinish: () => Promise<void>;
    // Back to the password, with why
    oncancel: (reason?: string) => void;
  }
  let { onfinish, oncancel }: Props = $props();

  let code = $state("");
  let recovery = $state(false);
  let error = $state<string | null>(null);
  let busy = $state(false);
  let input = $state<HTMLInputElement>();

  $effect(() => input?.focus());

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    error = null;
    try {
      await api.auth.code(code);
      await onfinish();
    } catch (e) {
      if (e instanceof ApiError && e.status === 410) return oncancel(e.message);
      error = e instanceof ApiError ? e.message : "Couldn't reach the Docktrine API";
      input?.select();
    } finally {
      busy = false;
    }
  }

  function cancel() {
    api.auth.cancelCode().catch(() => {});
    oncancel();
  }

  function swap() {
    recovery = !recovery;
    code = "";
    error = null;
    input?.focus();
  }
</script>

<form class="space-y-4" onsubmit={submit}>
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
      {recovery ? "One of the ten you saved when you turned codes on. Each works once." : "It changes every 30 seconds."}
    </p>
  </div>
  {#if error}
    <p class="text-sm text-destructive" role="alert">{error}</p>
  {/if}
  <Button type="submit" size="lg" class="w-full" disabled={busy}>{busy ? "Signing in…" : "Sign in"}</Button>
</form>
<div class="mt-5 flex flex-wrap justify-between gap-x-4 gap-y-2 text-sm">
  <button type="button" class="text-link hover:underline" onclick={swap}>
    {recovery ? "Use the app instead" : "Use a recovery code"}
  </button>
  <button type="button" class="text-link hover:underline" onclick={cancel}>Cancel</button>
</div>
{#if recovery}
  <p class="hint">No codes left either? Whoever runs this server can reset it there.</p>
{/if}
