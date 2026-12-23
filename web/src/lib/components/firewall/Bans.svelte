<script lang="ts">
  // The Bans tab: who the gateway refuses for now, and when it does.
  import { onMount } from "svelte";
  import { api, ApiError, type BanList, type LBSettings } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { timeAgo, timeUntil } from "$lib/format";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Loading from "../ui/Loading.svelte";
  import { Ban as BanIcon, LoaderCircle, Pencil } from "lucide-svelte";
  import BansForm from "./BansForm.svelte";
  import { describeBans } from "./bans";
  import { writeQuery } from "./util";

  let { settings, manage, onchange }: { settings: LBSettings; manage: boolean; onchange: () => void } = $props();

  let list = $state<BanList | null>(null);
  let error = $state<string | null>(null);
  let search = $state("");
  let editing = $state(false);
  let adding = $state(false);
  let add = $state({ address: "", length: "24h", reason: "" });
  let addError = $state<string | null>(null);
  let busy = $state(false);

  const LENGTHS = [["1h", "1 hour"], ["24h", "1 day"], ["168h", "7 days"], ["720h", "30 days"], ["8760h", "1 year"]];

  // The latest question's answer only
  let asked = 0;
  async function load() {
    const n = ++asked;
    try {
      const l = await api.firewall.bans(search.trim());
      if (n !== asked) return;
      list = l;
      error = null;
    } catch (e) {
      if (n === asked) error = e instanceof ApiError ? e.message : "Couldn't load the bans";
    }
  }

  onMount(() => {
    load();
    const t = setInterval(() => !document.hidden && load(), 10_000);
    return () => clearInterval(t);
  });

  async function lift(address?: string) {
    if (!(await confirmAction({
      title: address ? `Lift the ban of ${address}?` : "Lift every ban?",
      message: "It's let in again at once, and its next ban is a first one again. To keep an address from being banned, add it to those never refused.",
      confirmLabel: address ? "Lift the ban" : "Lift them all",
    }))) return;
    try {
      const r = await api.firewall.liftBans(address);
      toast(r.pending ? "Lifted; the gateway doesn't answer, and gets it once it does" : r.lifted === 1 ? "The ban is lifted" : `${r.lifted} bans are lifted`);
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't lift the ban";
      return;
    }
    load();
  }

  async function submit() {
    busy = true;
    addError = null;
    try {
      const b = await api.firewall.addBan(add.address.trim(), add.length, add.reason.trim());
      toast(b.pending ? `${b.address} is refused once the gateway answers` : `${b.address} is banned`);
      adding = false;
      load();
    } catch (e) {
      addError = e instanceof ApiError ? e.message : "Couldn't ban the address";
    } finally {
      busy = false;
    }
  }
</script>

