<script lang="ts">
  // The rows of a route's rate limits, for the route's form and LimitsForm.
  import Button from "../ui/Button.svelte";
  import { Plus, KeyRound, X } from "lucide-svelte";
  import { MAX_LIMITS, UNITS, newRow, signInRow, type LimitRow } from "./limits";

  let { rows = $bindable(), onchange }: {
    rows: LimitRow[];
    // Rows came or went (typing in one is the form's input event)
    onchange?: () => void;
  } = $props();

  function set(next: LimitRow[]) {
    rows = next;
    onchange?.();
  }
</script>

<div class="space-y-3" data-testid="limit-rows">
  {#each rows as row, i}
    <fieldset class="rounded-md border border-input px-3 pt-2 pb-3" data-testid="limit-row">
      <legend class="sr-only">Rate limit {i + 1}</legend>
      <div class="flex items-end gap-3">
        <div class="grow min-w-0">
          <label class="label" for="rl-path-{i}">Path</label>
          <input id="rl-path-{i}" class="input font-mono" bind:value={row.path} placeholder="Every path" spellcheck="false" autocapitalize="off" />
        </div>
        <div class="w-28 sm:w-36 shrink-0">
          <label class="label" for="rl-methods-{i}">Methods</label>
          <input id="rl-methods-{i}" class="input font-mono" bind:value={row.methods} placeholder="Every one" spellcheck="false" />
        </div>
        <Button type="button" size="icon" variant="ghost" onclick={() => set(rows.filter((_, j) => j !== i))} aria-label="Remove rate limit {i + 1}"><X /></Button>
      </div>
      <div class="grid grid-cols-[1fr_1.7fr] sm:grid-cols-[1fr_1.4fr_1.2fr] gap-3 mt-2">
        <div>
          <label class="label" for="rl-requests-{i}">Requests</label>
          <input id="rl-requests-{i}" class="input" inputmode="numeric" bind:value={row.requests} />
        </div>
        <div>
          <label class="label" for="rl-per-{i}">In</label>
          <div class="flex gap-1.5">
            <input id="rl-per-{i}" class="input w-14 shrink-0" inputmode="numeric" bind:value={row.per} />
            <select class="input min-w-0" bind:value={row.unit} aria-label="Unit of time">
              {#each UNITS as u}<option value={u.id}>{u.label}</option>{/each}
            </select>
          </div>
        </div>
        <div class="col-span-2 sm:col-span-1">
          <label class="label" for="rl-mode-{i}">Over it</label>
          <select id="rl-mode-{i}" class="input" bind:value={row.mode}>
            <option value="block">Block: 429</option>
            <option value="detect">Detect: only log</option>
            <option value="off">Off</option>
          </select>
        </div>
      </div>
    </fieldset>
  {/each}
  {#if rows.length < MAX_LIMITS}
    <div class="flex flex-wrap gap-2">
      <Button type="button" size="sm" variant="outline" onclick={() => set([...rows, signInRow()])}><KeyRound /> Limit a sign-in page</Button>
      <Button type="button" size="sm" variant="outline" onclick={() => set([...rows, newRow()])}><Plus /> Add a limit</Button>
    </div>
  {/if}
  <p class="text-[13px] text-muted-foreground">
    Counted per visitor: an IPv4 address or an IPv6 /64, so people in one office share theirs. A path is a prefix.
    {#if rows.some((r) => r.path === "/login")}Use the path the app's sign-in form sends to, if it isn't /login.{/if}
  </p>
</div>
