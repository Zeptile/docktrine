<script lang="ts">
  // The new part of Launch and Configure: any profile, the looser ones too,
  // which "try" doesn't do
  import type { SecurityProfile } from "$lib/api";
  import Button from "$lib/components/ui/Button.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import FormSection from "$lib/components/ui/FormSection.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import { toast } from "$lib/toast";
  import { ENVS, MACHINES, envHref } from "./data";
  import ProfileForm from "./parts/ProfileForm.svelte";
  import { rank } from "./security";

  let { app, env }: { app: string; env: string } = $props();
  const e = $derived(ENVS.find((x) => x.app === app && x.env === env));
  let changed = $state.raw<SecurityProfile>();
  let value = $derived(changed ?? e?.security ?? { profile: "default" });
  let node = $derived(MACHINES.find((m) => m.name === e?.nodes[0].node));
  let below = $derived(!!node && rank(value.profile) < rank(node.minimum));
</script>

<PageHeader title="Configure {app}/{env}" back={{ href: envHref(`${app}/${env}`), label: `${app}/${env}` }}>Only the new section, which goes before Backups. It's in Launch too, folded, with Default picked.</PageHeader>
<div class="max-w-3xl">
  <FormSection title="Security" onsubmit={() => toast(`Deploying ${app}/${env}`)}>
    {#snippet lead()}What its containers may do.{/snippet}
    {#snippet actions()}<Button type="submit">Deploy changes</Button>{/snippet}
    <div class="sm:col-span-2"><ProfileForm bind:value={() => value, (v) => (changed = v)} services={e?.services} /></div>
    {#if node}
      <div class="sm:col-span-2 border-t pt-4" data-testid="preflight">
        <Checks checks={[below
          ? { status: "warning", title: `Below ${node.name}'s security minimum`, detail: `The minimum is the ${node.minimum} profile. Deploying it needs the right to reach the node, and you'll confirm it.` }
          : { status: "ok", title: `Runs within ${node.name}'s security minimum` },
          ...(value.profile === "strict" && e && e.security.profile !== "strict" ? [{ status: "info" as const, title: "Trying it first is safer", detail: "A plain deploy doesn't watch it, and doesn't go back by itself later." }] : [])]}>
          {#snippet more(c)}{#if c.status === "info"}<a class="text-link hover:underline" href={envHref(`${app}/${env}`, "security/try")}>Try it</a>{/if}{/snippet}
        </Checks>
      </div>
    {/if}
  </FormSection>
</div>
