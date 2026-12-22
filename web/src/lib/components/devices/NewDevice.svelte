<script lang="ts">
  import { api, ApiError, type NetworkDevice } from "$lib/api";
  import { configFile, deviceNameError, generateKeyPair } from "$lib/wireguard";
  import { qrPath } from "$lib/qr";
  import Drawer from "../ui/Drawer.svelte";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { Check, Copy, Download } from "lucide-svelte";

  // Adding a device: the browser makes the key pair and sends the public
  // key; the config, with the private key, is shown here once and never
  // leaves the browser.
  interface Props {
    open: boolean;
    onclose: () => void;
    onadded: () => void;
  }
  let { open, onclose, onadded }: Props = $props();

  let name = $state("");
  let dns = $state(true);
  let touched = $state(false);
  let saving = $state(false);
  let error = $state<string | null>(null);
  // The new device and its config file, until the drawer closes
  let added = $state<{ device: NetworkDevice; file: string } | null>(null);
  let copied = $state(false);

  let nameError = $derived(deviceNameError(name.trim()));
  let qr = $derived(added ? qrPath(added.file) : null);

  function close() {
    // Forget the private key
    added = null;
    name = "";
    dns = true;
    touched = false;
    error = null;
    copied = false;
    onclose();
  }

  async function add(e: SubmitEvent) {
    e.preventDefault();
    touched = true;
    if (nameError) return;
    saving = true;
    error = null;
    try {
      const keys = await generateKeyPair();
      const r = await api.network.addDevice(name.trim(), keys.publicKey);
      added = { device: r.device, file: configFile(r.config, keys.privateKey, dns) };
      onadded();
    } catch (err) {
      error = err instanceof ApiError ? err.message : err instanceof Error ? err.message : "Couldn't add the device";
    } finally {
      saving = false;
    }
  }

  function download() {
    if (!added) return;
    const url = URL.createObjectURL(new Blob([added.file], { type: "text/plain" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `${added.device.name}.conf`;
    a.click();
    URL.revokeObjectURL(url);
  }

  async function copy() {
    if (!added) return;
    try {
      await navigator.clipboard.writeText(added.file);
      copied = true;
      setTimeout(() => (copied = false), 2000);
    } catch {
      // No clipboard over plain HTTP: the text is there to select
    }
  }
</script>

<Drawer {open} title={added ? `${added.device.name} added` : "Add a device"} subtitle={added ? `${added.device.address} on the network` : "A laptop or phone, with the WireGuard app"} onclose={close}>
  {#if !added}
    <form class="space-y-5" onsubmit={add} data-testid="new-device">
      <div>
        <label for="device-name" class="label">Name</label>
        <input
          id="device-name"
          class="input font-mono"
          bind:value={name}
          onblur={() => (touched = true)}
          placeholder="laptop"
          maxlength="15"
          autocomplete="off"
          autocapitalize="none"
          spellcheck="false"
          aria-invalid={touched && !!nameError}
          aria-describedby="device-name-help"
        />
        <p id="device-name-help" class="mt-1.5 text-[13px] {touched && nameError ? 'text-destructive' : 'text-muted-foreground'}">
          {touched && nameError ? nameError : "Lowercase letters, digits and dashes, up to 15: the WireGuard app names the tunnel after it."}
        </p>
      </div>
      <label class="flex items-start gap-2.5 text-sm">
        <input type="checkbox" class="mt-1" bind:checked={dns} />
        <span>
          Use the network's DNS
          <span class="block text-[13px] text-muted-foreground">
            Names like <code class="font-mono">production.db.internal</code> work on the device. Other lookups go through the gateway too while the tunnel is on. Leave it off to reach services by address.
          </span>
        </span>
      </label>
      <p class="text-[13px] text-muted-foreground">
        This browser makes the device's key. Docktrine gets only its public half, so the config is shown once, here. It reaches the private services you may connect to, and nothing else.
      </p>
      {#if error}<Alert kind="error">{error}</Alert>{/if}
      <Button type="submit" disabled={saving}>{saving ? "Adding…" : "Add device"}</Button>
    </form>
  {:else}
    <div class="space-y-5" data-testid="device-config">
      <Alert kind="warning">This is the only time the config is shown: it holds the device's private key, which Docktrine doesn't keep.</Alert>
      <section>
        <h3 class="font-semibold">On a phone</h3>
        <p class="text-sm text-muted-foreground mt-1">In the WireGuard app, add a tunnel and scan this code.</p>
        {#if qr}
          <svg
            class="mt-3 w-full max-w-[18rem] aspect-square rounded-md"
            viewBox="0 0 {qr.size} {qr.size}"
            shape-rendering="crispEdges"
            role="img"
            aria-label="QR code of {added.device.name}'s WireGuard config"
            data-testid="device-qr"
          >
            <rect width={qr.size} height={qr.size} fill="#fff" />
            <path d={qr.path} fill="#000" />
          </svg>
        {/if}
      </section>
      <section>
        <h3 class="font-semibold">On a computer</h3>
        <p class="text-sm text-muted-foreground mt-1">
          Download the file and import it in the WireGuard app, or put it in <code class="font-mono">/etc/wireguard/</code> and run
          <code class="font-mono">wg-quick up {added.device.name}</code>.
        </p>
        <div class="mt-3 flex flex-wrap gap-2">
          <Button onclick={download}><Download /> Download {added.device.name}.conf</Button>
          <Button variant="outline" onclick={copy}>{#if copied}<Check /> Copied{:else}<Copy /> Copy{/if}</Button>
        </div>
        <pre class="mt-3 rounded-md border bg-muted/40 p-3 font-mono text-[12px] leading-relaxed overflow-x-auto select-all" data-testid="device-file">{added.file}</pre>
      </section>
    </div>
  {/if}
  {#snippet footer()}
    <div class="flex justify-end">
      <Button variant={added ? "default" : "ghost"} onclick={close}>{added ? "Done, I've saved it" : "Cancel"}</Button>
    </div>
  {/snippet}
</Drawer>
