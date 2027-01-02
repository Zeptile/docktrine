<script lang="ts">
  // How much memory and CPU a container uses, of how much it may
  import type { ContainerUse } from "$lib/api";
  import { cpuCount, cpuShare, memoryShare, memorySize } from "$lib/resources";

  let { use }: { use: ContainerUse } = $props();

  let parts = $derived([
    { id: "memory", label: "Memory", used: use.memory_bytes === undefined ? "" : memorySize(use.memory_bytes), limit: use.memory_limit_bytes ? memorySize(use.memory_limit_bytes) : "", share: memoryShare(use) },
    { id: "cpu", label: "CPU", used: use.cpus === undefined ? "" : cpuCount(use.cpus), limit: use.cpu_limit ? cpuCount(use.cpu_limit) : "", share: cpuShare(use) },
  ]);
</script>

<dl class="grid grid-cols-2 gap-x-4 text-[12px] text-muted-foreground">
  {#each parts as p (p.id)}
    <div class="min-w-0" data-testid="use-{p.id}">
      <dt class="inline">{p.label}</dt>
      <dd class="inline">
        {#if p.used}<span class="text-foreground">{p.used}</span>{p.limit ? ` of ${p.limit}` : ", no limit"}{:else}{p.limit ? `at most ${p.limit}` : "no limit"}{/if}
      </dd>
      {#if p.share !== undefined}
        <div class="mt-1 h-1 rounded-full bg-muted overflow-hidden" aria-hidden="true">
          <div class="h-full rounded-full {p.share >= 0.9 ? 'bg-warning' : 'bg-brass'}" style="width: {Math.max(2, p.share * 100)}%"></div>
        </div>
      {/if}
    </div>
  {/each}
</dl>
