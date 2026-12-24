<script lang="ts">
  // For what can't be undone: type the name first
  let { name, value = $bindable("") }: { name: string; value: string } = $props();
  const id = $props.id();
</script>

<div>
  <label class="label" for={id}>Type <span class="font-mono text-[13px]">{name}</span> to go on</label>
  <input {id} class="input font-mono" autocomplete="off" spellcheck="false" bind:value />
</div>
