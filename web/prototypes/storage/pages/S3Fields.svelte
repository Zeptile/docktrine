<script lang="ts" module>
  export interface S3 { address: string; bucket: string; prefix: string; region: string; access: string; secret: string; ca: string }
  export const ready = (f: S3, known = false) => /^https:\/\/.+/.test(f.address.trim()) && !!f.bucket.trim() && (known || (!!f.access.trim() && !!f.secret.trim()));
</script>

<script lang="ts">
  // Where outside S3 is and what opens it. databases/S3Form has the same
  // fields, and takes them from here
  import { ChevronRight } from "lucide-svelte";
  // known: it has keys already, which stay unless typed again
  let { f = $bindable(), known = false }: { f: S3; known?: boolean } = $props();
  const id = $props.id();
  let plain = $derived(/^http:/i.test(f.address.trim()));
  const kept = $derived(known ? "kept, type to change it" : "");
</script>

{#snippet field(key: keyof S3, label: string, placeholder = "", secret = false)}
  <div><label class="label" for="{id}-{key}">{label}</label><input id="{id}-{key}" class="input font-mono" type={secret ? "password" : "text"} autocomplete={secret ? "new-password" : "off"} spellcheck="false" {placeholder} bind:value={f[key]} /></div>
{/snippet}

<div>
  <label class="label" for="{id}-address">Address</label>
  <input id="{id}-address" class="input font-mono" placeholder="https://s3.example.com" autocomplete="off" spellcheck="false" aria-invalid={plain} bind:value={f.address} />
  <p class="hint {plain ? 'text-destructive' : ''}">It has to be HTTPS. A private certificate will do.</p>
</div>
<div class="grid sm:grid-cols-2 gap-4">
  {@render field("bucket", "Bucket")}
  {@render field("prefix", "Folder", "docktrine")}
  {@render field("access", "Access key", kept)}
  {@render field("secret", "Secret key", kept, true)}
  {@render field("region", "Region", "us-east-1")}
</div>
<details class="group">
  <summary class="cursor-pointer select-none text-sm text-muted-foreground hover:text-foreground inline-flex items-center gap-1 list-none"><ChevronRight class="size-4 transition-transform group-open:rotate-90" /> Private certificate</summary>
  <div class="mt-4">
    <label class="label" for="{id}-ca">Certificate of its authority</label>
    <textarea id="{id}-ca" class="input font-mono text-[13px] h-28" spellcheck="false" placeholder="-----BEGIN CERTIFICATE-----" bind:value={f.ca}></textarea>
  </div>
</details>
