<script lang="ts">
  // One container there's something to say about: deploy it again, put its
  // app in quarantine, or accept it when it isn't Docktrine's
  import { api, ApiError, type RunningContainer } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { appOf, capital, envHref, redeploySpec } from "$lib/security";
  import { can } from "$lib/session";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Empty from "../ui/Empty.svelte";
  import Fact from "../ui/Fact.svelte";
  import Facts from "../ui/Facts.svelte";
  import Section from "../ui/Section.svelte";

  // gone: the name of one the last look didn't find
  let { container: c, node, gone, close, onchange }: { container?: RunningContainer; node: string; gone: string; close: () => void; onchange: () => Promise<void> } = $props();
  let reason = $state("");
  let working = $state(false);
  let error = $state("");
  let name = $derived(c?.name);
  $effect(() => { name; reason = error = ""; });

  let at = $derived({ app: c?.app ?? "", env: c?.environment ?? "" });

  async function run(done: string, change: () => Promise<unknown>) {
    working = true;
    error = "";
    try {
      await change();
      close();
      toast(done);
      await onchange();
    } catch (e) {
      error = e instanceof ApiError ? capital(e.message) : "No answer. It may be done: look again";
    } finally {
      working = false;
    }
  }

  // What runs, as its page's Redeploy sends it
  async function againSpec(app: string, env: string) {
    const { environment, deployments } = await api.apps.get(app, env);
    const spec = deployments.find((d) => d.id === environment.current_deployment_id)?.spec;
    return spec && redeploySpec(spec, environment);
  }

  async function redeploy() {
    const { app, env } = at;
    working = true;
    error = "";
    try {
      const spec = await againSpec(app, env);
      if (!spec) throw new ApiError(409, `${app}/${env} has no version to deploy again`);
      const d = await api.deployments.create(spec);
      close();
      toast(`Deploying ${app}/${env} again: deployment #${d.id} started`);
      location.hash = envHref(app, env, "");
    } catch (e) {
      error = e instanceof ApiError ? capital(e.message) : "No answer. It may be deploying: look at the app";
    } finally {
      working = false;
    }
  }
</script>

<Drawer open={!!c || !!gone} title={c?.name ?? gone} subtitle="On {node}" onclose={close}>
  {#if c}
    <div class="space-y-6">
      <Facts bare>
        <Fact label="App"><p>{#if c.app}<a class="text-link hover:underline" href={envHref(at.app, at.env)}>{appOf(c)}</a>{:else}None of Docktrine's{/if}</p></Fact>
        <Fact label="Image"><p class="font-mono text-[13px] [overflow-wrap:anywhere]">{c.image}</p></Fact>
      </Facts>
      {#if c.more.length || c.reaches.length}
        <Section level={3} title={c.status === "looser" ? "What it wasn't given" : "How it reaches the node"}>
          <ul class="text-sm space-y-1 list-disc pl-5">{#each c.more.length ? c.more : c.reaches as x (x)}<li>{capital(x)}</li>{/each}</ul>
        </Section>
      {/if}
      {#if c.status === "looser"}
        <Section level={3} title="What to do">
          <div class="text-sm space-y-2">
            <p>If someone changed it by hand, deploy {appOf(c)} again: it comes back with what its deployment gives.</p>
            <p>If nobody did, whoever did had the node's Docker. Put it in quarantine and look into it before you deploy.</p>
          </div>
        </Section>
      {:else if c.status === "unknown"}
        <p class="text-sm text-muted-foreground">{c.note ? capital(c.note) : "What it was given isn't recorded, so it can't be compared."}</p>
      {:else if c.accepted}
        <Alert kind="success">Accepted by {c.accepted.by} {timeAgo(c.accepted.at)}: {c.accepted.reason}</Alert>
        <p class="text-sm text-muted-foreground">It's listed again when its image is another one, or when it reaches the node in a new way.</p>
      {:else}
        <Section level={3} title="Does it belong here?">
          {#snippet lead()}Whoever controls it can reach the node, and every app there. If it's yours and needs that, accept it. If not, find out who started it, and remove it.{/snippet}
          <form id="accept" onsubmit={(e) => { e.preventDefault(); const n = c!.name; run(`${n} is accepted`, () => api.servers.acceptContainer(node, n, reason.trim())); }}>
            <label class="label" for="accept-reason">Why it's fine</label>
            <input id="accept-reason" class="input" placeholder="What it's for" autocomplete="off" bind:value={reason} />
            <p class="hint">For this name and image, in any version, and only these ways to the node.</p>
          </form>
        </Section>
      {/if}
      {#if error}<Alert>{error}</Alert>{/if}
    </div>
  {:else if gone}
    <Empty>There's nothing to say about it any more: it stopped, or it has only what it was given.</Empty>
  {/if}
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Close</Button>
    {#if c?.status === "looser"}
      {#if $can("containers.control", { ...at, server: node })}<Button variant="outline" href={envHref(at.app, at.env, "security/quarantine")}>Quarantine</Button>{/if}
      {#if $can("apps.deploy", { ...at, server: node })}<Button disabled={working} onclick={redeploy}>{working ? "Deploying…" : "Deploy again"}</Button>{/if}
    {:else if c?.accepted}<Button variant="outline" disabled={working} onclick={() => { const n = c!.name; run(`${n} isn't accepted any more`, () => api.servers.unacceptContainer(node, n)); }}>Stop accepting</Button>
    {:else if c?.status === "foreign"}<Button type="submit" form="accept" disabled={working || !reason.trim()}>{working ? "Saving…" : "Accept"}</Button>{/if}
  {/snippet}
</Drawer>
