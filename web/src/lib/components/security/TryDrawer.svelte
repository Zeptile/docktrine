<script lang="ts">
  // Trying a stricter profile: what to try, what the check found (a dry
  // run), then the try. A change to the form asks for a new check.
  import { tick } from "svelte";
  import { api, ApiError, type ProfileName, type SecurityProfile, type SecurityView, type TryPlan } from "$lib/api";
  import { capital, leavesSandbox, planLines, sameProfile, tidy, tryAgain } from "$lib/security";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Checks from "../ui/Checks.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Loading from "../ui/Loading.svelte";
  import Section from "../ui/Section.svelte";
  import Steps from "../ui/Steps.svelte";
  import ProfileForm from "./ProfileForm.svelte";

  interface Props {
    app: string;
    env: string;
    view: SecurityView;
    services?: string[];
    open: boolean;
    // Starts with what the last try lacked
    again: boolean;
    close: () => void;
    onchange: () => Promise<void>;
  }
  let { app, env, view, services, open, again, close, onchange }: Props = $props();

  // What it runs with: the API goes by that, not by what a deploy gets
  let from = $derived<SecurityProfile>(view.running ?? view.security ?? { profile: "docker" });
  let value = $state.raw<SecurityProfile>({ profile: "strict" });
  let minutes = $state("3");
  let anyway = $state(false);
  let working = $state<"" | "checking" | "starting">("");
  let error = $state("");
  // What the check found, and the settings that was for
  let plan = $state.raw<TryPlan | null>(null);
  let checked = $state("");
  let result = $state<HTMLElement>();

  // Filled in as it opens: the page around it looks again every few seconds
  let was = false;
  $effect(() => {
    if (open && !was) {
      value = (again && view.trial && tryAgain(view.trial)) || { ...from, profile: from.profile === "docker" ? "default" : "strict" };
      plan = null;
      checked = error = "";
      anyway = false;
    }
    was = open;
  });

  let sent = $derived(tidy(value));
  let now = $derived(JSON.stringify(sent));
  let done = $derived(!!plan && checked === now);
  let blocked = $derived(!!plan?.blocked.length);
  let volumes = $derived(!!plan?.volumes.length);
  let same = $derived(sameProfile(sent, tidy(from)));
  let leaves = $derived(leavesSandbox(from, sent));
  // As strict or stricter: the API refuses the rest, which are for Configure
  let profiles = $derived<ProfileName[]>(from.profile === "strict" ? ["strict"] : ["default", "strict"]);

  async function check() {
    const body = sent, key = now;
    working = "checking";
    error = "";
    try {
      const r = await api.apps.trySecurity(app, env, { security: body, minutes: Number(minutes), dry_run: true });
      if (!open) return;
      plan = r.plan;
      checked = key;
      anyway = false;
    } catch (e) {
      error = e instanceof ApiError ? capital(e.message) : "Couldn't check it";
    } finally {
      working = "";
    }
    await tick();
    result?.scrollIntoView({ block: "end" });
  }

  async function start() {
    working = "starting";
    error = "";
    try {
      await api.apps.trySecurity(app, env, { security: sent, minutes: Number(minutes), anyway: anyway || undefined });
      toast(`Trying ${sent.profile} on ${app}/${env}`);
      close();
      await onchange();
    } catch (e) {
      error = e instanceof ApiError ? capital(e.message) : "Couldn't start it";
      await tick();
      result?.scrollIntoView({ block: "end" });
    } finally {
      working = "";
    }
  }
</script>

<Drawer {open} title={from.profile === "strict" ? "Try other settings" : "Try a stricter profile"} subtitle="{app}/{env}, now {from.profile}" onclose={close}>
  <div class="space-y-6">
    <ProfileForm bind:value {services} {profiles} was={from} />
    <div>
      <label class="label" for="try-minutes">Watch it for</label>
      <select id="try-minutes" class="input" bind:value={minutes}><option value="3">3 minutes</option><option value="10">10 minutes</option><option value="30">30 minutes</option></select>
    </div>
    <Section level={3} title="What happens">
      <Steps steps={[
        { text: `The version that runs is deployed with ${sent.profile}` },
        { text: `Docktrine watches its health and restarts for ${minutes} minutes`, note: "And reads its log for writes that were refused." },
        { text: sent.profile === from.profile ? "The new settings stay, or the old ones come back" : `${capital(sent.profile)} stays, or ${from.profile} comes back`, note: "By itself, with the reason." },
      ]} />
    </Section>
    <div bind:this={result} class="space-y-4 empty:hidden">
      {#if working === "checking"}<Loading label="Looking at its image and volumes" />
      {:else if done}
        <Section level={3} title="What the check found" data-testid="found">
          <Checks checks={planLines(plan!, !!services)} />
          {#if volumes && !blocked}<label class="flex items-start gap-2.5 text-sm mt-4"><input type="checkbox" class="size-4 mt-0.5 accent-[rgb(var(--danger))]" bind:checked={anyway} /><span>Try it anyway</span></label>{/if}
        </Section>
      {/if}
      {#if leaves}<Alert kind="warning">A try can't take it out of gVisor: that's a deploy, from Configure.</Alert>{/if}
      {#if error}<Alert>{error}</Alert>{/if}
    </div>
  </div>
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Cancel</Button>
    {#if done}<Button disabled={!!working || blocked || (volumes && !anyway)} onclick={start}>{working ? "Starting…" : `Try it for ${minutes} minutes`}</Button>
    {:else}<Button disabled={!!working || same || leaves} title={same ? "It runs with that already" : undefined} onclick={check}>{working ? "Checking…" : "Check first"}</Button>{/if}
  {/snippet}
</Drawer>
