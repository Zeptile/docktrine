<script lang="ts">
  import type { SecondStep } from "$lib/api";
  import CodeStep from "./CodeStep.svelte";
  import Enrol from "./Enrol.svelte";

  // What comes after a password that was right but isn't enough
  interface Props {
    step: SecondStep;
    username: string;
    onfinish: () => Promise<void>;
    // Back to the password, with why
    oncancel: (reason?: string) => void;
  }
  let { step, username, onfinish, oncancel }: Props = $props();
</script>

{#if step.second_factor}
  <CodeStep {step} {onfinish} {oncancel} />
{:else}
  <Enrol {username} {onfinish} {oncancel} />
{/if}
