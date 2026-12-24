<script lang="ts">
  // Over every page while an admin looks as someone else ($lib/viewas)
  import { stopViewAs, viewingLabel, type ViewingAs } from "$lib/viewas";
  import { Eye } from "lucide-svelte";

  let { view }: { view: ViewingAs } = $props();
  let label = $derived(viewingLabel(view));
</script>

<div class="sticky top-[var(--header)] z-20 brass-fill !rounded-none border-x-0 border-t-0" role="status" data-testid="viewing-as">
  <div class="max-w-7xl mx-auto px-4 sm:px-6 py-2 flex items-center gap-3 text-sm">
    <Eye class="w-[18px] h-[18px] shrink-0" aria-hidden="true" />
    <p class="min-w-0 flex-1 leading-snug">
      Viewing as <strong class="font-semibold break-words">{label.who}</strong>{label.note ? `, ${label.note}` : ""}.
      <span class="max-sm:hidden">You see what they see, and can't change anything.</span>
    </p>
    <!-- Dark on the brass in both themes -->
    <button class="shrink-0 h-8 px-3 rounded-md bg-iron text-iron-foreground font-medium text-[13px] hover:bg-iron/85" onclick={stopViewAs}>Stop viewing</button>
  </div>
</div>
