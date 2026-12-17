<script lang="ts">
  // The load balancer's settings: how certificates are got, and the
  // gateway ports apps may take
  import { api, ApiError, type LBCertificates, type LBSettings } from "$lib/api";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { LoaderCircle } from "lucide-svelte";
  import { lines } from "./util";

  let { certs, settings, manage, onchange }: { certs: LBCertificates; settings: LBSettings; manage: boolean; onchange: () => void } = $props();

  type CertForm = { acme_ca: string; acme_email: string; dns_provider: string; dns_token: string; dns_wildcards: string; default_id: number };
  let certForm = $state<CertForm>(fromSettings());
  let savingCerts = $state(false);
  let certFormError = $state<string | null>(null);
  let appPorts = $state(settings.app_ports ?? "");
  let savingAppPorts = $state(false);
  let appPortsError = $state<string | null>(null);

  function fromSettings(): CertForm {
    return {
      acme_ca: settings.acme_ca,
      acme_email: settings.acme_email,
      dns_provider: settings.dns_provider,
      dns_token: "",
      dns_wildcards: (settings.dns_wildcards ?? []).join("\n"),
      default_id: settings.default_certificate_id ?? 0,
    };
  }

  async function saveCertSettings() {
    savingCerts = true;
    certFormError = null;
    try {
      await api.lb.updateSettings({
        acme_ca: certForm.acme_ca,
        acme_email: certForm.acme_email.trim(),
        dns_provider: certForm.dns_provider,
        ...(certForm.dns_token ? { dns_token: certForm.dns_token } : {}),
        dns_wildcards: certForm.dns_provider ? lines(certForm.dns_wildcards) : [],
        default_certificate_id: Number(certForm.default_id) || 0,
      });
      // Write-only: it's stored, and never shown again
      certForm.dns_token = "";
      toast("Certificate settings saved");
      onchange();
    } catch (e) {
      certFormError = e instanceof ApiError ? e.message : "Couldn't save the settings";
    } finally {
      savingCerts = false;
    }
  }

  async function saveAppPorts() {
    savingAppPorts = true;
    appPortsError = null;
    try {
      const s = await api.lb.updateSettings({ app_ports: appPorts.trim() });
      appPorts = s.app_ports ?? "";
      toast("App ports saved");
      onchange();
    } catch (e) {
      appPortsError = e instanceof ApiError ? e.message : "Couldn't save the app ports";
    } finally {
      savingAppPorts = false;
    }
  }
</script>

{#if !manage}<p class="text-sm text-muted-foreground mb-4" data-testid="read-only">You can see these settings; changing them needs <code>routes.manage</code>.</p>{/if}
<section>
  <h2 class="section-title mb-3">Certificates</h2>
  <p class="text-sm text-muted-foreground mb-3">
    Where Caddy gets certificates. A default certificate (an uploaded wildcard, or one Caddy gets by DNS-01) covers many hostnames at once.
  </p>
  <form class="riveted px-4 sm:px-6 py-4" onsubmit={(e) => { e.preventDefault(); saveCertSettings(); }} data-testid="cert-settings">
   <fieldset disabled={!manage} class="grid gap-4 sm:grid-cols-2">
    <div>
      <label class="label" for="c-ca">Certificate authority</label>
      <select id="c-ca" bind:value={certForm.acme_ca} class="input">
        <option value="production">Let's Encrypt (ZeroSSL as fallback)</option>
        <option value="staging">Let's Encrypt staging: untrusted, for trying things out</option>
      </select>
    </div>
    <div>
      <label class="label" for="c-email">ACME email</label>
      <input id="c-email" bind:value={certForm.acme_email} class="input" placeholder="ops@example.com" autocomplete="off" />
    </div>
    <div>
      <label class="label" for="c-default">Default certificate</label>
      <select id="c-default" bind:value={certForm.default_id} class="input">
        <option value={0}>{certForm.dns_provider && lines(certForm.dns_wildcards).length ? "The DNS-01 wildcards below" : "None"}</option>
        {#each certs.uploaded as c}<option value={c.id}>{c.name} ({c.domains.join(", ")})</option>{/each}
      </select>
    </div>
    <div>
      <label class="label" for="c-dns">DNS provider, for DNS-01 and wildcards</label>
      <select id="c-dns" bind:value={certForm.dns_provider} class="input">
        <option value="">None</option>
        <option value="cloudflare">Cloudflare</option>
      </select>
    </div>
    {#if certForm.dns_provider}
      <div>
        <label class="label" for="c-token">API token (Zone.DNS edit)</label>
        <input id="c-token" type="password" bind:value={certForm.dns_token} class="input font-mono" autocomplete="off"
          placeholder={settings.dns_token_set && settings.dns_provider === certForm.dns_provider ? "Stored; type to replace" : ""} />
      </div>
      <div>
        <label class="label" for="c-wild">Wildcards to get by DNS-01 (optional)</label>
        <textarea id="c-wild" bind:value={certForm.dns_wildcards} class="input font-mono h-16 py-2" placeholder="*.apps.example.com" spellcheck="false"></textarea>
      </div>
    {/if}
    {#if certFormError}<div class="sm:col-span-2"><Alert>{certFormError}</Alert></div>{/if}
    {#if manage}<div class="sm:col-span-2 flex justify-end gap-2">
      <Button variant="outline" type="button" onclick={() => (certForm = fromSettings())}>Reset</Button>
      <Button type="submit" disabled={savingCerts}>{#if savingCerts}<LoaderCircle class="animate-spin" />{/if} Save</Button>
    </div>{/if}
   </fieldset>
  </form>
</section>

<section class="mt-10">
  <h2 class="section-title mb-3">Ports apps may take</h2>
  <p class="text-sm text-muted-foreground mb-3">
    Gateway ports an app's <code>docktrine.yaml</code> can ask for under <code>routes:</code>, for databases, game servers and
    anything else that isn't HTTP. Leave it empty and only custom routes open ports.
  </p>
  <form class="riveted px-4 sm:px-6 py-4 flex flex-wrap items-end gap-3" onsubmit={(e) => { e.preventDefault(); saveAppPorts(); }} data-testid="app-ports">
    <div class="grow min-w-48">
      <label class="label" for="app-ports">Ports and ranges</label>
      <input id="app-ports" disabled={!manage} bind:value={appPorts} class="input font-mono" placeholder="5432,6379,27000-27100" autocomplete="off" spellcheck="false" />
    </div>
    {#if manage}<Button type="submit" disabled={savingAppPorts}>{#if savingAppPorts}<LoaderCircle class="animate-spin" />{/if} Save</Button>{/if}
    {#if appPortsError}<div class="basis-full"><Alert>{appPortsError}</Alert></div>{/if}
  </form>
</section>
