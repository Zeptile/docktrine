<script lang="ts">
  // How to push an image: with Docker alone, or with the CLI
  import { api, ApiError, type RegistryOverview } from "$lib/api";
  import { toast } from "$lib/toast";
  import { me } from "$lib/session";
  import Button from "../ui/Button.svelte";
  import Segments from "../ui/Segments.svelte";
  import { Copy, Check, KeyRound } from "lucide-svelte";

  let { overview, example }: { overview: RegistryOverview; example: string } = $props();

  let how = $state<"docker" | "cli">("docker");
  let newKey = $state<string | null>(null);
  let creatingKey = $state(false);
  let copied = $state<string | null>(null);
  let host = $derived(overview.host ?? "");
  let username = $derived($me?.user?.username ?? "docktrine");

  let steps = $derived(
    how === "docker"
      ? [
          {
            title: "Log Docker in",
            text: newKey
              ? `echo ${newKey} | docker login ${host} -u ${username} --password-stdin`
              : `docker login ${host} -u ${username}`,
          },
          { title: "Name your image after the registry", text: `docker tag ${example} ${host}/${example}:1.0` },
          { title: "Push it", text: `docker push ${host}/${example}:1.0` },
        ]
      : [
          { title: "Log Docker in with your CLI's key", text: "docktrine registry" },
          { title: "Push an image", text: `docker push ${host}/${example}:1.0` },
          { title: "Or build, push and deploy from docktrine.yaml in one go", text: "docktrine deploy prod" },
        ],
  );

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      copied = text;
      setTimeout(() => copied === text && (copied = null), 2000);
    } catch {
      // Clipboard blocked; the text stays selectable
    }
  }

  async function createKey() {
    creatingKey = true;
    try {
      const key = await api.keys.create(`docker ${new Date().toISOString().slice(0, 16).replace("T", " ")}`);
      newKey = key.key;
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't create a key", "error");
    } finally {
      creatingKey = false;
    }
  }
</script>

<div data-testid="push-guide">
  <Segments class="max-w-xs mb-6" label="Push with" bind:value={how} options={[{ id: "docker", label: "Docker" }, { id: "cli", label: "Docktrine CLI" }]} />

  <ol class="space-y-5">
    {#each steps as s, i (how + i)}
      <li>
        <p class="text-sm font-medium mb-1.5 flex items-center gap-2.5">
          <span class="nixie !text-[12px]" aria-hidden="true">{i + 1}</span>{s.title}
        </p>
        <div class="relative">
          <pre class="terminal rounded-md py-3 pl-3.5 pr-12 whitespace-pre-wrap break-all">{s.text}</pre>
          <button class="absolute top-1.5 right-1.5 h-7 w-7 grid place-items-center rounded text-iron-muted hover:text-iron-foreground hover:bg-white/10" onclick={() => copy(s.text)} aria-label="Copy: {s.title}">
            {#if copied === s.text}<Check class="size-3.5" />{:else}<Copy class="size-3.5" />{/if}
          </button>
        </div>
        {#if how === "docker" && i === 0}
          {#if newKey}
            <p class="hint">
              That's a new API key, shown only this once. Docker keeps it after logging in; revoke it under
              <a href="#/account" class="text-link hover:underline">Account</a> when you no longer need it.
            </p>
          {:else}
            <p class="hint">The password is an API key, not your Docktrine password.</p>
            {#if $me?.user}
              <Button size="sm" variant="outline" class="mt-2" onclick={createKey} disabled={creatingKey}>
                <KeyRound /> {creatingKey ? "Creating…" : "Create a key for Docker"}
              </Button>
            {/if}
          {/if}
        {/if}
      </li>
    {/each}
  </ol>

  <p class="text-[13px] text-muted-foreground mt-6 border-t pt-4">
    {#if how === "docker"}
      {#if overview.public_url_set}No <code>insecure-registries</code> needed: it's served over HTTPS at Docktrine's own address.
      {:else}Docker allows plain HTTP to <code>localhost</code>, so there's nothing else to set up here.{/if}
    {:else}
      <code>docktrine deploy</code> logs Docker in by itself the first time.
    {/if}
    Images named <span class="font-mono">{host}/&lt;app&gt;</span> or <span class="font-mono">{host}/&lt;app&gt;/&lt;anything&gt;</span>
    belong to that app: whoever can push to the app can push them.
  </p>
</div>
