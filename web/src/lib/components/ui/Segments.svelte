<script lang="ts" generics="T extends string">
  // One choice out of a few, side by side. A radio group: one Tab stop,
  // and the arrow keys choose.
  import type { Globe } from "lucide-svelte";

  interface Props {
    options: { id: T; label: string; hint?: string; icon?: typeof Globe }[];
    value: T;
    label?: string;
    labelledby?: string;
    class?: string;
  }
  let { options, value = $bindable(), label, labelledby, class: className = "" }: Props = $props();

  let group: HTMLDivElement;

  function onkeydown(e: KeyboardEvent) {
    const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
    const at = options.findIndex((o) => o.id === value);
    const to = step ? (at + step + options.length) % options.length : e.key === "Home" ? 0 : e.key === "End" ? options.length - 1 : -1;
    if (to < 0) return;
    e.preventDefault();
    value = options[to].id;
    (group.children[to] as HTMLElement).focus();
  }
</script>

<div
  bind:this={group}
  class="flex rounded-md border border-input overflow-hidden h-9 text-[13px] {className}"
  role="radiogroup"
  tabindex="-1"
  aria-label={label}
  aria-labelledby={labelledby}
  {onkeydown}
>
  {#each options as o (o.id)}
    <button
      type="button"
      role="radio"
      aria-checked={value === o.id}
      tabindex={value === o.id ? 0 : -1}
      title={o.hint}
      class="flex-1 px-2 sm:px-3 border-r last:border-r-0 whitespace-nowrap inline-flex items-center justify-center gap-1.5 focus-visible:ring-inset focus-visible:ring-offset-0
        {value === o.id ? 'brass-fill font-semibold' : 'bg-card hover:bg-muted text-muted-foreground'}"
      onclick={() => (value = o.id)}
    >
      {#if o.icon}<o.icon class="w-3.5 h-3.5 hidden sm:block" />{/if}{o.label}
    </button>
  {/each}
</div>
