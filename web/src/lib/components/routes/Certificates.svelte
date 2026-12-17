<script lang="ts">
  // What the gateway serves for each hostname, worst first, and the
  // uploaded certificates. How certificates are got is under Settings.
  import { api, ApiError, type LBCertificates } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import { LoaderCircle, RefreshCw, Upload, Trash2, Search } from "lucide-svelte";
  import { daysLeft, expiring, dateOf } from "./util";

  let { certs, manage, onchange }: { certs: LBCertificates; manage: boolean; onchange: () => void } = $props();

  let checked = $state<LBCertificates | null>(null);
  let shown = $derived(checked ?? certs);
  let checking = $state(false);
  let upload = $state<{ name: string; cert: string; key: string } | null>(null);
  let uploading = $state(false);
  let uploadError = $state<string | null>(null);
  let q = $state("");
  let limit = $state(50);

  // Missing first, then the soonest to expire
  let served = $derived(
    [...shown.served]
      .filter((c) => !q.trim() || c.hostname.includes(q.trim().toLowerCase()))
      .sort((a, b) => Number(!!b.missing) - Number(!!a.missing) || new Date(a.not_after).getTime() - new Date(b.not_after).getTime())
  );

  async function checkNow() {
    checking = true;
    try {
      checked = await api.lb.certificates(true);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't check the certificates", "error");
    } finally {
      checking = false;
    }
  }

  async function readFile(e: Event, field: "cert" | "key") {
    const f = (e.target as HTMLInputElement).files?.[0];
    if (f && upload) upload[field] = await f.text();
  }

  async function submitUpload() {
    if (!upload) return;
    uploading = true;
    uploadError = null;
    try {
      const c = await api.lb.uploadCertificate({ name: upload.name, cert_pem: upload.cert, key_pem: upload.key });
      upload = null;
      toast(`Uploaded ${c.name} for ${c.domains.join(", ")}`);
      checked = null;
      onchange();
    } catch (e) {
      uploadError = e instanceof ApiError ? e.message : "Couldn't upload the certificate";
    } finally {
      uploading = false;
    }
  }

  async function removeCert(id: number, name: string) {
    const ok = await confirmAction({
      title: `Delete certificate ${name}?`,
      message: shown.default_certificate_id === id ? "It's the default certificate: hostnames it covers get certificates of their own again." : "Its key is deleted too.",
      confirmLabel: "Delete certificate",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.lb.deleteCertificate(id);
      toast(`Deleted certificate ${name}`);
      checked = null;
      onchange();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't delete the certificate", "error");
    }
  }
</script>

<section data-testid="certificates">
  <div class="flex flex-wrap items-center justify-between gap-3 mb-3">
    <p class="text-sm text-muted-foreground max-w-3xl">
      Caddy gets a certificate for each hostname by itself; a default certificate covers many at once (Settings). You get an alert when one has less than 14 days left.
      {#if shown.served.length}Last checked {timeAgo(shown.served[0].checked_at)}.{/if}
    </p>
    <div class="flex gap-2">
      <Button size="sm" variant="outline" onclick={checkNow} disabled={checking}>
        {#if checking}<LoaderCircle class="animate-spin" />{:else}<RefreshCw />{/if} Check now
      </Button>
      {#if manage}<Button size="sm" variant="outline" onclick={() => { upload = { name: "", cert: "", key: "" }; uploadError = null; }}><Upload /> Upload</Button>{/if}
    </div>
  </div>

  {#if shown.uploaded.length}
    <h2 class="section-title mt-6 mb-3">Uploaded</h2>
    <div class="riveted overflow-x-auto relative">
      <table class="w-full text-sm" data-testid="uploaded">
        <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
          <tr class="border-b">
            <th class="font-medium px-4 py-2.5">Name</th>
            <th class="font-medium px-3 py-2.5">Domains</th>
            <th class="font-medium px-3 py-2.5">Expires</th>
            {#if manage}<th class="px-3 py-2.5"><span class="sr-only">Actions</span></th>{/if}
          </tr>
        </thead>
        <tbody>
          {#each shown.uploaded as c (c.id)}
            <tr class="border-b last:border-0 align-top">
              <td class="px-4 py-2.5"><span class="font-semibold">{c.name}</span>
                <span class="text-[12px] text-muted-foreground">#{c.id}{#if shown.default_certificate_id === c.id}, default{/if}</span></td>
              <td class="px-3 py-2.5 font-mono text-[13px] break-all">{c.domains.join(" ")}</td>
              <td class="px-3 py-2.5 text-[13px] whitespace-nowrap {daysLeft({ not_after: c.expires_at }) < 14 ? 'text-destructive' : ''}">{dateOf(c.expires_at)}</td>
              {#if manage}<td class="px-3 py-2 text-right">
                <Button size="icon" variant="ghost" class="h-8 w-8 hover:text-destructive" title="Delete {c.name}" aria-label="Delete {c.name}" onclick={() => removeCert(c.id, c.name)}><Trash2 /></Button>
              </td>{/if}
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}

  <div class="flex flex-wrap items-center justify-between gap-3 mt-8 mb-3">
    <h2 class="section-title">Served</h2>
    {#if shown.served.length > 10}
      <div class="relative w-full sm:w-72">
        <Search class="absolute left-3 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" />
        <input type="search" bind:value={q} class="input h-9 pl-9" placeholder="Search hostnames" aria-label="Search hostnames" autocomplete="off" spellcheck="false" />
      </div>
    {/if}
  </div>
  {#if shown.served.length === 0}
    <p class="text-sm text-muted-foreground">Nothing checked yet. Check now asks the gateway for each hostname's certificate.</p>
  {:else if served.length === 0}
    <p class="text-sm text-muted-foreground">No hostname matches.</p>
  {:else}
    <div class="riveted overflow-x-auto relative">
      <table class="w-full text-sm" data-testid="served">
        <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
          <tr class="border-b">
            <th class="font-medium px-4 py-2.5">Hostname</th>
            <th class="font-medium px-3 py-2.5">Issuer</th>
            <th class="font-medium px-3 py-2.5">Expires</th>
          </tr>
        </thead>
        <tbody>
          {#each served.slice(0, limit) as c (`${c.hostname}:${c.port ?? 443}`)}
            <tr class="border-b last:border-0 align-top">
              <td class="px-4 py-2 font-mono text-[13px] break-all">{c.hostname}{#if c.port && c.port !== 443}<span class="text-muted-foreground">:{c.port}</span>{/if}</td>
              <td class="px-3 py-2 text-[13px]">{#if c.missing}<span class="text-destructive">none yet{c.error ? `: ${c.error}` : ""}</span>{:else}{c.certificate_id ? "uploaded" : c.issuer}{/if}</td>
              <td class="px-3 py-2 text-[13px] whitespace-nowrap {!c.missing && expiring(c) ? 'text-destructive' : ''}">{c.missing ? "-" : `${dateOf(c.not_after)}, ${daysLeft(c)}d left`}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if served.length > limit}
      <div class="mt-3 text-center"><Button variant="outline" size="sm" onclick={() => (limit += 100)}>Show {Math.min(100, served.length - limit)} more of {served.length - limit}</Button></div>
    {/if}
  {/if}
</section>

<Drawer open={!!upload} title="Upload a certificate" subtitle="For routes pinned to it, or as the default certificate. The key is stored encrypted and never shown again." onclose={() => (upload = null)}>
  {#if upload}
    <form id="upload-form" class="space-y-4" onsubmit={(e) => { e.preventDefault(); submitUpload(); }}>
      <div>
        <label class="label" for="u-name">Name</label>
        <input id="u-name" bind:value={upload.name} class="input" placeholder="Wildcard example.com" />
      </div>
      <div>
        <label class="label" for="u-cert">Certificate (PEM, the chain after it)</label>
        <textarea id="u-cert" bind:value={upload.cert} class="input font-mono text-[12px] h-28 py-2" placeholder="-----BEGIN CERTIFICATE-----" spellcheck="false"></textarea>
        <input type="file" accept=".pem,.crt,.cer" class="mt-1 text-[13px]" aria-label="Certificate file" onchange={(e) => readFile(e, "cert")} />
      </div>
      <div>
        <label class="label" for="u-key">Private key (PEM)</label>
        <textarea id="u-key" bind:value={upload.key} class="input font-mono text-[12px] h-28 py-2" placeholder="-----BEGIN PRIVATE KEY-----" spellcheck="false"></textarea>
        <input type="file" accept=".pem,.key" class="mt-1 text-[13px]" aria-label="Key file" onchange={(e) => readFile(e, "key")} />
      </div>
      {#if uploadError}<Alert>{uploadError}</Alert>{/if}
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={() => (upload = null)}>Cancel</Button>
      <Button type="submit" form="upload-form" disabled={uploading}>{#if uploading}<LoaderCircle class="animate-spin" />{/if} Upload</Button>
    </div>
  {/snippet}
</Drawer>
