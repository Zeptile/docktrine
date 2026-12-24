<script lang="ts">
  // To the newest minor version, on the same data
  import { api, type Check, type DatabaseChange, type DatabaseDetails, type DatabaseOperation } from "$lib/api";
  import { consumer, linked, names, primary, replicas, sentence, version } from "$lib/databases";
  import Preflight from "../launch/Preflight.svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Section from "../ui/Section.svelte";
  import Steps from "../ui/Steps.svelte";

  interface Props {
    db: DatabaseDetails;
    // The last try, when it went back
    failed?: DatabaseOperation;
    open: boolean;
    busy: boolean;
    onclose: () => void;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, failed, open, busy, onclose, change }: Props = $props();

  // As it was when it was opened: what is shown is what is asked for
  let to = $state("");
  let checks = $state<Check[]>([]);
  let checking = $state(false);
  let sending = $state(false);
  let refused = $state("");
  $effect(() => {
    if (open) [to, refused, sending] = [db.upgrade?.version ?? "", "", false];
  });

  let from = $derived(version(db));
  let apps = $derived(names(linked(db).map(consumer)));
  let request = $derived(open && to ? { node: primary(db)?.server ?? "", version: to } : null);
  let ready = $derived(!!request && !checking && !busy && !sending && checks.length > 0 && !checks.some((c) => c.status === "failed"));

  async function ask({ version }: { version: string }, signal: AbortSignal) {
    const plan = await api.databases.preflightUpgrade(db.name, version, signal);
    // The steps say that it restarts
    return { checks: plan.checks.filter((c) => c.id !== "restart") };
  }

  async function upgrade() {
    if (!ready) return;
    sending = true;
    refused = "";
    if (await change(() => api.databases.upgrade(db.name, to), (why) => (refused = why))) onclose();
    sending = false;
  }
</script>

<Drawer {open} title="Upgrade to {to}" subtitle="{db.name}, from {from}" {onclose}>
  <div class="space-y-6">
    {#if failed}<Alert kind="warning">The last try failed. {sentence(failed.message ?? "")}</Alert>{/if}
    <Section title="What happens" level={3}>
      <Steps steps={[
        { text: `${to} is tried on an empty server`, note: "With this database's settings and memory." },
        { text: "A snapshot is taken" },
        ...(replicas(db).length ? [{ text: `The replica${replicas(db).length > 1 ? "s" : ""} on ${names(replicas(db).map((r) => r.server))} go${replicas(db).length > 1 ? "" : "es"} first`, note: "What reads from it reads from another one meanwhile, or from the primary." }] : []),
        { text: `${db.name} stops, and starts with ${to} on the same data`, note: `${apps ? `${apps} can't` : "Nobody can"} connect for about 10 seconds.` },
        { text: "It's checked", note: `If it doesn't answer within 2 minutes, ${from} comes back by itself.` },
      ]} />
    </Section>
    <p class="text-[13px] text-muted-foreground">Now and then a version asks for a step afterwards, such as rebuilding an index: <a class="text-link hover:underline" href={db.upgrade?.notes} target="_blank" rel="noreferrer">what changed in {to}</a>. Another major version isn't possible: create a new database with it and copy the data there.</p>
    <div data-testid="upgrade-checks"><Preflight {request} check={ask} bind:checks bind:checking /></div>
    {#if refused}<Alert>{refused}</Alert>{/if}
  </div>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" onclick={onclose}>Cancel</Button>
      <Button disabled={!ready} onclick={upgrade}>{sending ? "Starting…" : `Upgrade to ${to}`}</Button>
    </div>
  {/snippet}
</Drawer>
