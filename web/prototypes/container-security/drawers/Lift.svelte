<script lang="ts">
  import Button from "$lib/components/ui/Button.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import { toast } from "$lib/toast";
  import { nameOf, type Env } from "../data";
  import { list } from "../security";
  let { env, open, unchanged, close }: { env: Env; open: boolean; unchanged: string[]; close: () => void } = $props();
  let how = $state<"deploy" | "resume">("deploy");
  $effect(() => { if (open) how = "deploy"; });
  let name = $derived(nameOf(env));
  let away = $derived(env.quarantine!.nodes.filter((n) => !n.done).map((n) => n.server));
  let checks = $derived([
    unchanged.length
      ? { status: "warning" as const, title: `Not changed since: ${list(unchanged)}`, detail: "Whoever took the app over may still have them." }
      : { status: "ok" as const, title: "Every secret it could read was changed since" },
    ...(away.length ? [{ status: "warning" as const, title: `${list(away)} can't be reached`, detail: "What's left there is done when it's back." }] : []),
    ...(how === "deploy" ? [{ status: "info" as const, title: "What the containers have in memory and outside their volumes is lost", detail: "Copy what you need first. Volumes stay as they are, with whatever was written to them." }] : []),
  ]);
</script>

<Drawer {open} title="Lift the quarantine" subtitle={name} onclose={close}>
  <div class="space-y-6">
    <Choice legend="How" bind:value={how} options={[
      { id: "deploy", label: "Deploy it clean", text: `Removes the containers without running them again, and deploys ${env.image} anew. The quarantine ends when that succeeds.` },
      { id: "resume", label: "Let the same containers go on", text: "For a false alarm. If someone is in there, they go on too." },
    ]} />
    <Checks {checks} />
  </div>
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Cancel</Button>
    <Button variant={how === "resume" ? "destructive" : "default"} onclick={() => { close(); toast(how === "deploy" ? `${name} is deployed clean` : `${name} goes on`); }}>{how === "deploy" ? "Deploy clean" : "Let them go on"}</Button>
  {/snippet}
</Drawer>
