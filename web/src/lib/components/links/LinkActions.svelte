<script lang="ts">
  // Approve, revoke or lift a link, for someone who may deploy its provider.
  // Applies in seconds, with no deploy; a revocation cuts open connections.
  import { api, ApiError, type AppLink, type LinkChange, type LinkDecision, type LinkRef } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import { linkActions, liftLabel, ref, serviceName } from "./util";

  let {
    link,
    decision,
    onchange,
  }: {
    // A declared link, or a decision no link uses yet (lift only)
    link?: AppLink;
    decision?: LinkDecision;
    onchange: () => void;
  } = $props();

  let busy = $state(false);
  let d = $derived(link?.decision ?? decision);
  let provider = $derived((link?.provider ?? decision?.provider) as LinkRef);
  let actions = $derived(link ? linkActions(link) : decision ? (["lift"] as const) : []);

  async function run(kind: "approve" | "revoke" | "lift") {
    const consumer = kind === "lift" ? ref(d!.consumer) : ref(link!.consumer);
    if (kind === "revoke") {
      const ok = await confirmAction({
        title: `Revoke ${consumer}?`,
        message: `${consumer} can no longer open ${serviceName(provider)}, whatever the docktrine.yaml files say, and its open connections are cut. No container restarts. Lift the revocation to undo it.`,
        confirmLabel: "Revoke",
        danger: true,
      });
      if (!ok) return;
    }
    if (kind === "lift" && d && !d.revoked) {
      const ok = await confirmAction({
        title: `Take back ${consumer}'s grant?`,
        message: `The link goes back to what both docktrine.yaml files say: unless ${ref(provider)} allows ${consumer} there, its connections are refused.`,
        confirmLabel: "Take back",
        danger: true,
      });
      if (!ok) return;
    }
    busy = true;
    try {
      const change: LinkChange =
        kind === "approve" ? await api.links.approve(provider, consumer)
        : kind === "revoke" ? await api.links.revoke(provider, consumer)
        : await api.links.lift(provider, consumer);
      toast(kind === "approve" ? `${consumer} may open ${serviceName(provider)}` : kind === "revoke" ? `${consumer} is revoked` : d?.revoked ? "Revocation lifted" : "Grant taken back");
      for (const w of change.warnings) toast(w, "error");
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "That didn't work", "error");
    } finally {
      busy = false;
      onchange();
    }
  }
</script>

<div class="flex flex-wrap justify-end gap-1.5">
  {#each actions as a}
    <Button size="sm" variant={a === "approve" ? "secondary" : a === "revoke" ? "outline" : "ghost"} disabled={busy} onclick={() => run(a)}>
      {a === "approve" ? "Approve" : a === "revoke" ? "Revoke" : liftLabel(d!)}
    </Button>
  {/each}
</div>
