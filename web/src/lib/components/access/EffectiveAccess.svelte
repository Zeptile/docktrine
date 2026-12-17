<script lang="ts">
  // What someone's grants add up to: each permission, where it counts and
  // which grant or team it comes from
  import type { Grant, PermissionInfo } from "$lib/api";
  import { effective, isPowerful, scopePhrase } from "$lib/access";
  import { Users } from "lucide-svelte";

  interface Props {
    grants: Grant[];
    catalog: PermissionInfo[];
  }
  let { grants, catalog }: Props = $props();

  let groups = $derived(effective(grants, catalog));
  // Held everywhere, with nothing left out
  let everything = $derived(
    catalog.length > 0 &&
      groups.flatMap((g) => g.held).filter((h) => h.sources.some((s) => s.scope.kind === "global")).flatMap((h) => h.permissions).length === catalog.length
  );
  let missing = $derived.by(() => {
    const held = new Set(groups.flatMap((g) => g.held.flatMap((h) => h.permissions.map((p) => p.id))));
    return catalog.filter((p) => !held.has(p.id));
  });
</script>

{#if !groups.length}
  <p class="text-sm text-muted-foreground">Nothing yet: they can sign in, but see nothing.</p>
{:else}
  {#if everything}
    <p class="text-sm mb-3"><strong class="font-semibold">Everything, everywhere</strong>, including who else has access.</p>
  {/if}
  <dl class="rounded-md border bg-card divide-y text-[13px]">
    {#each groups as group (group.name)}
      <div class="px-3.5 py-2.5 grid sm:grid-cols-[7.5rem_1fr] gap-x-4 gap-y-1">
        <dt class="text-[12px] font-semibold text-muted-foreground pt-px">{group.name}</dt>
        <dd class="space-y-2 min-w-0">
          {#each group.held as h}
            <div>
              <div>
                {#each h.permissions as p, i}<span class={isPowerful(p.id) ? "font-semibold" : ""} title={p.description}>{p.label}</span>{i < h.permissions.length - 1 ? ", " : ""}{/each}
              </div>
              <ul class="text-[12.5px] text-muted-foreground">
                {#each h.sources as s}
                  <li class="break-words">
                    <span class="text-foreground">{scopePhrase(s.scope)}</span>, from {s.role}{#if s.team}
                      {" "}through <Users class="w-3 h-3 inline align-[-1px]" aria-hidden="true" /> team {s.team}{/if}
                  </li>
                {/each}
              </ul>
            </div>
          {/each}
        </dd>
      </div>
    {/each}
  </dl>
  {#if missing.length}
    <p class="hint"><span class="font-medium text-foreground">Can't, anywhere:</span> {missing.map((p) => p.label).join(", ")}.</p>
  {/if}
{/if}
