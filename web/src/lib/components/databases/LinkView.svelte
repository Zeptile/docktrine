<script lang="ts">
  // One linked app: its connection, its password, and the way out
  import { api, ApiError, type DatabaseChange, type DatabaseDetails, type DatabaseLink } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { consumer, linkState, names, replicas } from "$lib/databases";
  import { timeAgo } from "$lib/format";
  import { can } from "$lib/session";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Section from "../ui/Section.svelte";
  import Setting from "../ui/Setting.svelte";
  import State from "../ui/State.svelte";

  interface Props {
    db: DatabaseDetails;
    link?: DatabaseLink;
    connections: number | string;
    may: boolean;
    busy: boolean;
    onclose: () => void;
    change: (ask: () => Promise<DatabaseChange>) => Promise<boolean>;
  }
  let { db, link, connections, may, busy, onclose, change }: Props = $props();

  let state = $derived(link ? linkState(link) : undefined);
  let who = $derived(link ? consumer(link) : "");
  let previews = $derived(link?.environment === "preview");
  let off = $derived(busy || db.state !== "running");
  // As the API: the app is deployed, and its secret set
  let mayApp = $derived(!!link && $can("apps.deploy", { app: link.app, env: link.environment }) && $can("secrets.write", { app: link.app, env: link.environment }));

  async function run(ask: () => Promise<DatabaseChange>, done = "") {
    if (!(await change(ask))) return;
    onclose();
    if (done) toast(done);
  }

  async function readFrom(l: DatabaseLink) {
    const on = !l.replicas_secret;
    if (!on && !(await confirmAction({
      title: `Remove ${l.replicas_secret}?`, confirmLabel: "Remove it", danger: true,
      message: `${previews ? `Previews of ${l.app} don't` : `${who} doesn't`} get it from the next deploy. ${l.secret} stays as it is.`,
    }))) return;
    if (await change(() => api.databases.link(db.name, { app: l.app, environment: l.environment, replicas_secret: on ? "DATABASE_RO_URL" : "" }))) {
      toast(on ? `${who} has DATABASE_RO_URL from its next deploy` : `Removed ${l.replicas_secret}`);
    }
  }

  async function rotate(l: DatabaseLink) {
    if (await confirmAction({
      title: `Change the password of ${who}?`, confirmLabel: "Change it and deploy",
      message: `The new one goes into the secret ${l.secret}, and ${who} is deployed again as it is. The old one works until nothing uses it, or for 2 minutes after the deploy.`,
    })) run(() => api.databases.rotate(db.name, l.app, l.environment));
  }

  async function unlink(l: DatabaseLink) {
    let plan;
    try {
      plan = await api.databases.planUnlink(db.name, l.app, l.environment);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't ask what unlinking would do", "error");
      return;
    }
    const kept = plan.keeps.map((k) => k.replace(/^database /, ""));
    const stays = kept.length ? ` The data in ${names(kept)} stays.` : "";
    const message = previews
      ? `${plan.apps.length ? `${names(plan.apps)} can't use it from now on, and new` : "New"} previews don't get a database.${stays}`
      : `Its connections are cut now, its user is turned off and ${l.replicas_secret ? `the secrets ${l.secret} and ${l.replicas_secret} are` : `the secret ${l.secret} is`} removed. Deploys don't link it again until someone does here.${stays}`;
    if (await confirmAction({ title: `Unlink ${previews ? `the previews of ${l.app}` : who}?`, message, confirmLabel: "Unlink", danger: true })) {
      run(() => api.databases.unlink(db.name, l.app, l.environment));
    }
  }
</script>

