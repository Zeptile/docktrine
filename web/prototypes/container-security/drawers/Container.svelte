<script lang="ts">
  // One container there's something to say about: deploy it again, put its
  // app in quarantine, or accept it when it isn't Docktrine's
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import { timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { envHref, type Runs } from "../data";
  import { capital } from "../security";

  let { container: c, node, may, close }: { container?: Runs; node: string; may: boolean; close: () => void } = $props();
  let reason = $state("");
  $effect(() => { c; reason = ""; });
</script>

<Drawer open={!!c} title={c?.name ?? ""} subtitle="On {node}" onclose={close}>
  {#if c}
    <div class="space-y-6">
      <Facts bare>
        <Fact label="App"><p>{#if c.app}<a class="text-link hover:underline" href={envHref(c.app)}>{c.app}</a>{:else}None of Docktrine's{/if}</p></Fact>
        <Fact label="Image"><p class="font-mono text-[13px] [overflow-wrap:anywhere]">{c.image}</p></Fact>
      </Facts>
      <Section level={3} title={c.status === "looser" ? "What it wasn't given" : "How it reaches the node"}>
        <ul class="text-sm space-y-1 list-disc pl-5">{#each c.more.length ? c.more : c.reaches as x (x)}<li>{capital(x)}</li>{/each}</ul>
      </Section>
      {#if c.status === "looser"}
        <Section level={3} title="What to do">
          <div class="text-sm space-y-2">
            <p>If someone changed it by hand, deploy {c.app} again: it comes back with what its deployment gives.</p>
            <p>If nobody did, whoever did had the node's Docker. Put it in quarantine and look into it before you deploy.</p>
          </div>
        </Section>
      {:else if c.accepted}
        <Alert kind="success">Accepted by {c.accepted.by} {timeAgo(c.accepted.at)}: {c.accepted.reason}</Alert>
        <p class="text-sm text-muted-foreground">It's listed again when its image is another one, or when it reaches the node in a new way.</p>
      {:else}
        <Section level={3} title="Does it belong here?">
          {#snippet lead()}Whoever controls it can reach the node, and every app there. If it's yours and needs that, accept it. If not, find out who started it, and remove it.{/snippet}
          {#if may}
            <label class="label" for="accept-reason">Why it's fine</label>
            <input id="accept-reason" class="input" placeholder="What it's for" bind:value={reason} />
            <p class="hint">For this name and image, in any version, and only these ways to the node.</p>
          {/if}
        </Section>
      {/if}
    </div>
  {/if}
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Close</Button>
    {#if c && may}
      {#if c.status === "looser"}
        <Button variant="outline" href={envHref(c.app!, "security/quarantine")}>Quarantine</Button>
        <Button onclick={() => { close(); toast(`${c!.app} is deployed again`); }}>Deploy again</Button>
      {:else if c.accepted}<Button variant="outline" onclick={() => { close(); toast(`${c!.name} isn't accepted any more`); }}>Stop accepting</Button>
      {:else}<Button disabled={!reason.trim()} onclick={() => { close(); toast(`${c!.name} is accepted`); }}>Accept</Button>{/if}
    {/if}
  {/snippet}
</Drawer>
