<script lang="ts">
  import { api, ApiError, type TOTPSetup } from "$lib/api";
  import { me, loadMe } from "$lib/session";
  import { qrPath } from "$lib/qr";
  import { toast } from "$lib/toast";
  import { timeAgo } from "$lib/format";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { Check, Copy, Download, ShieldCheck } from "lucide-svelte";

  type Action = "on" | "move" | "renew" | "off";
  const actions: Record<Action, { title: string; button: string; note?: string }> = {
    on: { title: "Turn on authenticator codes", button: "Continue" },
    move: { title: "Move to another app", button: "Continue", note: "The app you use now keeps working until the new one is set up." },
    renew: { title: "Make new recovery codes", button: "Make new codes", note: "The ones you have stop working." },
    off: { title: "Turn off authenticator codes", button: "Turn off", note: "Your password will be enough to sign in. Admins get an alert if a channel is set up for it." },
  };

  let action = $state<Action | null>(null);
  let password = $state("");
  let code = $state("");
  let setup = $state<TOTPSetup | null>(null);
  let codes = $state<string[]>([]);
  let copied = $state(false);
  let error = $state<string | null>(null);
  let busy = $state(false);

  let factor = $derived($me?.second_factor);
  let qr = $derived(setup ? qrPath(setup.uri) : null);
  let secretShown = $derived(setup?.secret.replace(/(.{4})(?=.)/g, "$1 ") ?? "");

  function start(a: Action) {
    action = a;
    reset();
  }
  function reset() {
    password = code = "";
    error = null;
    setup = null;
  }
  function close() {
    action = null;
    reset();
  }

  async function run(fn: () => Promise<void>) {
    busy = true;
    error = null;
    try {
      await fn();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't reach the Docktrine API";
    } finally {
      busy = false;
    }
  }

  function confirmPerson(e: SubmitEvent) {
    e.preventDefault();
    run(async () => {
      if (action === "off") {
        await api.me.disableTOTP(password, code);
        close();
        toast("Authenticator codes are off. Your other sessions were signed out.");
      } else if (action === "renew") {
        codes = (await api.me.renewRecoveryCodes(password, code)).recovery_codes;
        close();
      } else {
        setup = await api.me.startTOTP(password, code);
        password = code = "";
        return;
      }
      await loadMe();
    });
  }

  function confirmSetup(e: SubmitEvent) {
    e.preventDefault();
    run(async () => {
      codes = (await api.me.confirmTOTP(code)).recovery_codes;
      close();
      await loadMe();
    });
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(codes.join("\n"));
      copied = true;
      setTimeout(() => (copied = false), 2000);
    } catch {
      // Clipboard blocked; the codes stay selectable
    }
  }

  function download() {
    const text = `Docktrine recovery codes for ${$me?.user?.username} at ${location.host}\nEach works once, instead of a code from the app.\n\n${codes.join("\n")}\n`;
    const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `docktrine-recovery-codes-${location.hostname}.txt`;
    a.click();
    URL.revokeObjectURL(url);
  }
</script>

