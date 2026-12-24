<script lang="ts" generics="T extends { node: string }">
  // What the node says of what a form asks for, checked again as it changes
  import { untrack } from "svelte";
  import { ApiError, type Check } from "$lib/api";
  import { LoaderCircle } from "lucide-svelte";
  import Checks from "../ui/Checks.svelte";

  interface Props {
    // Null until the form knows where it runs
    request: T | null;
    // Asks the API
    check: (request: T, signal: AbortSignal) => Promise<{ checks: Check[] }>;
    // Read by the form, to hold the launch on a failed check
    checks?: Check[];
    checking?: boolean;
    // Said in their place while there is no request
    idle?: Omit<Check, "id">;
  }

  let { request, check, checks = $bindable([]), checking = $bindable(false), idle }: Props = $props();

  let error = $state<string | null>(null);
  // The node the shown checks are for
  let checkedNode = $state("");

  // Re-check when what's sent changes, a moment after typing stops; an
  // answer to an older request is dropped
  let key = $derived(request ? JSON.stringify(request) : "");
  let controller: AbortController | undefined;
  let sentKey = "";

  $effect(() => {
    const k = key;
    // The request is rebuilt on every keystroke; only its content matters
    const body = untrack(() => request);
    if (!body) {
      controller?.abort();
      sentKey = "";
      checks = [];
      checking = false;
      return;
    }
    if (untrack(() => k === sentKey && !error)) return;
    sentKey = k;
    checking = true;
    const timer = setTimeout(() => run(body), 500);
    return () => clearTimeout(timer);
  });

  async function run(body: T) {
    controller?.abort();
    const mine = (controller = new AbortController());
    try {
      const res = await check(body, mine.signal);
      if (mine.signal.aborted) return;
      checks = res.checks;
      checkedNode = body.node;
      error = null;
    } catch (e) {
      if (mine.signal.aborted) return;
      checks = [];
      error = e instanceof ApiError ? e.message : "Couldn't run the checks";
    }
    checking = false;
  }
</script>

{#if request}
  <div class="mt-5 pt-5 border-t border-border">
    <h3 class="text-[13px] text-muted-foreground flex items-center gap-1.5">
      Checks on {checkedNode || request.node}
      {#if checking}<LoaderCircle class="w-3.5 h-3.5 animate-spin" aria-label="Checking" />{/if}
    </h3>
    {#if error}
      <p class="hint text-warning">{error}</p>
    {:else if !checks.length && checking}
      <p class="hint">Looking at {request.node}…</p>
    {:else}
      <div class="mt-2 transition-opacity {checking ? 'opacity-60' : ''}">
        <Checks checks={checks.map((c) => (c.status === "ok" ? { ...c, detail: undefined } : c))}>
          {#snippet more(c)}{#if c.id === "ingress"}<a href="#/nodes" class="text-link hover:underline underline-offset-2">Nodes</a>{/if}{/snippet}
        </Checks>
      </div>
    {/if}
  </div>
{:else if idle}
  <div class="mt-5 pt-5 border-t"><Checks checks={[idle]} /></div>
{/if}
