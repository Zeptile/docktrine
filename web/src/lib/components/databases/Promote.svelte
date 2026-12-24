<script lang="ts">
  // Gives a replica the primary's place: with nothing lost, or by force when
  // the primary can't be asked to stop. The API says which
  import { api, ApiError, type DatabaseChange, type DatabaseDetails, type DatabaseInstance, type PromotionPlan } from "$lib/api";
  import { names, sentence } from "$lib/databases";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Checks from "../ui/Checks.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Loading from "../ui/Loading.svelte";
  import Section from "../ui/Section.svelte";
  import Steps from "../ui/Steps.svelte";
  import TypeName from "../ui/TypeName.svelte";

  interface Props {
    db: DatabaseDetails;
    replica: DatabaseInstance;
    // The tab, where it closes to
    here: string;
    // By force it can lose data
    mayDestroy: boolean;
    busy: boolean;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, replica, here, mayDestroy, busy, change }: Props = $props();
  const close = () => (location.hash = here);

  let plan = $state<PromotionPlan | null>(null);
  let error = $state("");
  let typed = $state("");
  let sending = $state(false);
  let refused = $state("");
  let asked = $state(0);
  let name = $derived(db.name), number = $derived(replica.number);
  $effect(() => {
    void asked;
    let stale = false;
    plan = null;
    typed = "";
    api.databases.planPromotion(name, number).then(
      (p) => { if (!stale) { plan = p; error = ""; } },
      (e) => { if (!stale) error = e instanceof ApiError ? e.message : "the server didn't answer"; }
    );
    return () => (stale = true);
  });

  let node = $derived(replica.server);
  let internal = $derived(db.hostname || `${db.name}.internal`);
  // The steps say the others
  const losses = ["lag", "stranded", "others"];
  let lost = $derived(plan?.force ? plan.checks.filter((c) => losses.includes(c.id)) : []);
  let checks = $derived((plan?.checks ?? []).filter((c) => !["primary", "away", "after"].includes(c.id) && !lost.includes(c)));
  let failed = $derived(!!plan?.checks.some((c) => c.status === "failed"));
  let ready = $derived(!!plan && !failed && !busy && !sending && (!plan.force || (mayDestroy && typed === db.name)));

  let steps = $derived(!plan ? [] : plan.force
    ? [
        { text: `${node} takes writes, and ${internal} goes there at once` },
        { text: `When ${plan.from} answers again, its old primary is stopped before anything else`, note: "Until then an alert stays open." },
        { text: `A new replica is built on ${plan.from}`, note: "The old data is kept there for 7 days, so you can look for changes that didn't make it." },
      ]
    : [
        { text: `The primary on ${plan.from} stops, and is seen to be stopped`, note: `${plan.apps.length ? `${names(plan.apps)} can't` : "Nobody can"} connect from here on, for a few seconds.` },
        { text: `${node} is checked to have the last change`, note: `If it doesn't, ${plan.from} starts again and nothing has changed.` },
        { text: `${node} takes writes, and ${internal} goes there` },
        { text: `${plan.from} comes back as a replica`, note: "It has the same data, so nothing is copied." },
        { text: `A full snapshot is taken on ${node}` },
      ]);

  async function promote() {
    if (!ready || !plan) return;
    sending = true;
    refused = "";
    const force = plan.force;
    if (await change(() => api.databases.promote(db.name, number, force), (why) => (refused = why))) close();
    // It may be another plan by now
    else asked++;
    sending = false;
  }
</script>

<Drawer open title="Promote {node}" subtitle="To the primary of {db.name}" onclose={close}>
  <div class="space-y-6">
    {#if refused}<Alert>{sentence(refused)}</Alert>{/if}
    {#if error}<Alert>Couldn't ask what it would do: {error}</Alert>
    {:else if !plan}<Loading label="Asking both nodes" />
    {:else}
      {#if plan.force}
        <Alert>
          <strong>The primary on {plan.from} can't be asked to stop, so nobody knows whether it has.</strong> Only go on if you know it's down, or won't be back soon. This can't be undone.
          {#if plan.why}<span class="block mt-1.5 text-[13px] text-muted-foreground [overflow-wrap:anywhere]">{plan.why}</span>{/if}
        </Alert>
        {#if lost.length}<Section title="What can be lost" level={3}><div data-testid="losses"><Checks checks={lost} /></div></Section>{/if}
      {:else if !failed}
        <p class="text-sm">{node} becomes the primary and {plan.from} a replica. Nothing is lost: it only goes on when {node} has every change.</p>
      {/if}
      {#if checks.length}<Section title="Checks" level={3}><div data-testid="promote-checks"><Checks {checks} /></div></Section>{/if}
      {#if !failed}
        <Section title="What happens" level={3}><Steps {steps} /></Section>
        {#if plan.force && mayDestroy}<TypeName name={db.name} bind:value={typed} />
        {:else if plan.force}<Alert kind="warning">It can lose data, so it takes someone who may destroy {db.name}.</Alert>{/if}
      {/if}
    {/if}
  </div>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" onclick={close}>Cancel</Button>
      <Button variant={plan?.force ? "destructive" : "default"} disabled={!ready} onclick={promote}>{sending ? "Starting…" : plan?.force ? `Promote ${node} by force` : `Promote ${node}`}</Button>
    </div>
  {/snippet}
</Drawer>
