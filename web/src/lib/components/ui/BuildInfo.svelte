<script lang="ts" module>
  import { api } from "$lib/api";

  type Version = Awaited<ReturnType<typeof api.version>>;
  let cached: Promise<Version> | undefined;
</script>

<script lang="ts">
  import { REPO } from "$lib/docs";

  // The running server's version and the commit it was built from, small
  let { class: className = "" }: { class?: string } = $props();

  let v = $state<Version | null>(null);
  $effect(() => {
    cached ??= api.version();
    cached.then((r) => (v = r), () => (cached = undefined));
  });

  // A `git describe` version already ends in its commit (v0.2.3-4-gabc1234)
  let showCommit = $derived(!!v?.commit && !v.version.includes(v.commit));
  let date = $derived(
    v?.date ? new Date(v.date + "T12:00:00").toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" }) : "",
  );
</script>

{#if v}
  <p class="text-xs text-muted-foreground leading-relaxed {className}">
    Docktrine <span class="font-mono">{v.version === "dev" ? "development build" : v.version}</span>
    {#if showCommit}
      · <a class="font-mono hover:text-foreground hover:underline" href="{REPO}/commit/{v.commit}" target="_blank" rel="noopener" title="The commit this server was built from">{v.commit.slice(0, 7)}</a>
    {/if}
    {#if date}<span class="whitespace-nowrap">· {date}</span>{/if}
  </p>
{/if}
