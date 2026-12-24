<script lang="ts">
  // One PostgreSQL database in the server: its extensions, and the end of
  // it. Or, without one, a new empty one
  import { api, ApiError, type DatabaseChange, type DatabaseContents, type DatabaseDetails, type InnerDatabase } from "$lib/api";
  import { innerProblem, moment, names } from "$lib/databases";
  import { bytes } from "$lib/format";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Checks from "../ui/Checks.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Section from "../ui/Section.svelte";
  import Setting from "../ui/Setting.svelte";
  import Steps from "../ui/Steps.svelte";
  import TypeName from "../ui/TypeName.svelte";

  interface Props {
    db: DatabaseDetails;
    inside: DatabaseContents;
    one?: InnerDatabase;
    adding: boolean;
    may: boolean;
    mayDestroy: boolean;
    busy: boolean;
    onclose: () => void;
    onchange: () => void;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, inside, one, adding, may, mayDestroy, busy, onclose, onchange, change }: Props = $props();

  let name = $state("");
  let on = $state<string[]>([]);
  let sending = $state(false);
  let refused = $state("");
  // What dropping it would do, once asked
  let plan = $state<Awaited<ReturnType<typeof api.databases.planDropInner>> | null>(null);
  let typed = $state("");

  let key = $derived(adding ? "+" : one?.name);
  let has = $derived(one?.extensions ?? []);
  $effect(() => {
    key;
    name = refused = typed = "";
    plan = null;
    sending = false;
  });
  $effect(() => { on = [...has]; });

  let wrong = $derived(name ? innerProblem(name) || (inside.databases.some((d) => d.name === name) ? `There is a database ${name} already` : "") : "");
  // Those on offer; what someone turned on in the console is only listed
  let offered = $derived(inside.extensions);
  let others = $derived(has.filter((x) => x !== "plpgsql" && !offered.some((o) => o.name === x)));
  let add = $derived(on.filter((x) => !has.includes(x)));
  let remove = $derived(has.filter((x) => !on.includes(x)));

  async function run<T>(ask: () => Promise<T>): Promise<T | undefined | false> {
    sending = true;
    refused = "";
    try {
      return await ask();
    } catch (e) {
      refused = e instanceof ApiError ? e.message : "Couldn't do that: the server didn't answer";
      return false;
    } finally {
      sending = false;
    }
  }

  async function save() {
    if (sending) return;
    if (adding) {
      if (!name || wrong || (await run(() => api.databases.addInner(db.name, name))) === false) return;
      toast(`${name} is added`);
    } else if (one) {
      const inner = one.name;
      if ((await run(() => api.databases.setExtensions(db.name, inner, { add, remove }))) === false) return;
      toast(`${inner}: ${[add.length ? `${names(add)} on` : "", remove.length ? `${names(remove)} off` : ""].filter(Boolean).join(", ")}`);
    }
    onchange();
    onclose();
  }

  async function ask(inner: string) {
    const got = await run(() => api.databases.planDropInner(db.name, inner));
    if (got) plan = got;
  }
  async function drop(inner: string) {
    sending = true;
    refused = "";
    const ok = await change(() => api.databases.dropInner(db.name, inner), (why) => (refused = why));
    sending = false;
    if (!ok) return;
    onchange();
    onclose();
    toast(`${inner} is deleted`);
  }
</script>

