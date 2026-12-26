<script lang="ts">
  // Trying a stricter profile: what to try, what the check found (a dry
  // run), then the try. A change to the form asks for a new check.
  import type { SecurityProfile } from "$lib/api";
  import Button from "$lib/components/ui/Button.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Loading from "$lib/components/ui/Loading.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import { toast } from "$lib/toast";
  import { tick } from "svelte";
  import { nameOf, type Env, type Profile } from "../data";
  import { capital, withAdvice, yaml } from "../security";
  import ProfileForm from "../parts/ProfileForm.svelte";

  let result = $state<HTMLElement>();
  let { env, open, advice, close }: { env: Env; open: boolean; advice: boolean; close: () => void } = $props();
  let value = $state.raw<SecurityProfile>({ profile: "strict" });
  let minutes = $state("3");
  let anyway = $state(false);
  let checking = $state(false);
  // The settings the check was for
  let checked = $state("");
  let now = $derived(JSON.stringify(value));

  // What was tried last with its advice, or a step up from what it has
  $effect(() => {
    if (!open) return;
    const t = env.trial;
    value = advice && t ? t.reasons.reduce((s, r) => (r.add ? withAdvice(s, r.add) : s), t.security)
      : { ...env.security, profile: env.security.profile === "docker" ? "default" : "strict" };
    checked = "";
    anyway = false;
  });

  // Made up: notes keeps its files as root, and photos runs as root
  let root = $derived(value.profile === "strict" && !value.user && env.app === "blog");
  let volume = $derived(value.profile === "strict" && !!value.user && env.app === "notes");
  let blocked = $derived(root);
  let done = $derived(checked === now);
  // As strict or stricter, or the same with other settings: the API refuses
  // the rest, which are for Configure
  let profiles = $derived<Profile[]>(env.security.profile === "strict" ? ["strict"] : ["default", "strict"]);
  let title = $derived(env.security.profile === "strict" ? "Try other settings" : "Try a stricter profile");
  let same = $derived(yaml(value, "") === yaml(env.security, ""));
  let found = $derived([
    ...(root ? [{ status: "failed" as const, title: "It runs as root, which strict doesn't do by itself", detail: "Fill in Runs as. The image has a user called node." }] : []),
    ...(volume ? [{ status: "failed" as const, title: `User ${value.user} couldn't write to its volume notes-data`, detail: "2 of the 14 files looked at, such as /data/notes.sqlite, are root's. The app may look healthy and save nothing: give the files to that user first." }] : []),
    ...(!blocked ? [{ status: "ok" as const, title: `${env.image.startsWith("a stack") ? "Its services" : env.image} can start with ${value.profile}` }] : []),
    env.services ? { status: "info" as const, title: "It's down for a moment, twice if it goes back", detail: "A stack's containers are replaced in place." } : { status: "ok" as const, title: "It keeps answering: the old container serves until the new one is healthy" },
  ]);

  function check() {
    checking = true;
    setTimeout(async () => {
      checking = false;
      checked = now;
      await tick();
      result?.scrollIntoView({ block: "end" });
    }, 500);
  }
</script>

<Drawer {open} {title} subtitle="{nameOf(env)}, now {env.security.profile}" onclose={close}>
  <div class="space-y-6">
    <ProfileForm bind:value services={env.services} {profiles} sandboxed={env.security.sandbox === "gvisor"} />
    <div>
      <label class="label" for="minutes">Watch it for</label>
      <select id="minutes" class="input" bind:value={minutes}><option value="3">3 minutes</option><option value="10">10 minutes</option><option value="30">30 minutes</option></select>
    </div>
    <Section level={3} title="What happens">
      <Steps steps={[
        { text: `The version that runs is deployed with ${value.profile}` },
        { text: `Docktrine watches its health and restarts for ${minutes} minutes`, note: "And reads its log for writes that were refused." },
        { text: value.profile === env.security.profile ? "The new settings stay, or the old ones come back" : `${capital(value.profile)} stays, or ${env.security.profile} comes back`, note: "By itself, with the reason." },
      ]} />
    </Section>
    <div bind:this={result}>
      {#if checking}<Loading label="Looking at its image and volumes" />
      {:else if done}
        <Section level={3} title="What the check found" data-testid="found">
          <Checks checks={found} />
          {#if volume}<label class="flex items-start gap-2.5 text-sm mt-4"><input type="checkbox" class="size-4 mt-0.5 accent-[rgb(var(--danger))]" bind:checked={anyway} /><span>Try it anyway</span></label>{/if}
        </Section>
      {/if}
    </div>
  </div>
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Cancel</Button>
    {#if done}<Button disabled={blocked || (volume && !anyway)} onclick={() => { location.hash = "#/apps/forum/production/security"; toast(`Trying ${value.profile} on ${nameOf(env)}`); }}>Try it for {minutes} minutes</Button>
    {:else}<Button disabled={checking || same} title={same ? "It runs with that already" : undefined} onclick={check}>{checking ? "Checking…" : "Check first"}</Button>{/if}
  {/snippet}
</Drawer>
