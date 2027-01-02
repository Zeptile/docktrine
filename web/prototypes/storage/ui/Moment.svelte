<script lang="ts">
  // A moment to go back to: the field, and a bar of what there is. Databases
  // have the same in RestoreRange, whose bars this takes over
  import { moment } from "$lib/databases";
  let { from, to, value = $bindable(), ok = $bindable(true), hint }: { from: string; to: string; value: string; ok?: boolean; hint: string } = $props();
  const id = $props.id();

  const ms = (iso: string) => new Date(iso).getTime();
  let at = $derived(ms(value));
  let wrong = $derived(Number.isNaN(at) ? "Pick a moment" : at < ms(from) ? `The copy starts ${moment(from)}` : at > ms(to) + 1000 ? `The newest version is from ${moment(to)}` : "");
  $effect(() => { ok = !wrong; });
  let x = $derived(Math.min(100, Math.max(0, (100 * (at - ms(from))) / Math.max(1, ms(to) - ms(from)))));
  const day = (t: number) => new Date(t).toLocaleDateString(undefined, { day: "numeric", month: "short" });
</script>

<div>
  <label class="label" for={id}>Moment, in your time</label>
  <input {id} class="input" type="datetime-local" step="1" bind:value aria-invalid={!!wrong} aria-describedby="{id}-hint" />
  <p class="hint {wrong ? 'text-destructive' : ''}" id="{id}-hint">{wrong ? `${wrong}.` : hint}</p>
  <div class="relative h-6 mt-4 rounded-sm bg-success/40" role="img" aria-label="Any moment from {moment(from)} to {moment(to)}">
    {#if !wrong}<span class="absolute -inset-y-1 w-[3px] -ml-px rounded-full bg-brass" style="left: min({x}%, calc(100% - 2px))"></span>{/if}
  </div>
  <div class="mt-1.5 flex justify-between text-[12px] text-muted-foreground tabular-nums"><span>{day(ms(from))}</span><span>{day((ms(from) + ms(to)) / 2)}</span><span>newest</span></div>
</div>