<Drawer open={!!link} title={who} subtitle="In {db.name}" {onclose}>
  {#if link && state}
    <div class="space-y-7">
      <Section title="Connection" level={3}>
        <p class="text-sm"><State level={state.level} text={state.text} note={state.note} /></p>
        <dl class="mt-4 grid grid-cols-2 gap-x-6 gap-y-3 text-sm">
          <div class="min-w-0"><dt class="text-[13px] text-muted-foreground">Its database</dt><dd class="mt-0.5 {link.dbname ? 'font-mono text-[13px] break-all' : ''}">{link.dbname || (link.state === "approved" ? "one per preview" : "none")}</dd></div>
          <div><dt class="text-[13px] text-muted-foreground">Connections</dt><dd class="mt-0.5 tabular-nums">{connections === "" ? "none" : connections}</dd></div>
          <div class="min-w-0"><dt class="text-[13px] text-muted-foreground">{link.replicas_secret ? "Secrets" : "Secret"}</dt><dd class="mt-0.5 font-mono text-[13px] break-all">{link.secret}{#if link.replicas_secret}<br />{link.replicas_secret}{/if}</dd></div>
          <div class="min-w-0"><dt class="text-[13px] text-muted-foreground">{link.state === "pending" ? "Asked" : "Decided"}</dt><dd class="mt-0.5">{timeAgo(link.at)}{link.by ? ` by ${link.by}` : ""}</dd></div>
        </dl>
        {#if !previews}<p class="mt-3 text-sm"><a class="text-link hover:underline" href="#/apps/{encodeURIComponent(link.app)}/{encodeURIComponent(link.environment)}">Open {who}</a></p>{/if}
      </Section>
      {#if may}
        <div class="space-y-3">
          {#if link.state === "linked" && mayApp}
            <Setting title="Password">A new one goes into the secret and the app is deployed; the old one works until nothing uses it.
              {#snippet action()}<Button size="sm" variant="outline" disabled={off} onclick={() => rotate(link)}>Change it</Button>{/snippet}</Setting>
          {/if}
          {#if (link.state === "linked" || link.state === "approved") && (link.replicas_secret || replicas(db).length) && (previews || mayApp)}
            <Setting title="Reading from replicas">{link.replicas_secret ? `${link.replicas_secret} leads to the replicas, and to the primary when none can be read from.` : "One more secret, only to read, that leads to the replicas."} The app has the change from its next deploy.
              {#snippet action()}<Button size="sm" variant="outline" disabled={off} onclick={() => readFrom(link)}>{link.replicas_secret ? "Remove it" : "Add it"}</Button>{/snippet}</Setting>
          {/if}
          {#if link.state === "linked" || link.state === "approved"}
            <Setting title="Unlink">{previews ? "No preview gets a database any more. " : `Cuts it off and removes the secret${link.replicas_secret ? "s" : ""}. `}The data stays.
              {#snippet action()}<Button size="sm" variant="outline" class="hover:text-destructive" disabled={off} onclick={() => unlink(link)}>Unlink</Button>{/snippet}</Setting>
          {:else if link.state === "pending"}
            <Setting title="Approve it">Makes its database and user, and sets the secret for its next deploy.
              {#snippet action()}<Button size="sm" variant="outline" disabled={off} onclick={() => run(() => api.databases.link(db.name, { app: link.app, environment: link.environment }))}>Approve</Button>{/snippet}</Setting>
            <Setting title="Refuse it">Its deploys go on without the secret, and don't ask again.
              {#snippet action()}<Button size="sm" variant="outline" class="hover:text-destructive" disabled={busy} onclick={() => run(() => api.databases.unlink(db.name, link.app, link.environment), `${who} isn't linked`)}>Refuse</Button>{/snippet}</Setting>
          {:else if link.state === "unlinked" && mayApp && !link.preview}
            <Setting title="Link it {link.dbname ? 'again' : 'after all'}">{link.dbname ? `With the data that is still in ${link.dbname}, a new password and the secret ${link.secret}.` : `Makes its database and user, and sets the secret ${link.secret}.`}
              {#snippet action()}<Button size="sm" variant="outline" disabled={off} onclick={() => run(() => api.databases.link(db.name, { app: link.app, environment: link.environment }))}>Link it</Button>{/snippet}</Setting>
          {/if}
        </div>
      {/if}
    </div>
  {/if}
</Drawer>
