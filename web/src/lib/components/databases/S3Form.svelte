<script lang="ts">
  // S3 as a second place for snapshots: where it is and what opens it. A new
  // one then shows its encryption key, and begins once that comes back
  import { api, ApiError, type DatabaseSnapshots, type NewS3Key, type S3Request, type SnapshotTarget } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { localTime, sentence, utcTime } from "$lib/databases";
  import { toast } from "$lib/toast";
  import { ChevronRight, Copy, Download } from "lucide-svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Checks from "../ui/Checks.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Section from "../ui/Section.svelte";

  let { name, node, target, open, here, onclose, changed }: {
    name: string; node: string; target?: SnapshotTarget; open: boolean; here: string; onclose: () => void; changed: (s: DatabaseSnapshots) => void;
  } = $props();

  let f = $state({ endpoint: "", bucket: "", region: "", path: "", access: "", secret: "", ca: "", key: "", keep: 30, time: "03:00" });
  let more = $state(false);
  let sending = $state(false);
  let refused = $state("");
  let made = $state<NewS3Key | null>(null);
  let typed = $state("");
  let filled = false;
  $effect(() => {
    if (!open) {
      filled = false;
      // It isn't shown again
      made = null;
    } else if (!filled) {
      filled = true;
      const s = target?.s3;
      f = {
        endpoint: s?.endpoint ?? "", bucket: s?.bucket ?? "", region: s?.region ?? "", path: s?.path ?? "", access: "", secret: "", ca: s?.ca_cert ?? "", key: "",
        keep: target?.keep_days ?? 30, time: localTime(target?.daily_at ?? "03:00"),
      };
      [more, refused, typed] = [!!s?.ca_cert, "", ""];
    }
  });
  let used = $derived(!!target && !target.unconfirmed);
  let days = $derived([...new Set([7, 14, 30, 90, 365, target?.keep_days ?? 30])].sort((a, b) => a - b));
  let plain = $derived(/^http:/i.test(f.endpoint.trim()));
  let ready = $derived(!!f.endpoint.trim() && !plain && !!f.bucket.trim() && !!f.time && (!!target || (!!f.access.trim() && !!f.secret.trim())));
  let trouble = $derived(!!target && ["failing", "behind", "filling", "paused"].includes(target.state) && !!target.message);

  // The form is longer than the drawer, and this is at its end
  let connection = $state<HTMLElement>();
  $effect(() => { if (refused && !made) connection?.scrollIntoView({ block: "end" }); });

  async function send(what: () => Promise<void>) {
    if (sending) return;
    sending = true;
    refused = "";
    try {
      await what();
    } catch (e) {
      refused = e instanceof ApiError ? sentence(e.message) : "Couldn't do that: the server didn't answer.";
    }
    sending = false;
  }

  const save = () => send(async () => {
    const body: S3Request = {
      endpoint: f.endpoint, bucket: f.bucket, region: f.region, path: f.path, access_key: f.access, secret_key: f.secret,
      ca_cert: f.ca.trim() || "none", key: f.key, keep_days: f.keep, daily_at: utcTime(f.time),
    };
    const { new_key, ...all } = await api.databases.setS3(name, body);
    changed(all);
    [f.access, f.secret, f.key] = ["", "", ""];
    if (new_key) {
      made = new_key;
      return;
    }
    toast(used ? `S3 of ${name} is changed` : `Snapshots of ${name} go to S3`);
    onclose();
  });

  const confirmKey = () => send(async () => {
    changed(await api.databases.confirmS3(name, typed));
    toast(`Snapshots of ${name} go to S3, the first one now`);
    onclose();
  });

  async function remove() {
    const ok = await confirmAction({
      title: `Stop sending ${name} to S3?`,
      message: `What is in the bucket stays there, and only its encryption key opens it. From then on ${name} has only the copy on ${node}, which is lost with it.`,
      confirmLabel: "Stop sending", danger: true,
    });
    if (ok) await send(async () => {
      changed(await api.databases.removeS3(name));
      toast(`${name} doesn't send to S3 any more`);
      onclose();
    });
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(made!.key);
      toast("Copied the encryption key");
    } catch {
      toast("Couldn't copy: the browser didn't allow it", "error");
    }
  }
  function download() {
    const url = URL.createObjectURL(new Blob([made!.recovery], { type: "text/plain" }));
    const a = Object.assign(document.createElement("a"), { href: url, download: `${name}-s3-key.txt` });
    a.click();
    URL.revokeObjectURL(url);
  }
</script>

