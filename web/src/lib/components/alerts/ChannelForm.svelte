<script lang="ts">
  // Adding a channel, or changing one: its secrets are write-only, so
  // an edit leaves them empty to keep what's saved.
  import { untrack } from "svelte";
  import type { AlertChannel, AlertChannelInput, AlertChannelList } from "$lib/api";
  import Alert from "../ui/Alert.svelte";
  import Segments from "../ui/Segments.svelte";
  import { channelLabel, channelTarget, emptyForm, FORMATS, formError, keepsPassword, SECURITIES, SEND_TO, SEVERITIES, toInput } from "./util";

  interface Props {
    id: string;
    channel?: AlertChannel;
    kinds: AlertChannelList["kinds"];
    error: string | null;
    onsave: (input: AlertChannelInput) => void;
  }
  let { id, channel, kinds, error, onsave }: Props = $props();

  // One form per drawer opening; the channel doesn't change under it
  let form = $state(untrack(() => emptyForm(channel)));
  let tried = $state(false);
  let editing = $derived(!!channel);
  let problem = $derived(formError(form, channel));
  // None for email
  let format = $derived(FORMATS.find((f) => f.id === form.format));
  let security = $derived(SECURITIES.find((s) => s.id === form.security)!);
  let hasToken = $derived(!!channel?.secrets_set.includes("token"));

  function submit(e: SubmitEvent) {
    e.preventDefault();
    tried = true;
    if (!problem) onsave(toInput(form, editing));
  }
</script>

<form {id} class="space-y-6" onsubmit={submit} data-testid="channel-form" novalidate>
  {#if channel}
    <p class="text-sm text-muted-foreground">{channelLabel(channel)}, to <span class="font-mono text-foreground break-words">{channelTarget(channel)}</span></p>
  {:else}
    <div>
      <span class="label" id="channel-format">Send to</span>
      <Segments options={SEND_TO} bind:value={form.format} labelledby="channel-format" />
    </div>
  {/if}

  <div>
    <label class="label" for="channel-name">Name</label>
    <input id="channel-name" class="input" bind:value={form.name} placeholder="ops" maxlength="60" autocomplete="off" />
  </div>

  {#if form.format === "email"}
    <div>
      <label class="label" for="channel-to">To</label>
      <input id="channel-to" class="input" bind:value={form.to} placeholder="ops@example.com, dana@example.com" autocomplete="off" autocapitalize="none" spellcheck="false" aria-describedby="channel-to-hint" />
      <p class="hint" id="channel-to-hint">One address or more, separated by commas. Each sees the others.</p>
    </div>
    <div>
      <label class="label" for="channel-from">From</label>
      <input id="channel-from" class="input" bind:value={form.from} placeholder="docktrine@example.com" autocomplete="off" autocapitalize="none" spellcheck="false" aria-describedby="channel-from-hint" />
      <p class="hint" id="channel-from-hint">An address your mail server sends for.</p>
    </div>
    <div class="grid grid-cols-[minmax(0,1fr)_6rem] gap-3">
      <div>
        <label class="label" for="channel-host">Mail server</label>
        <input id="channel-host" class="input font-mono" bind:value={form.host} placeholder="smtp.example.com" autocomplete="off" autocapitalize="none" spellcheck="false" />
      </div>
      <div>
        <label class="label" for="channel-port">Port</label>
        <input id="channel-port" class="input font-mono" inputmode="numeric" bind:value={form.port} placeholder={security.port} autocomplete="off" />
      </div>
    </div>
    <div>
      <span class="label" id="channel-security">Encryption</span>
      <Segments options={SECURITIES.map(({ id, label }) => ({ id, label }))} bind:value={form.security} labelledby="channel-security" />
      <p class="hint">{security.hint}</p>
    </div>
    {#if form.security !== "none"}
      <div>
        <div class="grid sm:grid-cols-2 gap-x-3 gap-y-6">
          <div>
            <label class="label" for="channel-username">Username</label>
            <input id="channel-username" class="input" bind:value={form.username} placeholder="Empty for no sign-in" autocomplete="off" autocapitalize="none" spellcheck="false" />
          </div>
          <div>
            <label class="label" for="channel-password">Password</label>
            <input id="channel-password" class="input" type="password" bind:value={form.password} placeholder={keepsPassword(form, channel) ? "Empty keeps the saved one" : ""} autocomplete="new-password" />
          </div>
        </div>
        <p class="hint">Some services want an app password here instead of your own. It's never shown again.</p>
      </div>
    {/if}
  {:else if format}
    <div>
      <label class="label" for="channel-url">{editing ? "New URL" : "URL"}</label>
      <input id="channel-url" class="input font-mono" type="password" bind:value={form.url} placeholder={editing ? "Leave empty to keep the saved one" : format.url}
        autocomplete="new-password" autocapitalize="none" spellcheck="false" aria-describedby="channel-url-hint" />
      <p class="hint" id="channel-url-hint">{format.hint} It's kept secret: only its server is shown later.</p>
    </div>
  {/if}

  {#if form.format === "ntfy"}
    <div>
      <label class="label" for="channel-token">Access token <span class="font-normal text-muted-foreground">(for a protected topic)</span></label>
      <input id="channel-token" class="input font-mono" type="password" bind:value={form.token} placeholder={hasToken ? "Leave empty to keep the saved one" : "tk_…"} autocomplete="new-password" spellcheck="false" disabled={form.removeToken} />
      {#if hasToken}
        <label class="flex items-center gap-2 text-sm mt-2"><input type="checkbox" bind:checked={form.removeToken} /> Remove the saved token</label>
      {/if}
    </div>
  {/if}

  <div>
    <span class="label" id="channel-severity">Which alerts</span>
    <Segments options={SEVERITIES} bind:value={form.severity} labelledby="channel-severity" />
  </div>

  <fieldset>
    <legend class="sr-only">Kinds of alert</legend>
    <label class="flex items-center gap-2 text-sm"><input type="checkbox" bind:checked={form.all} /> Every kind, also ones added in later versions</label>
    {#if !form.all}
      <ul class="mt-3 border rounded-md bg-card divide-y" data-testid="channel-kinds">
        {#each kinds as k (k.kind)}
          <li>
            <label class="flex items-start gap-2.5 px-3 py-2 text-sm cursor-pointer hover:bg-muted/40">
              <input type="checkbox" class="mt-1" value={k.kind} bind:group={form.kinds} />
              <span class="min-w-0"><span class="font-mono text-[13px]">{k.kind}</span><span class="block text-[13px] text-muted-foreground">{k.description}</span></span>
            </label>
          </li>
        {/each}
      </ul>
    {/if}
  </fieldset>

  <!-- What the server said last may be about something since corrected -->
  {#if tried && problem}<Alert>{problem}</Alert>{:else if error}<Alert>{error}</Alert>{/if}
</form>
