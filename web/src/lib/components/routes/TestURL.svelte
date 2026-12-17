<script lang="ts">
  // Which route a URL or a gateway port reaches, and why
  import { api, ApiError, type RouteTest, type PortTest } from "$lib/api";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import { LoaderCircle, Search } from "lucide-svelte";
  import { sourceLabel, to, daysLeft } from "./util";

  let testURL = $state("");
  let testing = $state(false);
  let tested = $state<RouteTest | null>(null);
  let testedPort = $state<PortTest | null>(null);
  let testConnect = $state(false);

  async function test() {
    const url = testURL.trim();
    if (!url) return;
    testing = true;
    try {
      if (/^(tcp|udp):\/\//i.test(url)) {
        tested = null;
        testedPort = await api.routes.testPort(url, "", testConnect && /^tcp:/i.test(url));
      } else {
        testedPort = null;
        tested = await api.routes.test(url);
      }
    } catch (e) {
      tested = null;
      testedPort = null;
      toast(e instanceof ApiError ? e.message : "Couldn't test the URL", "error");
    } finally {
      testing = false;
    }
  }
</script>

<form class="mb-6 flex flex-wrap gap-2 items-center" onsubmit={(e) => { e.preventDefault(); test(); }}>
  <label for="test-url" class="text-sm font-medium">Test a URL</label>
  <input id="test-url" bind:value={testURL} class="input h-9 font-mono flex-1 min-w-0 basis-64" placeholder="https://nas.example.com/photos, tcp://db.example.com:5432, udp://:27015" autocomplete="off" spellcheck="false" />
  {#if /^tcp:\/\//i.test(testURL.trim())}
    <label class="flex items-center gap-2 text-sm" title="Dial the backends from Docktrine and do the TLS handshake through the gateway"><input type="checkbox" bind:checked={testConnect} class="accent-[rgb(var(--brass))]" /> Connect</label>
  {/if}
  <Button variant="outline" type="submit" disabled={testing} class="h-9">
    {#if testing}<LoaderCircle class="animate-spin" />{:else}<Search />{/if} Test
  </Button>
  {#if tested}
    <p class="basis-full text-sm break-words" data-testid="test-result">
      {#if tested.route}
        <span class="font-mono">{tested.hostname}{tested.path}</span> → route <a href="#/routes/{tested.route.id}" class="font-semibold text-link hover:underline">{tested.route.name}</a>
        ({sourceLabel[tested.route.source]}) → <span class="font-mono">{to(tested.route)}</span>.
        <span class="text-muted-foreground">Because: {tested.why}.</span>
      {:else}
        <span class="font-mono">{tested.hostname}{tested.path}</span>: {tested.why}.
      {/if}
    </p>
  {/if}
  {#if testedPort}
    <p class="basis-full text-sm break-words" data-testid="test-result">
      <span class="font-mono">{testedPort.kind}/{testedPort.port}</span>{#if testedPort.sni}&nbsp;(SNI <span class="font-mono">{testedPort.sni}</span>){/if}{#if testedPort.route}
        → {#if !testedPort.matched}<span class="text-warning">not loaded:</span>{/if} route <a href="#/routes/{testedPort.route.id}" class="font-semibold text-link hover:underline">{testedPort.route.name}</a>
        ({sourceLabel[testedPort.route.source]}) → <span class="font-mono">{to(testedPort.route)}</span>.
        <span class="text-muted-foreground">Because: {testedPort.why}.</span>
      {:else}: {testedPort.why}.{/if}
      {#if testedPort.connect}
        {#each testedPort.connect.backends ?? [] as b}
          <span class="block" data-testid="connect-backend">Backend <span class="font-mono">{b.address}</span>: {#if b.ok}<span class="text-success">connected</span> in {b.ms} ms{:else}<span class="text-destructive">{b.error}</span>{/if}</span>
        {/each}
        {#if testedPort.connect.certificate}
          {@const c = testedPort.connect.certificate}
          <span class="block" data-testid="connect-tls">TLS on port {c.port} as <span class="font-mono">{c.hostname}</span>: {#if c.missing}<span class="text-destructive">{c.error}</span>{:else}{c.names?.join(", ")}, issued by {c.issuer}, {daysLeft(c)}d left{/if}</span>
        {/if}
        {#if testedPort.connect.note}<span class="block text-muted-foreground">{testedPort.connect.note}</span>{/if}
      {/if}
    </p>
  {/if}
</form>
