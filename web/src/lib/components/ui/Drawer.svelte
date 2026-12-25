<script lang="ts">
  import type { Snippet } from "svelte";
  import { X } from "lucide-svelte";

  interface Props {
    open: boolean;
    title: string;
    subtitle?: string;
    onclose: () => void;
    header?: Snippet;
    children: Snippet;
    // Its buttons at the bottom right, the main one last
    actions?: Snippet;
    // Something else down there
    footer?: Snippet;
  }

  let { open, title, subtitle, onclose, header, children, actions, footer }: Props = $props();
  let dialog: HTMLDialogElement;

  $effect(() => {
    if (open && !dialog.open) dialog.showModal();
    if (!open && dialog.open) dialog.close();
  });

  // The event comes a moment after closing: opened again by then, it's
  // stale. Gone with its page, there's nothing to close. Closed by the page
  // itself, onclose would take it back from where it went, such as another
  // drawer
  function closed() {
    if (open && dialog && !dialog.open) onclose();
  }
</script>

<!-- A panel from the right edge, over a dimmed page -->
<dialog
  bind:this={dialog}
  onclose={closed}
  onclick={(e) => e.target === dialog && onclose()}
  aria-label={title}
  class="drawer m-0 ml-auto h-dvh max-h-dvh w-[min(40rem,100vw)] max-w-none border-l bg-background text-foreground p-0 shadow-2xl
    backdrop:bg-[rgb(var(--terminal)/0.45)] backdrop:backdrop-blur-[1px]"
>
  {#if open}
    <div class="flex flex-col h-full">
      <div class="bg-iron text-iron-foreground px-6 pt-5 pb-4 shrink-0">
        <div class="flex items-start gap-3">
          <div class="min-w-0 flex-1">
            {#if header}{@render header()}{:else}
              <h2 class="font-slab text-xl font-bold [overflow-wrap:anywhere]">{title}</h2>
              {#if subtitle}<p class="text-sm text-iron-muted mt-0.5 [overflow-wrap:anywhere]">{subtitle}</p>{/if}
            {/if}
          </div>
          <button
            class="h-8 w-8 -mr-2 grid place-items-center rounded-md text-iron-muted hover:text-iron-foreground hover:bg-white/10"
            onclick={onclose}
            aria-label="Close"
          >
            <X class="w-4 h-4" />
          </button>
        </div>
      </div>
      <div class="brass-trim shrink-0" aria-hidden="true"></div>
      <div class="flex-1 overflow-y-auto px-6 py-6">
        {@render children()}
      </div>
      {#if actions}
        <div class="shrink-0 border-t bg-card px-6 py-3 flex flex-wrap justify-end gap-2">{@render actions()}</div>
      {:else if footer}
        <div class="shrink-0 border-t bg-card px-6 py-3">{@render footer()}</div>
      {/if}
    </div>
  {/if}
</dialog>

<style>
  .drawer[open] {
    animation: slide-in 160ms ease-out;
  }
  @keyframes slide-in {
    from {
      transform: translateX(2rem);
      opacity: 0;
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .drawer[open] {
      animation: none;
    }
  }
</style>
