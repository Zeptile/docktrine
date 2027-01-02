<script lang="ts">
  // An app's page, as far as storage changes it: the Backups tab as it will
  // be, and a new one for SQLite. The rest of it stays as it is today
  import Alert from "$lib/components/ui/Alert.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Progress from "$lib/components/ui/Progress.svelte";
  import Tabs from "$lib/components/ui/Tabs.svelte";
  import { lamp } from "$lib/components/ui/state";
  import { Boxes } from "lucide-svelte";
  import { appHref, appOf, enc, s } from "../store.svelte";
  import AppBackups from "./AppBackups.svelte";
  import AppSqlite from "./AppSqlite.svelte";

  let { app, env, tab = "history", item }: { app: string; env: string; tab?: string; item?: string } = $props();
  let a = $derived(s.i.apps.find((x) => x.app === app && x.env === env));
  let op = $derived(a && s.ops[`app-${appOf(a)}`]);
  let tabs = $derived([["history", "Deployments"], ["logs", "Logs"], ["secrets", "Secrets"], ["backups", "Backups"], ["sqlite", "SQLite"], ["security", "Security"], ["vulnerabilities", "Vulnerabilities"], ["shell", "Shell"]]
    .map(([id, label]) => ({ id, label, href: appHref({ app, env }, id) })));
  let back = $derived(tab === "sqlite" ? { href: "#/storage/sqlite", label: "SQLite apps" } : { href: "#/storage/backups", label: "Backups" });
</script>

{#if !a}<PageHeader title="{app}/{env}" {back} /><Alert>There is no {app}/{env}.</Alert>
{:else}
  <PageHeader title={appOf(a)} {back}>
    {#snippet light()}<span class="light {lamp[a.destroyed ? 'off' : a.away ? 'bad' : 'ok']}"></span>{/snippet}
    {a.destroyed ? "Destroyed. It ran" : "Runs"} on {a.node}{a.away ? ", which doesn't answer" : ""}.
  </PageHeader>
  {#if op}<div class="mb-6"><Progress running={op} log="{appHref(a, tab)}?log={enc(`app-${appOf(a)}`)}" /></div>{/if}
  <Tabs {tabs} active={tab} label="Environment" />
  {#if tab === "backups"}<AppBackups {a} {item} />
  {:else if tab === "sqlite"}<AppSqlite {a} {item} />
  {:else}<Empty title="As it is today" icon={Boxes}>Storage changes the Backups tab, and adds SQLite.</Empty>{/if}
{/if}
