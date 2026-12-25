<script lang="ts">
  // Settings one fills in on the page: a section with its fields on a plate,
  // two beside each other where there's room, and its buttons at the end.
  // A field across both columns has sm:col-span-2.
  import type { HTMLAttributes } from "svelte/elements";
  import type { Snippet } from "svelte";
  import Alert from "./Alert.svelte";
  import Section from "./Section.svelte";

  interface Props extends Omit<HTMLAttributes<HTMLElement>, "title" | "onsubmit"> {
    title: string;
    lead?: Snippet;
    // Seen, not changed: the fields are off and the buttons gone
    readonly?: boolean;
    error?: string | null;
    onsubmit: () => unknown;
    // The buttons, the one that submits last
    actions: Snippet;
    children: Snippet;
  }
  let { title, lead, readonly = false, error, onsubmit, actions, children, ...props }: Props = $props();
</script>

<Section {title} {lead} {...props}>
  <form class="riveted px-4 sm:px-6 py-4" onsubmit={(e) => { e.preventDefault(); onsubmit(); }}>
    <fieldset disabled={readonly} class="grid gap-4 sm:grid-cols-2">
      {@render children()}
      {#if error}<div class="sm:col-span-2"><Alert>{error}</Alert></div>{/if}
      {#if !readonly}<div class="sm:col-span-2 flex flex-wrap justify-end gap-2">{@render actions()}</div>{/if}
    </fieldset>
  </form>
</Section>
