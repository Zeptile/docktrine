<script lang="ts">
  import { deviceName } from "$lib/passkeys";
  import Button from "../ui/Button.svelte";
  import { Fingerprint } from "lucide-svelte";

  // A passkey being added: its name, then the browser's prompt. That has to
  // follow a click, so the options were fetched before
  interface Props {
    busy: boolean;
    error: string | null;
    oncreate: (name: string) => void;
    oncancel: () => void;
  }
  let { busy, error, oncreate, oncancel }: Props = $props();
  let name = $state(deviceName(navigator.userAgent));
</script>

<form
  class="space-y-4"
  onsubmit={(e) => {
    e.preventDefault();
    oncreate(name);
  }}
>
  <div>
    <label for="passkey-name" class="label">Name</label>
    <!-- svelte-ignore a11y_autofocus -->
    <input id="passkey-name" bind:value={name} required autofocus maxlength="64" autocomplete="off" class="input" aria-describedby="passkey-name-help" />
    <p id="passkey-name-help" class="hint">
      To tell it from your others. Your browser asks where to keep it: this device, a phone, a security key or a password manager.
    </p>
  </div>
  {#if error}<p class="text-sm text-destructive" role="alert">{error}</p>{/if}
  <div class="flex gap-2">
    <Button type="submit" disabled={busy}><Fingerprint /> {busy ? "Waiting…" : "Create passkey"}</Button>
    <Button variant="ghost" onclick={oncancel}>Cancel</Button>
  </div>
</form>
