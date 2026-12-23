<script lang="ts">
  // Where alerts are sent. Each channel opens in a drawer with its recent
  // messages, where it can be tested, changed, switched and removed.
  import { onMount } from "svelte";
  import { api, ApiError, type AlertChannel, type AlertChannelInput, type AlertChannelList, type AlertDelivery } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { timeAgo } from "$lib/format";
  import { canEverywhere } from "$lib/session";
  import { toast } from "$lib/toast";
  import Alert from "./ui/Alert.svelte";
  import Button from "./ui/Button.svelte";
  import Drawer from "./ui/Drawer.svelte";
  import Loading from "./ui/Loading.svelte";
  import ChannelForm from "./alerts/ChannelForm.svelte";
  import HeartbeatPanel from "./alerts/HeartbeatPanel.svelte";
  import { channelLabel, channelState, channelTarget, deliveryText, filterText, type ChannelState } from "./alerts/util";
  import { Check, ChevronRight, Copy, KeyRound, Pencil, Plus, Power, Send, Trash2 } from "lucide-svelte";

  let data = $state<AlertChannelList | null>(null);
  let error = $state<string | null>(null);
  // The drawer: adding, or a channel, read or being changed
  let adding = $state(false);
  let openId = $state<number | null>(null);
  let editing = $state(false);
  let formError = $state<string | null>(null);
  let busy = $state<"" | "save" | "test" | "other">("");
  let deliveries = $state<AlertDelivery[] | null>(null);
  let deliveriesError = $state<string | null>(null);
  // A signing key, until the drawer closes
  let newKey = $state<string | null>(null);
  let copied = $state(false);

  let selected = $derived(data?.channels.find((c) => c.id === openId));

  const message = (e: unknown, fallback: string) => (e instanceof ApiError ? e.message : fallback);

  async function load() {
    try {
      data = await api.alertChannels.list();
      error = null;
    } catch (e) {
      error = message(e, "Couldn't load the channels");
    }
  }

  async function loadDeliveries(id: number) {
    try {
      const list = await api.alertChannels.deliveries(id);
      if (openId !== id) return;
      deliveries = list;
      deliveriesError = null;
    } catch (e) {
      if (openId === id) deliveriesError = message(e, "Couldn't load its messages");
    }
  }

  onMount(() => {
    if (!$canEverywhere("alerts.manage")) return;
    load();
    // Messages go out by themselves while the page is open
    const t = setInterval(() => {
      if (document.hidden) return;
      load();
      if (openId !== null) loadDeliveries(openId);
    }, 10_000);
    return () => clearInterval(t);
  });

  function open(id: number) {
    openId = id;
    deliveries = null;
    deliveriesError = null;
    loadDeliveries(id);
  }

  function close() {
    adding = editing = copied = false;
    openId = newKey = formError = null;
  }

  async function save(input: AlertChannelInput) {
    busy = "save";
    formError = null;
    try {
      const c = openId === null ? await api.alertChannels.add(input) : await api.alertChannels.update(openId, input);
      newKey = c.new_secrets?.signing_key ?? newKey;
      toast(adding ? `Added ${c.name}` : `Changed ${c.name}`);
      await load();
      adding = editing = false;
      open(c.id);
    } catch (e) {
      formError = message(e, "Couldn't save the channel");
    } finally {
      busy = "";
    }
  }

  async function test(c: AlertChannel) {
    busy = "test";
    try {
      const d = await api.alertChannels.test(c.id);
      if (d.status === "sent" && d.last_error) toast(`${c.name} took the test message, but ${d.last_error}`, "error");
      else if (d.status === "sent") toast(`${c.name} took the test message`);
      else toast(`The test message didn't reach ${c.name}: ${d.last_error}`, "error");
    } catch (e) {
      toast(message(e, "Couldn't send the test message"), "error");
    } finally {
      busy = "";
    }
    await Promise.all([load(), loadDeliveries(c.id)]);
  }

  async function act(c: AlertChannel, what: "on" | "off" | "remove" | "key") {
    const ask = {
      on: null,
      off: { title: `Turn off ${c.name}?`, message: "It's told nothing while it's off, and what it hasn't been sent yet is dropped.", confirmLabel: "Turn off" },
      remove: { title: `Remove ${c.name}?`, message: "Its settings, its list of messages and what it hasn't been sent yet are deleted. To only stop it, turn it off.", confirmLabel: "Remove", danger: true },
      key: { title: "Make a new signing key?", message: "The old one stops at once: the receiver refuses messages until it has the new key. They're retried for a day.", confirmLabel: "Make a new key" },
    }[what];
    if (ask && !(await confirmAction(ask))) return;
    busy = "other";
    try {
      if (what === "remove") {
        await api.alertChannels.remove(c.id);
        close();
      } else if (what === "key") {
        newKey = (await api.alertChannels.update(c.id, { secrets: { signing_key: "" } })).new_secrets?.signing_key ?? null;
        copied = false;
      } else {
        await api.alertChannels.update(c.id, { enabled: what === "on" });
      }
      toast({ on: `${c.name} is on`, off: `${c.name} is off`, remove: `Removed ${c.name}`, key: `${c.name} has a new signing key` }[what]);
    } catch (e) {
      toast(message(e, `Couldn't change ${c.name}`), "error");
    } finally {
      busy = "";
    }
    await load();
    if (openId !== null) await loadDeliveries(openId);
  }

  async function copyKey() {
    if (!newKey) return;
    try {
      await navigator.clipboard.writeText(newKey);
      copied = true;
    } catch {
      // No clipboard over plain HTTP: the text is there to select
    }
  }

  const look: Record<ChannelState, { light: string; label: string }> = {
    working: { light: "light-live", label: "Working" },
    new: { light: "light-off", label: "Nothing sent yet" },
    retrying: { light: "light-deploying", label: "Retrying" },
    failing: { light: "light-failed", label: "Failing" },
    off: { light: "light-off", label: "Off" },
  };
  const deliveryLight = { sent: "light-live", pending: "light-deploying", failed: "light-failed", cancelled: "light-off" };
