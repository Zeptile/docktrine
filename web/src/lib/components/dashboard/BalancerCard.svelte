<script lang="ts">
  // The load balancer's state, each line linking to its place on Routes
  import type { DashboardLB } from "$lib/api";
  import { canEverywhere } from "$lib/session";
  import { dateOf } from "../routes/util";

  let { lb, at }: { lb: DashboardLB; at: string } = $props();

  // The other tabs of the Routes page need routes.manage
  let history = $derived($canEverywhere("routes.manage") ? "#/routes/history" : "#/routes");
  let certificates = $derived($canEverywhere("routes.manage") ? "#/routes/certificates" : "#/routes");

  type Row = { id: string; label: string; value: string; note?: string; level: "ok" | "warn" | "bad" | "none"; href: string };
  const modes: Record<string, { value: string; note?: string }> = {
    live: { value: "Live" },
    paused: { value: "Paused", note: "Route changes wait until you resume" },
    reverted: { value: "Reverted", note: "It runs an older config until you resume" },
    safe: { value: "Safe mode", note: "Only Docktrine's own routes are served" },
  };
  let held = $derived(lb.mode !== "live");

  let rows = $derived.by(() => {
    const out: Row[] = [];
    const m = modes[lb.mode] ?? { value: lb.mode };
    out.push({ id: "mode", label: "State", value: m.value, note: lb.error || m.note, level: lb.error ? "bad" : held ? "warn" : "ok", href: history });
    // Held, it runs what it was told to, which isn't what the routes say
    const synced = lb.in_sync && !held;
    out.push({
      id: "sync", label: "Config", level: synced ? "ok" : "warn", href: history,
      value: synced ? "What the routes say" : held ? "Held back" : "Not up to date",
    });
    const b = lb.backends;
    if (!b) out.push({ id: "backends", label: "Backends", value: "Unknown", note: "The load balancer can't be asked", level: "none", href: "#/routes" });
    else {
      const failing = b.checked - b.healthy;
      const rest = b.not_checked ? `${b.not_checked} ${b.checked ? "more " : ""}not checked` : "";
      out.push({
        id: "backends", label: "Backends", href: failing ? "#/routes?state=problems" : "#/routes",
        value: b.checked ? `${b.healthy} of ${b.checked} healthy` : b.not_checked ? "Not checked" : "None",
        note: b.checked ? rest : b.not_checked ? `${b.not_checked} with no health check` : undefined,
        level: !b.checked ? "none" : !failing ? "ok" : b.healthy ? "warn" : "bad",
      });
    }
    return out;
  });

  let cert = $derived(lb.next_certificate);
  let days = $derived(cert ? Math.floor((new Date(cert.expires_at).getTime() - new Date(at).getTime()) / 86_400_000) : 0);
  const left = (d: number) => (d < 0 ? "expired" : d === 0 ? "today" : d === 1 ? "in 1 day" : `in ${d} days`);
  const light = { ok: "light-live", warn: "light-deploying !animate-none", bad: "light-failed", none: "light-off" };
  const text = { ok: "", warn: "text-warning", bad: "text-destructive", none: "text-muted-foreground" };
</script>

{#snippet line(r: Row)}
  <a href={r.href} class="group block py-2.5" data-row={r.id}>
    <span class="flex items-baseline justify-between gap-3">
      <span class="inline-flex items-center gap-2.5 text-muted-foreground group-hover:text-foreground whitespace-nowrap">
        <span class="light {light[r.level]} !w-2 !h-2"></span>{r.label}
      </span>
      <span class="text-right font-medium group-hover:text-brass {text[r.level]}">{r.value}</span>
    </span>
    {#if r.note}<span class="block ml-[1.125rem] mt-0.5 text-[12px] text-muted-foreground break-words">{r.note}</span>{/if}
  </a>
{/snippet}

<section aria-labelledby="balancer" data-testid="balancer-card">
  <div class="flex items-baseline justify-between gap-4 mb-3">
    <h2 id="balancer" class="section-title">Load balancer</h2>
    <a href="#/routes" class="text-[13px] text-link hover:underline underline-offset-2">Routes</a>
  </div>
  <ul class="riveted px-4 sm:px-5 py-1 text-sm [&>li]:border-b [&>li:last-child]:border-0">
    {#each rows as r (r.id)}<li>{@render line(r)}</li>{/each}
    {#each (lb.short ?? []).slice(0, 4) as s (s.route_id)}
      <li>{@render line({ id: "short", label: "Replicas", value: `${s.serving} of ${s.wanted} serving`, note: `${s.app}/${s.environment}`, level: s.serving ? "warn" : "bad", href: `#/routes/${s.route_id}` })}</li>
    {/each}
    {#if (lb.short?.length ?? 0) > 4}
      <li>{@render line({ id: "short-more", label: "Replicas", value: `${lb.short!.length - 4} more routes short`, level: "warn", href: "#/routes?state=problems" })}</li>
    {/if}
    {#if lb.missing_certificates}
      <li>{@render line({ id: "cert-missing", label: "Certificates", value: `${lb.missing_certificates} missing`, level: "bad", href: certificates })}</li>
    {/if}
    {#if cert}
      <li>{@render line({ id: "cert", label: "Next to expire", value: left(days), note: `${cert.hostname}, ${dateOf(cert.expires_at)}`, level: days < 0 ? "bad" : cert.expiring ? "warn" : "ok", href: certificates })}</li>
    {:else if !lb.missing_certificates}
      <li>{@render line({ id: "cert", label: "Certificates", value: "None checked yet", level: "none", href: certificates })}</li>
    {/if}
  </ul>
</section>
