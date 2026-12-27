<script lang="ts">
  // Turns a firewall rule off on a route, everywhere or under a path
  // prefix (from an event or a suggestion: its rule and path), or back on. Like any route
  // change it's checked first (dry run), then applied.
  import { api, ApiError, type FirewallExclusion, type LBRoute, type RoutePlan, type WAFEvent } from "$lib/api";
  import { toast } from "$lib/toast";
  import Drawer from "../ui/Drawer.svelte";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { LoaderCircle } from "lucide-svelte";
  import { exclusionPath } from "./util";

  let { open, route, event, suggested, remove, onclose, onsaved }: {
    open: boolean;
    route: LBRoute;
    // Adding: the event it comes from
    event?: WAFEvent;
    // Or the suggestion, without a path if it's about the whole route
    suggested?: { rule: number; message: string; path: string };
    // Removing: the exclusion
    remove?: FirewallExclusion;
    onclose: () => void;
    onsaved: () => void;
  } = $props();

  let where = $state<"path" | "route">("path");
  let path = $state("");
  let plan = $state<RoutePlan | null>(null);
  let error = $state<string | null>(null);
  let saving = $state(false);

  $effect(() => {
    if (open) {
      path = suggested ? suggested.path : event ? exclusionPath(event.path) : "";
      where = suggested && !suggested.path ? "route" : "path";
      plan = null;
      error = null;
    }
  });

  let rule = $derived(remove?.rule ?? suggested?.rule ?? event?.rule_id ?? 0);
  let exclusion = $derived<FirewallExclusion>(remove ?? (where === "path" ? { rule, path: path.trim() } : { rule }));
  let problem = $derived(!remove && where === "path" && !/^\/[^\s"'\\]*$/.test(path.trim()) ? "The path starts with / and has no spaces or quotes" : "");

  async function submit() {
    saving = true;
    error = null;
    try {
      if (!plan) {
        plan = await api.routes.exclude(route.id, exclusion, !!remove, true);
      } else {
        const p = await api.routes.exclude(route.id, exclusion, !!remove, false);
        const what = remove ? `Rule ${rule} is back on for ${route.name}` : `Rule ${rule} is off for ${route.name}`;
        toast(p.loaded ? what : `${what}; the load balancer will load it when it can`);
        onsaved();
      }
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't change the firewall";
    } finally {
      saving = false;
    }
  }

  let scope = $derived(exclusion.path ? `under ${exclusion.path}` : "on the whole route");
</script>

<Drawer {open} title={remove ? `Turn rule ${rule} back on` : `Allow rule ${rule}`} subtitle={`On ${route.name}`} {onclose}>
  <form id="exclusion-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); submit(); }} oninput={() => (plan = null)} data-testid="exclusion-form">
    {#if event}
      <div class="text-sm">
        <p class="font-mono">{event.rule_id}</p>
        <p class="text-muted-foreground">{event.message}</p>
        <p class="font-mono text-[12px] text-muted-foreground break-all mt-1">{event.method} {event.host}{event.path}</p>
        {#if event.variable}<p class="font-mono text-[12px] text-muted-foreground break-all">{event.variable}{event.value ? `: ${event.value}` : ""}</p>{/if}
      </div>
    {/if}
    {#if suggested}<p class="text-sm">{suggested.message}</p>{/if}
    {#if remove}
      <p class="text-sm">The rule inspects this route's requests {scope} again, and may block them in block mode.</p>
    {:else}
      <fieldset class="space-y-2">
        <legend class="label">Turn the rule off</legend>
        <div>
          <label class="flex items-start gap-2 text-sm cursor-pointer">
            <input type="radio" name="ex-where" value="path" bind:group={where} class="mt-1 accent-[rgb(var(--brass))]" />
            <span>Under a path prefix</span>
          </label>
          <div class="pl-6">
            <input class="input font-mono mt-1" bind:value={path} aria-label="Path prefix" spellcheck="false" onfocus={() => (where = "path")} />
            <p class="text-[13px] text-muted-foreground mt-1">Requests whose path starts with this. {suggested ? "It covers the requests the suggestion is about: a shorter one turns the rule off for more." : "Shorten it to cover the requests like this one."}</p>
          </div>
        </div>
        <label class="flex items-start gap-2 text-sm cursor-pointer">
          <input type="radio" name="ex-where" value="route" bind:group={where} class="mt-1 accent-[rgb(var(--brass))]" />
          <span>On the whole route <span class="block text-[13px] text-muted-foreground">Every request to {route.name}: the rule no longer protects it.</span></span>
        </label>
      </fieldset>
    {/if}

    {#if problem}<Alert>{problem}</Alert>{/if}
    {#if error}<Alert>{error}</Alert>{/if}
    {#if plan}
      <Alert kind="success">
        <div data-testid="exclusion-plan">
          {#if plan.action === "none"}Nothing changes: the route already turns rule {rule} off {scope}.
          {:else}Route <strong>{route.name}</strong>: rule <strong>{rule}</strong> {remove ? "back on" : "off"} {scope}.
            <br />The load balancer's config changes; it's kept in its history, and can be rolled back.{/if}
          {#if plan.warning}<br />Note: {plan.warning}.{/if}
        </div>
      </Alert>
    {/if}
  </form>
  {#snippet actions()}
    <Button variant="outline" onclick={onclose}>Cancel</Button>
    <Button type="submit" form="exclusion-form" disabled={saving || !!problem || plan?.action === "none"}>
      {#if saving}<LoaderCircle class="animate-spin" />{/if}
      {plan ? "Apply" : "Check"}
    </Button>
  {/snippet}
</Drawer>