<Drawer {open} title={made ? "Save the encryption key" : "Snapshots in S3"} subtitle={name} {onclose}>
  {#if made}
    <form id="s3-key-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); confirmKey(); }} data-testid="s3-key">
      <Alert kind="warning"><strong>Save it now: it isn't shown again.</strong> The snapshots are encrypted with it. If Docktrine is lost and you don't have it, nobody can read them.</Alert>
      <div>
        <p class="label">Encryption key</p>
        <p class="rounded-md border bg-muted/40 px-3 py-2 font-mono text-[13px] break-all select-all" data-testid="s3-key-value">{made.key}</p>
        <div class="flex flex-wrap gap-2 mt-2.5">
          <Button size="sm" variant="outline" onclick={copy}><Copy /> Copy</Button>
          <Button size="sm" variant="outline" onclick={download}><Download /> Download</Button>
        </div>
        <p class="hint">The file also says where the snapshots are and how to restore them without Docktrine. Keep it where your passwords are, not on the server.</p>
      </div>
      <div>
        <label class="label" for="s3-typed">Paste it from where you saved it</label>
        <input id="s3-typed" class="input font-mono" autocomplete="off" spellcheck="false" bind:value={typed} />
        <p class="hint">Nothing is sent to S3 before that.</p>
      </div>
      {#if refused}<Alert>{refused}</Alert>{/if}
    </form>
  {:else}
    <form id="s3-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); save(); }}>
      {#if trouble}<Alert>{sentence(target?.message ?? "")}</Alert>{/if}
      <div>
        <label class="label" for="s3-endpoint">Address</label>
        <input id="s3-endpoint" class="input font-mono" placeholder="https://s3.example.com" autocomplete="off" spellcheck="false" aria-invalid={plain} bind:value={f.endpoint} />
        <p class="hint {plain ? 'text-destructive' : ''}">It has to be HTTPS. A private certificate will do.</p>
      </div>
      <div class="grid sm:grid-cols-2 gap-4">
        <div><label class="label" for="s3-bucket">Bucket</label><input id="s3-bucket" class="input font-mono" autocomplete="off" spellcheck="false" bind:value={f.bucket} /></div>
        <div><label class="label" for="s3-path">Folder</label><input id="s3-path" class="input font-mono" autocomplete="off" spellcheck="false" placeholder={name} bind:value={f.path} /></div>
        <div><label class="label" for="s3-access">Access key</label><input id="s3-access" class="input font-mono" autocomplete="off" spellcheck="false" placeholder={target ? "kept, type to change it" : ""} bind:value={f.access} /></div>
        <div><label class="label" for="s3-secret">Secret key</label><input id="s3-secret" class="input font-mono" type="password" autocomplete="new-password" placeholder={target ? "kept, type to change it" : ""} bind:value={f.secret} /></div>
        <div><label class="label" for="s3-region">Region</label><input id="s3-region" class="input font-mono" autocomplete="off" spellcheck="false" placeholder="us-east-1" bind:value={f.region} /></div>
      </div>
      <div class="grid sm:grid-cols-2 gap-4">
        <div>
          <label class="label" for="s3-keep">Keep for</label>
          <select id="s3-keep" class="input" bind:value={f.keep}>{#each days as d}<option value={d}>{d} {d === 1 ? "day" : "days"}</option>{/each}</select>
        </div>
        <div>
          <label class="label" for="s3-time">Every day at</label>
          <input id="s3-time" class="input" type="time" required bind:value={f.time} />
          <p class="hint">In your time.</p>
        </div>
      </div>
      {#if used && target && f.keep < target.keep_days}<Alert kind="warning">What is older than {f.keep} {f.keep === 1 ? "day" : "days"} is deleted from S3 after the next snapshot. It can't be restored then.</Alert>{/if}
      <details class="group" bind:open={more}>
        <summary class="cursor-pointer select-none text-sm text-muted-foreground hover:text-foreground inline-flex items-center gap-1 list-none">
          <ChevronRight class="size-4 transition-transform group-open:rotate-90" /> Private certificate{used ? "" : ", or snapshots from before"}
        </summary>
        <div class="space-y-4 mt-4">
          <div>
            <label class="label" for="s3-ca">Certificate of its authority</label>
            <textarea id="s3-ca" class="input font-mono text-[13px] h-28" spellcheck="false" placeholder="-----BEGIN CERTIFICATE-----" bind:value={f.ca}></textarea>
            <p class="hint">Only for storage whose certificate isn't from a public authority.</p>
          </div>
          {#if !used}
            <div>
              <label class="label" for="s3-key">Encryption key of snapshots that are there</label>
              <input id="s3-key" class="input font-mono" autocomplete="off" spellcheck="false" bind:value={f.key} />
              <p class="hint">If {name} sent to this folder before. Leave it empty for a new key.</p>
            </div>
          {/if}
        </div>
      </details>
      <div bind:this={connection}><Section title="Connection" level={3}>
        <Checks checks={refused
          ? [{ status: "failed", title: "It doesn't work, so nothing was saved", detail: refused }]
          : [{ status: "info", title: sending ? `Testing it from ${node}…` : `Tested from ${node} before it's saved`, detail: "Writes, reads and deletes a small file." }]} />
      </Section></div>
      {#if !used && !f.key.trim()}<Alert kind="warning"><strong>Next you get a key to save.</strong> The snapshots are encrypted with it before they leave {node}. If Docktrine is lost and you don't have it, nobody can read them.</Alert>{/if}
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      {#if target && !made}<Button variant="ghost" class="mr-auto text-destructive" disabled={sending} onclick={remove}>Remove S3</Button>{/if}
      <Button variant="outline" href={here}>{made ? "Later" : "Cancel"}</Button>
      {#if made}<Button type="submit" form="s3-key-form" disabled={sending || !typed.trim()}>I saved it</Button>
      {:else}<Button type="submit" form="s3-form" disabled={sending || !ready}>{sending ? "Testing…" : used || f.key.trim() ? "Test and save" : "Test and go on"}</Button>{/if}
    </div>
  {/snippet}
</Drawer>
