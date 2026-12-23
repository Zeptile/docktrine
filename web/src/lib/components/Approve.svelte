<script lang="ts">
  // A request made with one of your API keys that waits for your approval:
  // the CLI and MCP link here
  import { api, ApiError, type Approval } from "$lib/api";
  import { fields, visible } from "$lib/approvals";
  import { timeAgo } from "$lib/format";
  import { me } from "$lib/session";
  import Alert from "./ui/Alert.svelte";
  import Button from "./ui/Button.svelte";
  import Loading from "./ui/Loading.svelte";
  import { Check, X } from "lucide-svelte";

  let { id }: { id: string } = $props();

  let request = $state<Approval | null>(null);
  let error = $state<string | null>(null);
  let busy = $state(false);
  let now = $state(Date.now());

  let left = $derived(request ? Date.parse(request.expires_at) - now : 0);
  let status = $derived(request?.status === "waiting" && left <= 0 ? "expired" : request?.status);
  let sent = $derived(fields(request?.body));

  $effect(() => {
    const timer = setInterval(() => (now = Date.now()), 1000);
    return () => clearInterval(timer);
  });

  $effect(() => {
    if ($me?.via === "session") load(id);
  });

  async function load(which: string) {
    try {
      request = await api.approvals.get(which);
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't reach the Docktrine API";
    }
  }

  async function decide(approve: boolean) {
    busy = true;
    error = null;
    try {
      const answer = await (approve ? api.approvals.approve(id) : api.approvals.deny(id));
      if (request) request = { ...request, ...answer };
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't reach the Docktrine API";
      // It may have lapsed, or been decided elsewhere
      if (e instanceof ApiError && e.status === 409) await load(id);
    } finally {
      busy = false;
    }
  }

  const minutes = (ms: number) => (ms < 60_000 ? "in less than a minute" : `in ${Math.ceil(ms / 60_000)} minutes`);
</script>

<header class="mb-8">
  <h1 class="page-title">Approve a request</h1>
  <p class="text-muted-foreground mt-1.5">Sensitive actions made with your API keys wait for you.</p>
</header>

<div class="max-w-3xl space-y-6">
  {#if $me?.via === "key"}
    <Alert kind="warning">You're signed in with an API key, which can't approve anything. Sign out, and sign in with your password or a passkey.</Alert>
  {:else}
    {#if error}<Alert>{error}</Alert>{/if}
    {#if request}
      <section class="riveted px-6 py-5" data-testid="approval">
        <p class="text-sm text-muted-foreground break-words">
          The API key <strong class="font-medium text-foreground">{visible(request.key)}</strong> asked, from
          <span class="font-mono text-[13px]">{request.from}</span>, {timeAgo(request.created_at)}
        </p>
        <h2 class="text-xl font-semibold mt-2 break-words">{visible(request.title)}</h2>
        {#if request.reason}
          <p class="mt-2 text-sm break-words">Why it needs you: {visible(request.reason)}.</p>
        {/if}

        {#if status === "waiting"}
          <div class="mt-5 flex flex-wrap items-center gap-2">
            <Button disabled={busy} onclick={() => decide(true)}><Check /> Approve</Button>
            <Button variant="outline" disabled={busy} onclick={() => decide(false)}><X /> Deny</Button>
            <span class="text-sm text-muted-foreground">Lapses {minutes(left)}</span>
          </div>
          <p class="hint mt-3">Approve it only if you, or an assistant working for you, just asked for this. It covers this request, once.</p>
        {:else}
          <div class="mt-5" data-testid="outcome">
            {#if status === "approved"}
              <Alert kind="success">Approved. The CLI goes on by itself; tell an assistant to try again. It works once, until {new Date(request.expires_at).toLocaleTimeString()}.</Alert>
            {:else if status === "used"}
              <Alert kind="success">Approved, and the request went through.</Alert>
            {:else if status === "denied"}
              <Alert kind="warning">Denied: nothing was done. If you didn't expect this request, <a href="#/account" class="text-link hover:underline">revoke the key</a>.</Alert>
            {:else}
              <Alert kind="warning">This lapsed: nothing was done. Run the command again to ask again.</Alert>
            {/if}
          </div>
        {/if}
      </section>

      {#if sent.length || status === "waiting"}
        <section>
          <h2 class="text-lg font-semibold">What it sends</h2>
          <p class="font-mono text-[13px] text-muted-foreground mt-1 break-all">{request.method} {visible(request.path)}</p>
          {#if sent.length}
            <dl class="mt-3 border rounded-lg divide-y bg-card" data-testid="fields">
              {#each sent as f (f.name)}
                <div class="px-4 py-3 sm:grid sm:grid-cols-[10rem_1fr] sm:gap-4">
                  <dt class="font-mono text-[13px] text-muted-foreground break-all">{f.name}</dt>
                  <dd class="font-mono text-[13px] whitespace-pre-wrap break-all min-w-0">{f.value}</dd>
                </div>
              {/each}
            </dl>
          {/if}
        </section>
      {/if}
    {:else if !error}
      <Loading />
    {/if}
  {/if}
</div>
