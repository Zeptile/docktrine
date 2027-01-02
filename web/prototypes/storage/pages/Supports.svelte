<script lang="ts">
  // What a place can do, as it was seen by trying it: where it's added, and
  // before a bucket in it is linked to an app
  import Checks from "$lib/components/ui/Checks.svelte";
  import type { Destination } from "../model";
  let { d, apps = false }: { d: Destination; apps?: boolean } = $props();
  const line = (has: boolean, yes: string, no: string, detail?: string) => ({ status: has ? ("ok" as const) : ("info" as const), title: has ? yes : no, detail: has ? undefined : detail });
  let p = $derived(d.provides);
  let checks = $derived([
    { status: "ok" as const, title: "Writes, reads, lists and deletes" },
    line(p.links, "Gives links that run out", "No links that run out", apps ? "People download through Docktrine." : "Data passes through the gateway on its way."),
    ...(d.kind === "s3" || d.kind === "cluster" ? [
      line(p.versions, "Keeps older versions of a file", "No older versions of a file", "What is overwritten is gone here."),
      line(p.once, "Writes only if it isn't there yet", "No writing only if it isn't there yet", "An app that asks for it gets an error, never a wrong yes."),
      line(p.lock, "Can lock files against deleting", "No locks against deleting"),
    ] : []),
  ]);
</script>

<Checks {checks} />
