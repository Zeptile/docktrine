<script lang="ts">
  // Tags, the running ones lit: what's in each, where it runs and what
  // scanning found. Long lists start short. showRepo names the
  // repositories too, for a search across them.
  import type { RegistryTag } from "$lib/api";
  import { bytes, timeAgo } from "$lib/format";
  import { can } from "$lib/session";
  import Button from "../ui/Button.svelte";
  import { Copy, Check, Trash2, Rocket, Layers } from "lucide-svelte";
  import { scanParts, scanTitle, type ScanPart } from "./util";
  import Cell from "../ui/Cell.svelte";
  import Table from "../ui/Table.svelte";
  import type { Column } from "../ui/table";

  interface Props {
    tags: RegistryTag[];
    showRepo?: boolean;
    // Whether images are scanned at all
    scanning: boolean;
    ondelete: (t: RegistryTag) => unknown;
  }
  let { tags, showRepo = false, scanning, ondelete }: Props = $props();

  const FIRST = 12;
  let all = $state(false);
  let running = $derived(tags.filter((t) => t.used_by.length).length);
  // Every running one, however many
  let limit = $derived(all ? tags.length : Math.max(FIRST, running));
  let shown = $derived(tags.slice(0, limit));
  let copied = $state<string | null>(null);

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      copied = text;
      setTimeout(() => copied === text && (copied = null), 2000);
    } catch {
      // Clipboard blocked
    }
  }

  const envHref = (env: string, tab = "") => {
    const [a, e] = env.split("/");
    return `#/apps/${encodeURIComponent(a)}/${encodeURIComponent(e)}${tab}`;
  };
  const tone: Record<ScanPart["tone"], string> = {
    bad: "text-destructive font-medium",
    warn: "text-warning",
    ok: "text-success",
    idle: "text-muted-foreground",
  };

  let columns = $derived<Column[]>([
    { id: "tag", label: "Tag" },
    { id: "running", label: "Running in" },
    ...(scanning ? [{ id: "scan", label: "Vulnerabilities" }] : []),
    { id: "size", label: "Size" },
    { id: "pushed", label: "Pushed" },
    { id: "actions", label: "Actions", quiet: true },
  ]);
</script>

{#snippet found(t: RegistryTag)}
  {#each scanParts(t.scan) as p, i}{#if i}<span class="text-muted-foreground">{", "}</span>{/if}<span class={tone[p.tone]}>{p.text}</span>{/each}
{/snippet}

<Table {columns} data-testid="tags">
  {#each shown as t (t.repo + ":" + t.tag)}
    <tr data-testid="tag" data-tag="{t.repo}:{t.tag}">
      <Cell col="tag">
        <span class="flex items-start gap-3">
          <span class="light {t.used_by.length ? 'light-live' : 'light-off'} !w-2 !h-2 mt-1.5" title={t.used_by.length ? "Running" : "Not running"}></span>
          <span class="min-w-0">
            <span class="font-mono font-semibold break-all min-w-28 block">{#if showRepo}<span class="font-normal text-muted-foreground">{t.repo}:</span>{/if}{t.tag}</span>
            <span class="block font-mono text-[12px] text-muted-foreground" title={t.digest}>{t.digest.slice(7, 19)}</span>
          </span>
        </span>
      </Cell>
      <Cell col="running">
        {#each t.used_by as env}
          <a href={envHref(env)} class="block text-link hover:underline whitespace-nowrap">{env}</a>
        {:else}<span class="text-muted-foreground">-</span>{/each}
      </Cell>
      {#if scanning}
        <Cell col="scan" class="whitespace-nowrap" title={scanTitle(t.scan)} data-testid="tag-scan">
          {#if t.used_by.length && t.scan?.scanned}
            <a href={envHref(t.used_by[0], "/vulnerabilities")} class="hover:underline" aria-label="Vulnerabilities of {t.repo}:{t.tag}">{@render found(t)}</a>
          {:else}{@render found(t)}{/if}
        </Cell>
      {/if}
      <Cell col="size" class="whitespace-nowrap">
        {bytes(t.size)}
        <span class="flex items-center gap-1 text-[12px] text-muted-foreground" title={t.index ? "Built for several platforms" : undefined}>
          {#if t.index}<Layers class="size-3 shrink-0" />{/if}{t.platforms.map((p) => p.replace(/^linux\//, "")).join(", ")}
        </span>
      </Cell>
      <Cell col="pushed" class="whitespace-nowrap" title={new Date(t.pushed_at).toLocaleString()}>
        {timeAgo(t.pushed_at)}
        <span class="block text-[12px] text-muted-foreground">{t.pushed_by || "-"}</span>
      </Cell>
      <Cell col="actions">
        <div class="row-actions">
          <Button size="icon" variant="ghost" class="h-8 w-8" title="Copy {t.image}" aria-label="Copy the name of {t.repo}:{t.tag}" onclick={() => copy(t.image)}>
            {#if copied === t.image}<Check class="text-success" />{:else}<Copy />{/if}
          </Button>
          {#if $can("apps.deploy")}
            <Button href="#/launch/image/{encodeURIComponent(t.image)}" size="icon" variant="ghost" class="h-8 w-8" title="Launch {t.image}" aria-label="Launch {t.repo}:{t.tag}"><Rocket /></Button>
          {/if}
          {#if $can("registry.delete", { app: t.repo.split("/")[0] })}
            <Button size="icon" variant="ghost" class="h-8 w-8 hover:text-destructive" title="Delete {t.repo}:{t.tag}" aria-label="Delete {t.repo}:{t.tag}" onclick={() => ondelete(t)}>
              <Trash2 />
            </Button>
          {/if}
        </div>
      </Cell>
    </tr>
  {/each}
</Table>
{#if tags.length > shown.length || all}
  <button class="mt-2.5 text-[13px] text-link hover:underline" onclick={() => (all = !all)} data-testid="more-tags">
    {all ? "Show fewer" : `Show ${tags.length - shown.length} older`}
  </button>
{/if}
