<script lang="ts">
  // The heartbeat: pings to a monitor elsewhere, which notices when this
  // server is gone.
  import { onMount } from "svelte";
  import { api, ApiError, type Heartbeat } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import { everyText, heartbeatError, heartbeatState, type HeartbeatState } from "./util";
  import { HeartPulse, Pencil, Power, Send } from "lucide-svelte";

  let data = $state<Heartbeat | null>(null);
  let error = $state<string | null>(null);
  let editing = $state(false);
  let url = $state("");
  let every = $state<number | null>(5);
  let tried = $state(false);
  let saveError = $state<string | null>(null);
  let busy = $state<"" | "save" | "ping" | "off">("");

  let problem = $derived(heartbeatError(url, every, !!data?.on));

  const message = (e: unknown, fallback: string) => (e instanceof ApiError ? e.message : fallback);

  async function load() {
    try {
      data = await api.heartbeat.get();
      error = null;
    } catch (e) {
      error = message(e, "Couldn't load the heartbeat");
    }
  }

  onMount(() => {
    load();
    const t = setInterval(() => !document.hidden && !busy && load(), 10_000);
    return () => clearInterval(t);
  });

  function edit() {
    url = "";
    every = data?.every_minutes ?? 5;
    tried = false;
    saveError = null;
    editing = true;
  }

  function tell(h: Heartbeat) {
    data = h;
    // A failure shows below, where it stays
    if (!h.last_error) toast(`${h.host} took the ping`);
  }

  async function save(e: SubmitEvent) {
    e.preventDefault();
    tried = true;
    if (problem) return;
    busy = "save";
    saveError = null;
    try {
      tell(await api.heartbeat.save({ url: url.trim() || undefined, every_minutes: every ?? undefined }));
      editing = false;
      url = "";
    } catch (e) {
      saveError = message(e, "Couldn't save the heartbeat");
    } finally {
      busy = "";
    }
  }

  async function ping() {
    busy = "ping";
    try {
      tell(await api.heartbeat.ping());
    } catch (e) {
      toast(message(e, "Couldn't ping"), "error");
    } finally {
      busy = "";
    }
  }

  async function off() {
    if (!(await confirmAction({ title: "Turn off the heartbeat?", message: "The pings stop and the URL is forgotten. The monitor will report this server as down, unless it's paused there.", confirmLabel: "Turn off" }))) return;
    busy = "off";
    try {
      await api.heartbeat.off();
      toast("The heartbeat is off");
    } catch (e) {
      toast(message(e, "Couldn't turn off the heartbeat"), "error");
    } finally {
      busy = "";
    }
    await load();
  }

  const look: Record<HeartbeatState, { light: string; label: string }> = {
    working: { light: "light-live", label: "Working" },
    new: { light: "light-off", label: "Not pinged yet" },
    retrying: { light: "light-deploying", label: "Retrying" },
    failing: { light: "light-failed", label: "Failing" },
    off: { light: "light-off", label: "Off" },
  };
</script>

<section class="mt-10" aria-labelledby="heartbeat-title" data-testid="heartbeat" data-state={data ? heartbeatState(data) : ""}>
  <h2 class="section-title" id="heartbeat-title">Heartbeat</h2>
  <p class="text-sm text-muted-foreground mt-1 mb-4 max-w-2xl">
    Docktrine can't tell you that its own server is down. It pings a monitor elsewhere instead, which tells you when the pings stop.
    <a href="#/docs/alerts/heartbeat" class="text-link hover:underline whitespace-nowrap">Setting one up</a>
  </p>
  {#if error}<Alert>{error}</Alert>{/if}
  {#if data}
    {@const s = heartbeatState(data)}
    <div class="riveted px-4 sm:px-6 py-4">
      {#if editing}
        <form class="space-y-5 max-w-xl" onsubmit={save} novalidate>
          <div>
            <label class="label" for="heartbeat-url">{data.on ? "New URL" : "URL"}</label>
            <input id="heartbeat-url" class="input font-mono" type="password" bind:value={url} placeholder={data.on ? "Leave empty to keep the saved one" : "https://monitor.example.com/ping/…"}
              autocomplete="new-password" autocapitalize="none" spellcheck="false" aria-describedby="heartbeat-url-hint" />
            <p class="hint" id="heartbeat-url-hint">What the monitor told you to ping. It's kept secret: only its server is shown later.</p>
          </div>
          <div>
            <label class="label" for="heartbeat-every">Minutes between pings</label>
            <input id="heartbeat-every" class="input !w-28" type="number" min="1" max="1440" bind:value={every} aria-describedby="heartbeat-every-hint" />
            <p class="hint" id="heartbeat-every-hint">Let the monitor wait a few minutes longer than this, so a restart raises no alarm.</p>
          </div>
          {#if tried && problem}<Alert>{problem}</Alert>{:else if saveError}<Alert>{saveError}</Alert>{/if}
          <div class="flex gap-2">
            <Button type="submit" disabled={!!busy}>{busy === "save" ? "Pinging…" : "Save and ping"}</Button>
            <Button variant="ghost" onclick={() => (editing = false)} disabled={!!busy}>Cancel</Button>
          </div>
        </form>
      {:else}
        <div class="flex flex-wrap items-center gap-x-4 gap-y-3">
          <span class="light {look[s].light}" aria-hidden="true"></span>
          <div class="min-w-0 grow basis-52">
            {#if data.on}
              <p class="font-medium break-all">{data.host?.replace(/^https?:\/\//, "")}</p>
              <p class="text-[13px] text-muted-foreground">
                <span class={s === "failing" ? "text-destructive font-medium" : ""}>{look[s].label}</span> · {everyText(data.every_minutes ?? 0)}{data.last_success ? ` · last got through ${timeAgo(data.last_success)}` : ""}
              </p>
              <div role="status">{#if data.last_error}<p class="text-[13px] text-destructive break-words">{data.last_error}</p>{/if}</div>
            {:else}
              <p class="font-medium">Off</p>
              <p class="text-[13px] text-muted-foreground">Nothing outside notices when this server is gone.</p>
            {/if}
          </div>
          <div class="flex flex-wrap gap-2">
            {#if data.on}
              <Button variant="outline" onclick={ping} disabled={!!busy}><Send /> {busy === "ping" ? "Pinging…" : "Ping now"}</Button>
              <Button variant="outline" onclick={edit} disabled={!!busy}><Pencil /> Change</Button>
              <Button variant="ghost" onclick={off} disabled={!!busy}><Power /> Turn off</Button>
            {:else}
              <Button variant="outline" onclick={edit}><HeartPulse /> Set up</Button>
            {/if}
          </div>
        </div>
      {/if}
    </div>
  {/if}
</section>
