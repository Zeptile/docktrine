<script lang="ts" generics="T extends string">
  // A page's tabs. Each has its own address, so they are links; the names
  // alone, without icons, and a count where it helps.
  import { cn } from "$lib/utils/cn";

  interface Props {
    tabs: { id: T; label: string; href: string; count?: number | string }[];
    active: T | undefined;
    // What they are tabs of, for screen readers
    label: string;
    class?: string;
  }
  let { tabs, active, label, class: className }: Props = $props();

  // More than fit on a phone: bring the open one into view
  let nav = $state<HTMLElement>();
  $effect(() => {
    active;
    const open = nav?.querySelector<HTMLElement>("[aria-current]");
    if (nav && open) nav.scrollLeft = open.offsetLeft - nav.offsetLeft - (nav.clientWidth - open.offsetWidth) / 2;
  });
</script>

<nav bind:this={nav} class={cn("border-b flex gap-5 sm:gap-6 mb-6 overflow-x-auto [scrollbar-width:none]", className)} aria-label={label}>
  {#each tabs as t (t.id)}
    <a
      href={t.href}
      aria-current={active === t.id ? "page" : undefined}
      class="relative shrink-0 whitespace-nowrap py-2.5 text-sm font-medium focus-visible:ring-inset focus-visible:ring-offset-0 {active === t.id ? 'text-foreground' : 'text-muted-foreground hover:text-foreground'}"
    >
      {t.label}
      {#if t.count}<span class="ml-1 text-[12px] tabular-nums text-muted-foreground">{t.count}</span>{/if}
      {#if active === t.id}<span class="absolute inset-x-0 bottom-0 h-[3px] bg-brass"></span>{/if}
    </a>
  {/each}
</nav>
