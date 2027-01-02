<script lang="ts">
  // Where one is in a tree of folders, each a link up to it
  let { items, label }: { items: { label: string; href: string }[]; label: string } = $props();
</script>

<nav aria-label={label} class="min-w-0 text-sm">
  <ol class="flex flex-wrap items-center gap-x-1.5 gap-y-1">
    {#each items as i, n (i.href)}
      <li class="flex min-w-0 items-center gap-x-1.5">
        {#if n}<span class="text-muted-foreground" aria-hidden="true">/</span>{/if}
        {#if n < items.length - 1}<a href={i.href} class="text-link hover:underline [overflow-wrap:anywhere]">{i.label}</a>{:else}<span class="font-medium [overflow-wrap:anywhere]" aria-current="location">{i.label}</span>{/if}
      </li>
    {/each}
  </ol>
</nav>