</script>

<header class="mb-8 flex flex-wrap items-end justify-between gap-4">
  <div>
    <h1 class="page-title">Alert channels</h1>
    <p class="text-muted-foreground mt-1.5 max-w-2xl">
      Where Docktrine sends an alert when it opens, gets worse or resolves.
      <a href="#/docs/alerts" class="text-link hover:underline whitespace-nowrap">How alerts are sent</a>
    </p>
  </div>
  {#if data?.channels.length}<Button onclick={() => (adding = true)}><Plus /> Add a channel</Button>{/if}
</header>

{#if !$canEverywhere("alerts.manage")}
  <p class="text-muted-foreground">You don't have access to manage alert channels.</p>
{:else}
  {#if error}<Alert class="mb-6">{error}</Alert>{/if}
  {#if !data}
    {#if !error}<Loading />{/if}
  {:else if !data.channels.length}
    <div class="riveted px-6 py-10 text-center" data-testid="channels-empty">
      <p class="font-slab text-lg font-semibold">Alerts only show on the dashboard</p>
      <p class="text-sm text-muted-foreground mt-1 mb-5 max-w-md mx-auto">Add a channel to hear about them in Discord, Slack, ntfy, your mailbox or your own webhook.</p>
      <Button onclick={() => (adding = true)}><Plus /> Add a channel</Button>
    </div>
  {:else}
    <ul class="riveted" data-testid="channels">
      {#each data.channels as c (c.id)}
        {@const s = channelState(c)}
        <li class="border-b last:border-0">
          <button class="group w-full text-left px-4 sm:px-6 py-3.5 flex items-center gap-x-4 hover:bg-muted/40 focus-visible:bg-muted/40" onclick={() => open(c.id)} data-testid="channel" data-state={s}>
            <span class="light {look[s].light}" aria-hidden="true"></span>
            <span class="min-w-0 grow">
              <span class="block font-medium truncate {c.enabled ? '' : 'text-muted-foreground'}">{c.name}</span>
              <span class="block text-[13px] text-muted-foreground truncate">{channelLabel(c)} · {channelTarget(c).replace(/^https?:\/\//, "")}</span>
              <span class="block sm:hidden text-[13px] mt-0.5 {s === 'failing' ? 'text-destructive' : 'text-muted-foreground'}">{look[s].label}</span>
            </span>
            <span class="hidden md:block w-56 shrink-0 text-[13px] text-muted-foreground truncate">{filterText(c)}</span>
            <span class="hidden sm:block w-40 shrink-0 text-[13px]">
              <span class="block {s === 'failing' ? 'text-destructive font-medium' : ''}">{look[s].label}</span>
              {#if c.last_delivery}<span class="block text-muted-foreground">{timeAgo(c.last_delivery.created_at)}</span>{/if}
            </span>
            <ChevronRight class="size-4 shrink-0 text-muted-foreground/60 group-hover:text-foreground" aria-hidden="true" />
          </button>
        </li>
      {/each}
    </ul>
  {/if}
  <HeartbeatPanel />
{/if}

<Drawer
  open={adding || !!selected}
  title={adding ? "Add a channel" : (selected?.name ?? "")}
  subtitle={adding ? "Alerts already open aren't sent to it" : selected ? `${channelLabel(selected)} · ${channelTarget(selected)}` : ""}
  onclose={close}
  footer={actions}
>
  {#if adding || editing}
    <ChannelForm id="channel-form" channel={adding ? undefined : selected} kinds={data?.kinds ?? []} error={formError} onsave={save} />
  {:else if selected}
    {@const c = selected}
    {@const s = channelState(c)}
    <div class="space-y-6" data-testid="channel-detail">
      {#if newKey}
        <section data-testid="signing-key">
          <Alert kind="warning">This is the only time the signing key is shown. Give it to the receiver, then send a test message.</Alert>
          <div class="mt-3 flex items-start gap-2">
            <code class="grow min-w-0 rounded-md border bg-muted/40 p-2.5 font-mono text-[12px] break-all select-all">{newKey}</code>
            <Button variant="outline" onclick={copyKey}>{#if copied}<Check /> Copied{:else}<Copy /> Copy{/if}</Button>
          </div>
          <p class="hint"><a href="#/docs/alerts/checking-the-signature" class="text-link hover:underline">Checking the signature</a></p>
        </section>
      {/if}

      <dl class="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm">
        <dt class="text-muted-foreground">Status</dt>
        <dd class="flex items-center gap-2.5"><span class="light {look[s].light}" aria-hidden="true"></span><span class={s === "failing" ? "text-destructive font-medium" : ""}>{look[s].label}</span></dd>
        <dt class="text-muted-foreground">Told about</dt>
        <dd>{#if c.kinds.length}{c.min_severity === "info" ? "Only" : `${filterText({ ...c, kinds: [] })}, of`} <span class="font-mono text-[13px]">{c.kinds.join(", ")}</span>{:else}{filterText(c)}{/if}</dd>
        {#if c.type === "email"}
          <dt class="text-muted-foreground">Mail server</dt>
          <dd class="break-words min-w-0"><span class="font-mono text-[13px]">{c.settings.host}:{c.settings.port}</span>, {c.settings.security === "none" ? "not encrypted" : "encrypted"}</dd>
          <dt class="text-muted-foreground">From</dt>
          <dd class="break-words min-w-0">{c.settings.from}</dd>
        {/if}
      </dl>

      <div class="flex flex-wrap gap-2">
        <Button onclick={() => test(c)} disabled={!!busy}><Send /> {busy === "test" ? "Sending…" : "Send a test"}</Button>
        <Button variant="outline" onclick={() => (editing = true)} disabled={!!busy}><Pencil /> Change</Button>
        {#if c.settings.format === "json"}<Button variant="outline" onclick={() => act(c, "key")} disabled={!!busy}><KeyRound /> New signing key</Button>{/if}
      </div>

      <section aria-labelledby="channel-messages">
        <h3 class="label" id="channel-messages">Recent messages</h3>
        {#if deliveriesError}
          <Alert>{deliveriesError}</Alert>
        {:else if !deliveries}
          <Loading />
        {:else if !deliveries.length}
          <p class="text-sm text-muted-foreground">Nothing sent yet.</p>
        {:else}
          <ul class="border rounded-md bg-card divide-y" data-testid="deliveries">
            {#each deliveries as d (d.id)}
              <li class="flex items-start gap-3 px-3 py-2.5 text-sm" data-status={d.status}>
                <span class="light {deliveryLight[d.status]} mt-[5px]" aria-hidden="true"></span>
                <div class="min-w-0 grow">
                  <p class="break-words">{d.title}</p>
                  <p class="text-[13px] text-muted-foreground">
                    {deliveryText(d)}
                  </p>
                  {#if d.last_error}<p class="text-[13px] text-destructive break-words">{d.last_error}</p>{/if}
                </div>
                <span class="text-[13px] text-muted-foreground whitespace-nowrap" title={new Date(d.created_at).toLocaleString()}>{timeAgo(d.created_at)}</span>
              </li>
            {/each}
          </ul>
        {/if}
      </section>
    </div>
  {/if}
</Drawer>

{#snippet actions()}
  {#if adding || editing}
    <div class="flex justify-end gap-2">
      <Button variant="ghost" onclick={() => { formError = null; if (adding) close(); else editing = false; }}>Cancel</Button>
      <Button type="submit" form="channel-form" disabled={!!busy}>{busy === "save" ? "Saving…" : adding ? "Add channel" : "Save"}</Button>
    </div>
  {:else if selected}
    {@const c = selected}
    <div class="flex justify-between gap-2">
      <Button variant="ghost" class="text-destructive hover:text-destructive" disabled={!!busy} onclick={() => act(c, "remove")}><Trash2 /> Remove</Button>
      <Button variant="outline" disabled={!!busy} onclick={() => act(c, c.enabled ? "off" : "on")}><Power /> {c.enabled ? "Turn off" : "Turn on"}</Button>
    </div>
  {/if}
{/snippet}
