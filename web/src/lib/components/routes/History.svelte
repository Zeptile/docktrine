<script lang="ts">
  // Every config loaded into the load balancer, newest first, a page at a
  // time (#/routes/history?page=2). The server keeps the last 100.
  import { onMount } from "svelte";
  import { api, ApiError, type LBConfigVersion, type LBStatus } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Loading from "../ui/Loading.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import { Undo2, ChevronLeft, ChevronRight } from "lucide-svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Table from "../ui/Table.svelte";
  import type { Column } from "../ui/table";

  let { status, manage, query, onchange }: { status: LBStatus | null; manage: boolean; query: string; onchange: () => void } = $props();

  const PAGE = 20;
  let history = $state<LBConfigVersion[] | null>(null);
  let error = $state<string | null>(null);
  let compare = $state<{ a: number; b: number; lines: { kind: " " | "+" | "-"; text: string }[] } | null>(null);
  let page = $derived(Math.max(1, Number(new URLSearchParams(query).get("page")) || 1));
  let pages = $derived(Math.max(1, Math.ceil((history?.length ?? 0) / PAGE)));
  let current = $derived(Math.min(page, pages));
  let rows = $derived((history ?? []).slice((current - 1) * PAGE, current * PAGE));
  const href = (n: number) => (n > 1 ? `#/routes/history?page=${n}` : "#/routes/history");

  async function load() {
    try {
      history = await api.lb.history(100);
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the history";
    }
  }
  onMount(load);

  async function revert(v: LBConfigVersion) {
    const ok = await confirmAction({
      title: `Revert to version ${v.id}?`,
      message: "The load balancer loads that config and stays on it: route changes wait until you resume.",
      confirmLabel: "Revert",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.lb.revert(v.id);
      toast(`Reverted to version ${v.id}`);
      await load();
      onchange();
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't revert", "error");
    }
  }

  // A line diff of two versions' configs, pretty-printed
  async function diff(a: number, b: number) {
    try {
      const [va, vb] = await Promise.all([api.lb.version(a), api.lb.version(b)]);
      const pretty = (v: LBConfigVersion) => JSON.stringify(JSON.parse(v.config_json || "{}"), null, 2).split("\n");
      compare = { a, b, lines: lineDiff(pretty(va), pretty(vb)) };
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't load the versions", "error");
    }
  }

  function lineDiff(x: string[], y: string[]) {
    const n = x.length, m = y.length;
    const lcs: number[][] = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0));
    for (let i = n - 1; i >= 0; i--)
      for (let j = m - 1; j >= 0; j--)
        lcs[i][j] = x[i] === y[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
    const out: { kind: " " | "+" | "-"; text: string }[] = [];
    let i = 0, j = 0;
    while (i < n || j < m) {
      if (i < n && j < m && x[i] === y[j]) out.push({ kind: " ", text: x[i++] }), j++;
      else if (j < m && (i >= n || lcs[i][j + 1] >= lcs[i + 1][j])) out.push({ kind: "+", text: y[j++] });
      else out.push({ kind: "-", text: x[i++] });
    }
    // Only the changes, with two lines around each
    return out.filter((_, k) => out.slice(Math.max(0, k - 2), k + 3).some((o) => o.kind !== " "));
  }

  let columns = $derived<Column[]>([
    { id: "version", label: "Version" },
    { id: "cause", label: "Cause" },
    { id: "result", label: "Result", card: "corner" },
    { id: "when", label: "When" },
    ...(manage ? [{ id: "actions", label: "Actions", quiet: true }] : []),
  ]);
</script>

<p class="text-sm text-muted-foreground mb-3">Every config loaded into the load balancer, the last 100 kept.{#if manage}{" "}Revert loads an older one and pauses route changes until you resume.{/if}</p>
{#if error}
  <Alert>{error}</Alert>
{:else if !history}
  <Loading />
{:else if history.length === 0}
  <Empty title="Nothing loaded yet">Each config the load balancer is given shows up here, with what caused it.</Empty>
{:else}
  <Table {columns} data-testid="history">
    {#each rows as v (v.id)}
      {@const i = history.indexOf(v)}
      <tr>
        <Cell col="version" class="font-mono">{v.id}{#if status?.pinned?.id === v.id} <span class="text-warning font-sans text-[12px]">(pinned)</span>{/if}</Cell>
        <Cell col="cause" class="font-mono break-words">{v.cause}</Cell>
        <Cell col="result">
          {#if v.accepted === true}<span class="text-success">accepted</span>
          {:else if v.accepted === false}<span class="text-destructive" title={v.error}>refused</span>
          {:else}<span class="text-muted-foreground" title={v.error}>no answer</span>{/if}
        </Cell>
        <Cell col="when" class="whitespace-nowrap" title={new Date(v.created_at).toLocaleString()}>{timeAgo(v.created_at)}</Cell>
        {#if manage}
          <Cell col="actions">
            <div class="row-actions">
              {#if history[i + 1]}
                <Button size="sm" variant="ghost" onclick={() => diff(history![i + 1].id, v.id)}>Changes</Button>
              {/if}
              {#if v.accepted && i > 0}
                <Button size="sm" variant="ghost" onclick={() => revert(v)}><Undo2 /> Revert</Button>
              {/if}
            </div>
          </Cell>
        {/if}
      </tr>
    {/each}
  </Table>
  <nav class="mt-3 flex items-center justify-between gap-3 text-sm text-muted-foreground" aria-label="Pages of history">
    <span>{(current - 1) * PAGE + 1}–{Math.min(current * PAGE, history.length)} of {history.length}</span>
    {#if pages > 1}
      <span class="flex items-center gap-1">
        {#if current > 1}<a href={href(current - 1)} class="h-8 px-2 inline-flex items-center rounded-md hover:bg-muted hover:text-foreground" aria-label="Newer"><ChevronLeft class="size-4" /></a>{/if}
        <span>Page {current} of {pages}</span>
        {#if current < pages}<a href={href(current + 1)} class="h-8 px-2 inline-flex items-center rounded-md hover:bg-muted hover:text-foreground" aria-label="Older"><ChevronRight class="size-4" /></a>{/if}
      </span>
    {/if}
  </nav>
{/if}

<Drawer open={!!compare} title={compare ? `Version ${compare.a} → ${compare.b}` : ""} subtitle="The lines that changed in the config" onclose={() => (compare = null)}>
  {#if compare}
    {#if compare.lines.length === 0}
      <Empty>The two configs are the same.</Empty>
    {:else}
      <pre class="text-[12px] leading-5 overflow-x-auto" data-testid="diff">{#each compare.lines as l}<span class="block {l.kind === '+' ? 'text-success bg-success/[0.07]' : l.kind === '-' ? 'text-destructive bg-destructive/[0.07]' : 'text-muted-foreground'}">{l.kind} {l.text}</span>{/each}</pre>
    {/if}
  {/if}
</Drawer>
