<script lang="ts">
  import { api, ApiError, type QuarantineView } from "$lib/api";
  import { list, type Read } from "$lib/security";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Checks from "../ui/Checks.svelte";
  import Choice from "../ui/Choice.svelte";
  import Drawer from "../ui/Drawer.svelte";

  interface Props {
    view: QuarantineView;
    reads: Read[];
    // What a clean deploy runs, as in "app:1.2"
    image: string;
    // Whoever may not deploy can only let it go on
    mayDeploy: boolean;
    open: boolean;
    close: () => void;
    onchange: () => Promise<void>;
  }
  let { view, reads, image, mayDeploy, open, close, onchange }: Props = $props();
  let how = $state<"deploy" | "resume">("deploy");
  let working = $state(false);
  let error = $state("");
  $effect(() => { if (open) { how = mayDeploy ? "deploy" : "resume"; error = ""; } });

  let name = $derived(`${view.app}/${view.environment}`);
  let away = $derived(view.quarantine!.nodes.filter((n) => !n.done).map((n) => n.server));
  let kept = $derived(reads.filter((r) => r.what !== "Private service" && r.changed !== true).map((r) => r.name));
  let checks = $derived([
    kept.length
      ? { status: "warning" as const, title: `Not changed since: ${list(kept)}`, detail: "Whoever took the app over may still have them." }
      : { status: "ok" as const, title: reads.some((r) => r.what !== "Private service") ? "Every secret it could read was changed since" : "It could read no secrets" },
    ...(away.length ? [{ status: "warning" as const, title: `${list(away)} can't be reached`, detail: "What's left there is done when it's back." }] : []),
    ...(how === "deploy" ? [{ status: "info" as const, title: "What the containers have in memory and outside their volumes is lost", detail: "Copy what you need first. Volumes stay as they are, with whatever was written to them." }] : []),
  ]);

  async function lift() {
    working = true;
    error = "";
    try {
      const r = await api.apps.liftQuarantine(view.app, view.environment, how);
      toast(how === "deploy" ? `${name} is deployed clean${r.deployment ? `: deployment #${r.deployment.id}` : ""}` : `${name} goes on`);
      close();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "No answer. It may be lifted: look again";
    } finally {
      working = false;
      await onchange();
    }
  }
</script>

<Drawer {open} title="Lift the quarantine" subtitle={name} onclose={close}>
  <div class="space-y-6">
    <Choice legend="How" bind:value={how} options={[
      { id: "deploy", label: "Deploy it clean", text: `Removes the containers without running them again, and deploys ${image} anew. The quarantine ends when that succeeds.${mayDeploy ? "" : " It takes the right to deploy it."}`, disabled: !mayDeploy },
      { id: "resume", label: "Let the same containers go on", text: "For a false alarm. If someone is in there, they go on too." },
    ]} />
    <Checks {checks} />
    {#if error}<Alert>{error}</Alert>{/if}
  </div>
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Cancel</Button>
    <Button variant={how === "resume" ? "destructive" : "default"} disabled={working} onclick={lift}>{working ? "Lifting it…" : how === "deploy" ? "Deploy clean" : "Let them go on"}</Button>
  {/snippet}
</Drawer>
