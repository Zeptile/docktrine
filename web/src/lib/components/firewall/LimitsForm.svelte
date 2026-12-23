<script lang="ts">
  // Changes a route's rate limits, and nothing else of it. Checked first
  // (dry run), then applied, as its firewall is.
  import { api, ApiError, type LBRoute, type LBSettings, type RoutePlan } from "$lib/api";
  import { toast } from "$lib/toast";
  import Drawer from "../ui/Drawer.svelte";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { LoaderCircle } from "lucide-svelte";
  import RateLimitFields from "./RateLimitFields.svelte";
  import { MODE_TEXT, describeLimit, fromRows, toRows, type LimitRow } from "./limits";

  let { open, route, settings, onclose, onsaved }: {
    open: boolean;
    route?: LBRoute;
    settings: LBSettings;
    onclose: () => void;
    onsaved: () => void;
  } = $props();

  let rows = $state<LimitRow[]>([]);
  let plan = $state<RoutePlan | null>(null);
  let error = $state<string | null>(null);
  let saving = $state(false);

  $effect(() => {
    if (!open) return;
    rows = toRows(route?.options.rate_limits);
    plan = null;
    error = null;
  });

  async function submit() {
    if (!route) return;
    error = null;
    const limits = fromRows(rows);
    if (typeof limits === "string") {
      error = limits;
      return;
    }
    saving = true;
    try {
      const dry = !plan;
      const p = await api.routes.setRateLimits(route.id, limits, dry);
      if (dry) {
        plan = p;
      } else {
        toast(p.loaded ? `The rate limits of ${route.name} are changed` : `The rate limits of ${route.name} are saved; the load balancer will load them when it can`);
        onsaved();
      }
    } catch (e) {
      plan = null;
      error = e instanceof ApiError ? e.message : "Couldn't change the rate limits";
    } finally {
      saving = false;
    }
  }
</script>

<Drawer {open} title="Rate limits of {route?.name ?? ''}" subtitle="How many requests one visitor can make; they work with the firewall off too" {onclose}>
  <form id="limits-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); submit(); }} oninput={() => (plan = null)}>
    <RateLimitFields bind:rows onchange={() => (plan = null)} />
    <p class="text-[13px] text-muted-foreground" data-testid="limits-proxies">
      {#if settings.trusted_proxies?.length}Visitors who come through {settings.trusted_proxies.join(", ")} are told apart by X-Forwarded-For.
      {:else}Behind a CDN or another proxy, every visitor has its address: list it under Trusted proxies on the Firewall page first.{/if}
    </p>
    {#if error}<Alert>{error}</Alert>{/if}
    {#if plan}
      {@const limits = plan.route?.options.rate_limits ?? []}
      <Alert kind="success">
        <div data-testid="limits-plan">
          {#if plan.action === "none"}Nothing changes.
          {:else if !limits.length}Route <strong>{route?.name}</strong> will have no rate limits.
          {:else}Route <strong>{route?.name}</strong> will take from each visitor at most:
            <ul class="mt-1 list-disc pl-5">
              {#each limits as l}<li>{describeLimit(l)}, more is {l.mode === "off" ? "let through (off)" : MODE_TEXT[l.mode]}</li>{/each}
            </ul>{/if}
          {#if plan.warning}<br />Note: {plan.warning}.{/if}
        </div>
      </Alert>
    {/if}
  </form>
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={onclose}>Cancel</Button>
      <Button type="submit" form="limits-form" disabled={saving || plan?.action === "none"}>
        {#if saving}<LoaderCircle class="animate-spin" />{/if}
        {plan ? "Apply" : "Check"}
      </Button>
    </div>
  {/snippet}
</Drawer>