{#if !list}
  {#if error}<Alert>{error}</Alert>{:else}<Loading />{/if}
{:else}
  <section class="mb-6" aria-labelledby="bans-title">
    <div class="riveted px-4 sm:px-6 py-4 flex flex-wrap items-center gap-x-5 gap-y-3" data-testid="ban-settings">
      <div class="min-w-0 grow basis-64">
        <h2 class="text-sm font-semibold" id="bans-title">{list.settings.enabled ? "Bans are on" : "Bans are off"}</h2>
        <p class="text-[13px] text-muted-foreground mt-1">
          {#if list.settings.enabled}{describeBans(list.settings)}
            {#if list.settings.allow.length}Never refused: <span class="font-mono break-words">{list.settings.allow.join(", ")}</span>.{/if}
            {list.settings.own_hostnames ? "Docktrine's own hostnames refuse them too." : "Docktrine's own hostnames are left out."}
          {:else}Turned on, a visitor who keeps hitting rate limits or firewall blocks is refused everywhere for a while, longer each time.{/if}
        </p>
      </div>
      {#if manage}<Button size="sm" variant="outline" onclick={() => (editing = true)} aria-label="Change when visitors are banned"><Pencil /> {list.settings.enabled ? "Change" : "Set up"}</Button>{/if}
    </div>
    {#if list.unused}<div class="mt-3"><Alert>Nobody is banned: {list.unused}.</Alert></div>{/if}
  </section>

  {#if error}<div class="mb-4"><Alert>{error}</Alert></div>{/if}

  {#if list.settings.enabled || list.total || search}
    <section aria-label="Banned visitors">
      <div class="flex flex-wrap items-center gap-2 mb-3">
        <input class="input w-full sm:w-80" type="search" placeholder="Address, or the request ID they were shown" aria-label="Find a ban" bind:value={search} oninput={load} />
        {#if manage}
          <span class="grow"></span>
          {#if list.total > 1 && !search}<Button size="sm" variant="ghost" onclick={() => lift()}>Lift all</Button>{/if}
          {#if list.settings.enabled}<Button size="sm" variant="outline" onclick={() => { add = { address: "", length: "24h", reason: "" }; addError = null; adding = true; }}><BanIcon /> Ban an address</Button>{/if}
        {/if}
      </div>
      {#if !list.bans.length}
        <p class="text-sm text-muted-foreground" data-testid="no-bans">{search ? "No ban like that." : "Nobody is banned."}</p>
      {:else}
        {#if !list.settings.enabled}<p class="text-[13px] text-muted-foreground mb-3">Not enforced while bans are off.</p>{/if}
        <div class="riveted overflow-x-auto relative">
          <table class="w-full text-[13px]" data-testid="bans">
            <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
              <tr class="border-b">
                <th class="font-medium px-4 py-2.5">Address</th>
                <th class="font-medium px-3 py-2.5">Left</th>
                <th class="font-medium px-3 py-2.5">Why</th>
                <th class="font-medium px-3 py-2.5">Since</th>
                <th class="px-3 py-2.5"><span class="sr-only">Lift</span></th>
              </tr>
            </thead>
            <tbody>
              {#each list.bans as b (b.address)}
                <tr class="border-b last:border-0 hover:bg-muted/40" data-testid="ban" data-address={b.address}>
                  <td class="px-4 py-2.5 whitespace-nowrap">
                    <!-- An event has the whole address, which a /64 isn't -->
                    {#if b.manual || b.address.includes("/")}<span class="font-mono">{b.address}</span>
                    {:else}<a class="font-mono hover:text-link hover:underline" href="#/firewall/events?{writeQuery({ window: '24h', by: '', client: b.address })}">{b.address}</a>{/if}
                    <span class="block text-[12px] text-muted-foreground font-mono" title="The request ID they're shown">{b.request_id}</span>
                  </td>
                  <td class="px-3 py-2.5 whitespace-nowrap tabular-nums" title={new Date(b.until).toLocaleString()}>{timeUntil(b.until)}</td>
                  <td class="px-3 py-2.5 min-w-48">
                    {#if b.manual}{b.reason || "No reason given"}<span class="block text-[12px] text-muted-foreground">by {b.created_by || "someone"}</span>
                    {:else}{b.reason}<span class="block text-[12px] text-muted-foreground">{b.route_name ? `the last on ${b.route_name}, ` : ""}ban {b.count}</span>{/if}
                    {#if b.pending}<span class="block text-[12px] text-warning">The gateway doesn't have it yet</span>{/if}
                  </td>
                  <td class="px-3 py-2.5 whitespace-nowrap text-muted-foreground" title={new Date(b.since).toLocaleString()}>{timeAgo(b.since)}</td>
                  <td class="px-3 py-2.5 text-right">{#if manage}<Button size="sm" variant="ghost" onclick={() => lift(b.address)} aria-label="Lift the ban of {b.address}">Lift</Button>{/if}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
        {#if list.total > list.bans.length}<p class="text-[13px] text-muted-foreground mt-3">The latest {list.bans.length} of {list.total}.</p>{/if}
      {/if}
    </section>
  {/if}

  <BansForm open={editing} bans={list.settings} {settings} onclose={() => (editing = false)} onsaved={() => { editing = false; onchange(); load(); }} />
{/if}

<Drawer open={adding} title="Ban an address" subtitle="Refused on every hostname bans apply to" onclose={() => (adding = false)}>
  <form id="ban-form" class="space-y-4" onsubmit={(e) => { e.preventDefault(); submit(); }}>
    <div>
      <label class="label" for="ban-address">Address</label>
      <input id="ban-address" class="input font-mono" bind:value={add.address} required placeholder="203.0.113.9" spellcheck="false" autocomplete="off" />
      <p class="text-[13px] text-muted-foreground mt-1.5">An IPv6 address stands for its /64. People in one office or on one mobile network can share an address.</p>
    </div>
    <div>
      <label class="label" for="ban-length">For</label>
      <select id="ban-length" class="input" bind:value={add.length}>{#each LENGTHS as [v, label]}<option value={v}>{label}</option>{/each}</select>
    </div>
    <div>
      <label class="label" for="ban-reason">Why</label>
      <input id="ban-reason" class="input" bind:value={add.reason} maxlength="200" placeholder="Optional, for whoever reads the list" />
    </div>
    {#if addError}<Alert>{addError}</Alert>{/if}
  </form>
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={() => (adding = false)}>Cancel</Button>
      <Button type="submit" form="ban-form" disabled={busy || !add.address.trim()}>{#if busy}<LoaderCircle class="animate-spin" />{/if} Ban</Button>
    </div>
  {/snippet}
</Drawer>
