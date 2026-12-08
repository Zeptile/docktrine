<script lang="ts">
  let { class: className = "" }: { class?: string } = $props();

  // Eight bolts around the glass, every 45 degrees on a radius of 11.2
  const bolts = Array.from({ length: 8 }, (_, i) => {
    const a = (i * Math.PI) / 4;
    return { x: 16 + 11.2 * Math.sin(a), y: 16 - 11.2 * Math.cos(a) };
  });
</script>

<!-- A bolted porthole: a window into the engine room -->
<svg viewBox="0 0 32 32" class={className} fill="#c99b47" aria-hidden="true">
  <circle cx="16" cy="16" r="13.6" fill="none" stroke="#c99b47" stroke-width="1.8" />
  <circle cx="16" cy="16" r="8.4" fill="none" stroke="#c99b47" stroke-width="2.6" />
  {#each bolts as b}
    <circle cx={b.x} cy={b.y} r="1.15" />
  {/each}
  <path
    d="M12.2 15.2a4.2 4.2 0 0 1 3-3"
    fill="none"
    stroke="#c99b47"
    stroke-width="1.6"
    stroke-linecap="round"
  />
</svg>
