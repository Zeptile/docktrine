<script lang="ts">
  // How much of its node a database gets: two fields of a form
  import { formatMB } from "$lib/launch";
  import Segments from "../ui/Segments.svelte";

  // sizes: the usual ones, in MB
  let { sizes, memory = $bindable(), cpus = $bindable() }: { sizes: number[]; memory: string; cpus: string } = $props();

  // And the one it has, also after another is chosen
  const had = { memory, cpus };
  const withValue = (list: string[], value: string) => (list.includes(value) ? list : [...list, value].sort((a, b) => Number(a) - Number(b)));
  let memories = $derived(withValue(sizes.filter((mb) => mb <= 8192).map(String), had.memory).map((id) => ({ id, label: formatMB(Number(id)) })));
  let cores = $derived([...withValue(["1", "2", "4"], had.cpus === "0" ? "1" : had.cpus).map((id) => ({ id, label: id })), { id: "0", label: "No limit" }]);
</script>

<div>
  <span class="label" id="memory">Memory</span>
  <Segments labelledby="memory" bind:value={memory} options={memories} />
  <p class="hint">PostgreSQL's own settings follow from it. The CLI takes any other size.</p>
</div>
<div>
  <span class="label" id="cpus">CPUs, at most</span>
  <Segments labelledby="cpus" bind:value={cpus} options={cores} />
</div>