<div class="space-y-4 max-w-lg min-w-0">
  {#if codes.length}
    <div class="space-y-3" data-testid="recovery-codes">
      <Alert kind="warning">
        Save these recovery codes now: they aren't shown again. Each signs you in once if you lose your phone.
      </Alert>
      <ul class="grid grid-cols-1 min-[420px]:grid-cols-2 gap-x-6 gap-y-1.5 rounded-md border bg-muted/40 px-4 py-3 font-mono text-[13px] select-all">
        {#each codes as c}<li>{c}</li>{/each}
      </ul>
      <div class="flex flex-wrap gap-2">
        <Button variant="outline" onclick={download}><Download /> Download</Button>
        <Button variant="outline" onclick={copy}>{#if copied}<Check /> Copied{:else}<Copy /> Copy{/if}</Button>
        <Button onclick={() => (codes = [])}>I've saved them</Button>
      </div>
    </div>
  {:else if setup && qr}
    <form class="space-y-4" onsubmit={confirmSetup}>
      <div>
        <p class="text-sm">Scan this with an authenticator app, such as the one your password manager has.</p>
        <svg
          class="mt-3 w-full max-w-[14rem] aspect-square rounded-md border"
          viewBox="0 0 {qr.size} {qr.size}"
          shape-rendering="crispEdges"
          role="img"
          aria-label="QR code for your authenticator app"
          data-testid="totp-qr"
        >
          <rect width={qr.size} height={qr.size} fill="#fff" />
          <path d={qr.path} fill="#000" />
        </svg>
        <p class="hint">Can't scan it? Type this key into the app:</p>
        <code class="block mt-1 text-[13px] break-words select-all" data-testid="totp-secret">{secretShown}</code>
      </div>
      <div>
        <label for="totp-code" class="label">The code the app shows</label>
        <!-- svelte-ignore a11y_autofocus -->
        <input id="totp-code" bind:value={code} required autofocus inputmode="numeric" autocomplete="one-time-code" placeholder="123456" class="input font-mono tracking-[0.3em] max-w-56" />
      </div>
      {#if error}<p class="text-sm text-destructive" role="alert">{error}</p>{/if}
      <div class="flex gap-2">
        <Button type="submit" disabled={busy}>{busy ? "Checking…" : action === "move" ? "Use this app" : "Turn on"}</Button>
        <Button variant="ghost" onclick={close}>Cancel</Button>
      </div>
    </form>
  {:else if action}
    <form class="space-y-4" onsubmit={confirmPerson}>
      <div>
        <h3 class="font-semibold">{actions[action].title}</h3>
        {#if actions[action].note}<p class="text-sm text-muted-foreground mt-1">{actions[action].note}</p>{/if}
      </div>
      <input type="text" autocomplete="username" value={$me?.user?.username} hidden />
      <div>
        <label for="factor-password" class="label">Your password</label>
        <!-- svelte-ignore a11y_autofocus -->
        <input id="factor-password" type="password" bind:value={password} required autofocus autocomplete="current-password" class="input" />
      </div>
      {#if factor?.enabled}
        <div>
          <label for="factor-code" class="label">Code from the app you use now</label>
          <input id="factor-code" bind:value={code} required autocomplete="one-time-code" autocapitalize="none" spellcheck="false" class="input font-mono" aria-describedby="factor-code-help" />
          <p id="factor-code-help" class="hint">Or a recovery code. If you just used a code, wait for the next one.</p>
        </div>
      {/if}
      {#if error}<p class="text-sm text-destructive" role="alert">{error}</p>{/if}
      <div class="flex gap-2">
        <Button type="submit" variant={action === "off" ? "destructive" : "default"} disabled={busy}>{actions[action].button}</Button>
        <Button variant="ghost" onclick={close}>Cancel</Button>
      </div>
    </form>
  {:else if factor?.enabled}
    <p class="text-sm flex items-start gap-2">
      <ShieldCheck class="w-4 h-4 mt-0.5 shrink-0 text-success" />
      <span>
        Authenticator codes are on{factor.since ? `, set up ${timeAgo(factor.since)}` : ""}.
        {factor.recovery_codes_left} of 10 recovery codes left.
      </span>
    </p>
    {#if factor.recovery_codes_left <= 3}
      <Alert kind="warning">
        {factor.recovery_codes_left ? "You're running out of recovery codes." : "You have no recovery codes left."} Make new ones, or losing your phone locks you out.
      </Alert>
    {/if}
    <div class="flex flex-wrap gap-2">
      <Button variant="outline" onclick={() => start("renew")}>New recovery codes</Button>
      <Button variant="outline" onclick={() => start("move")}>Move to another app</Button>
      <Button variant="ghost" class="hover:text-destructive" onclick={() => start("off")}>Turn off</Button>
    </div>
  {:else}
    <p class="text-sm text-muted-foreground">
      Off: your password is enough to sign in. With codes on, a stolen password isn't.
    </p>
    <Button variant="outline" onclick={() => start("on")}>Set up authenticator codes</Button>
  {/if}
</div>
