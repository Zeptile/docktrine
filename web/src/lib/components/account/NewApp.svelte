<script lang="ts">
  import type { TOTPSetup } from "$lib/api";
  import { qrPath } from "$lib/qr";
  import Button from "../ui/Button.svelte";

  // An authenticator app being set up: the QR code, then a code from it
  interface Props {
    setup: TOTPSetup;
    button: string;
    busy: boolean;
    error: string | null;
    onconfirm: (code: string) => void;
    oncancel: () => void;
  }
  let { setup, button, busy, error, onconfirm, oncancel }: Props = $props();

  let code = $state("");
  let qr = $derived(qrPath(setup.uri));
  let secretShown = $derived(setup.secret.replace(/(.{4})(?=.)/g, "$1 "));
</script>

<form
  class="space-y-4"
  onsubmit={(e) => {
    e.preventDefault();
    onconfirm(code);
  }}
>
  <div>
    <p class="text-sm">Scan this with an authenticator app, such as the one your password manager has.</p>
    <svg
      class="mt-3 w-full max-w-[14rem] aspect-square rounded-md border"
      viewBox="0 0 {qr.size} {qr.size}"
      shape-rendering="crispEdges"
      role="img"
      aria-label="QR code for your authenticator app"
      data-testid="totp-qr"
    >
      <rect width={qr.size} height={qr.size} fill="#fff" />
      <path d={qr.path} fill="#000" />
    </svg>
    <p class="hint">Can't scan it? Type this key into the app:</p>
    <code class="block mt-1 text-[13px] break-words select-all" data-testid="totp-secret">{secretShown}</code>
  </div>
  <div>
    <label for="totp-code" class="label">The code the app shows</label>
    <!-- svelte-ignore a11y_autofocus -->
    <input id="totp-code" bind:value={code} required autofocus inputmode="numeric" autocomplete="one-time-code" placeholder="123456" class="input font-mono tracking-[0.3em] max-w-56" />
  </div>
  {#if error}<p class="text-sm text-destructive" role="alert">{error}</p>{/if}
  <div class="flex gap-2">
    <Button type="submit" disabled={busy}>{busy ? "Checking…" : button}</Button>
    <Button variant="ghost" onclick={oncancel}>Cancel</Button>
  </div>
</form>