<Drawer open={adding || !!one} title={plan && one ? `Delete ${one.name}` : (one?.name ?? "Add a database")} subtitle={one ? `In ${db.name}, ${bytes(one.size_bytes)}` : `To ${db.name}`} {onclose}>
  {#if plan && one}
    <div class="space-y-6">
      <Section title="What goes, what stays" level={3}>
        <div data-testid="drop-plan">
          <Checks checks={[
            { status: "failed", title: `Goes: ${bytes(plan.size_bytes)} of data, for good`, detail: plan.app ? `${plan.app} was linked to it.` : undefined },
            ...(plan.users.length ? [{ status: "failed" as const, title: `Goes: the ${plan.users.length > 1 ? "users" : "user"} ${names(plan.users)}` }] : []),
            { status: "ok", title: `Stays: the other databases in ${db.name}` },
          ]} />
        </div>
      </Section>
      <TypeName name={one.name} bind:value={typed} />
      {#if refused}<Alert>{refused}</Alert>{/if}
    </div>
  {:else}
    <form id="inner-form" class="space-y-7" onsubmit={(e) => { e.preventDefault(); save(); }}>
      {#if adding}
        <div>
          <label class="label" for="new-db">Name</label>
          <input id="new-db" class="input font-mono" placeholder="reports" autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={name} aria-invalid={!!wrong} aria-describedby="new-db-hint" />
          <p class="hint {wrong ? 'text-destructive' : ''}" id="new-db-hint">{wrong || "With an owner of the same name that can't sign in. Add users to it afterwards."}</p>
        </div>
      {:else if one}
        {#if one.imported}
          {@const from = one.imported}
          <div class="space-y-7" data-testid="imported">
            <Section title="Switch {from.app ? `${from.app}/${from.environment}` : 'the app'} over" level={3}>
              {#snippet lead()}A copy of {from.source} from {from.from}{from.moment ? `, as of ${moment(from.moment)}` : ""}: {from.tables} {from.tables === 1 ? "table" : "tables"} with {(from.rows ?? 0).toLocaleString()} {from.rows === 1 ? "row" : "rows"}, the same as there.{/snippet}
              <Steps steps={from.switch} />
            </Section>
            <Section title="Go back" level={3}><Steps steps={from.back} /></Section>
          </div>
        {/if}
        <Section title="Extensions" level={3}>
          {#if one.ours}
            <ul class="riveted px-4 py-1 text-sm divide-y">
              {#each offered as x (x.name)}
                {@const no = x.missing && !has.includes(x.name)}
                <li>
                  <label class="py-2.5 flex items-center justify-between gap-4 {no ? 'opacity-60' : may ? 'cursor-pointer' : ''}">
                    <span class="min-w-0"><span class="font-mono text-[13px]">{x.name}</span><span class="block text-[13px] text-muted-foreground">{x.about}{no ? ". Not in PostgreSQL's image" : ""}</span></span>
                    <input type="checkbox" class="w-4 h-4 shrink-0 accent-[rgb(var(--brass))]" aria-label={x.name} value={x.name} bind:group={on} disabled={no || !may} />
                  </label>
                </li>
              {/each}
            </ul>
            <p class="hint">Turning one off fails while something in the database uses it.{others.length ? ` Turned on in the console: ${names(others)}.` : ""}</p>
          {:else}
            <p class="text-sm">{names(has) || "None."}</p>
            <p class="hint">Docktrine didn't make this database, so it's changed in the console too.</p>
          {/if}
        </Section>
        {#if one.ours && mayDestroy}
          <Setting title="Delete it">{one.linked ? `${one.app} is linked to it. Unlink it first.` : one.app ? `The data that ${one.app} left, for good.` : "With its data, for good."}
            {#snippet action()}<Button size="sm" variant="outline" class="hover:text-destructive" disabled={one.linked || sending || busy} onclick={() => ask(one.name)}>Delete</Button>{/snippet}</Setting>
        {/if}
      {/if}
      {#if refused}<Alert>{refused}</Alert>{/if}
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      {#if plan && one}
        <Button variant="outline" onclick={() => { plan = null; refused = ""; }}>Back</Button>
        <Button variant="destructive" disabled={typed !== one.name || sending || busy} onclick={() => drop(one.name)}>Delete {one.name}</Button>
      {:else}
        <Button variant="outline" onclick={onclose}>{adding || (may && one?.ours) ? "Cancel" : "Close"}</Button>
        {#if adding}<Button type="submit" form="inner-form" disabled={!name || !!wrong || sending || busy}>Add {wrong ? "it" : name || "it"}</Button>
        {:else if may && one?.ours}<Button type="submit" form="inner-form" disabled={!(add.length || remove.length) || sending || busy}>Save</Button>{/if}
      {/if}
    </div>
  {/snippet}
</Drawer>
