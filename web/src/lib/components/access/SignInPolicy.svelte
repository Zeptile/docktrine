<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type UserView } from "$lib/api";
  import { me } from "$lib/session";
  import { toast } from "$lib/toast";
  import { confirmAction } from "$lib/confirm";
  import Button from "../ui/Button.svelte";
  import { ShieldAlert, ShieldCheck } from "lucide-svelte";

  // Whether everyone needs a second factor, and who has none
  let { users }: { users: UserView[] } = $props();

  let required = $state<boolean | null>(null);
  let error = $state<string | null>(null);
  let busy = $state(false);
  let without = $derived(users.filter((u) => !u.second_factor && !u.suspended_at).length);
  // The API refuses keys: this is about how people sign in
  let session = $derived($me?.via === "session");

  onMount(async () => {
    try {
      required = (await api.users.settings()).second_factor_required;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the sign-in settings";
    }
  });

  async function change() {
    const next = !required;
    const ok = await confirmAction({
      title: next ? "Require a second factor for everyone?" : "Stop requiring a second factor?",
      message: next
        ? `Whoever has none sets one up at their next sign-in (${without} ${without === 1 ? "person" : "people"} now). Until then they stay signed in where they are. API keys keep working.`
        : "People can remove theirs, and new people sign in with only a password. This sends an alert.",
      confirmLabel: next ? "Require it" : "Stop requiring it",
      danger: !next,
    });
    if (!ok) return;
    busy = true;
    error = null;
    try {
      required = (await api.users.updateSettings(next)).second_factor_required;
      toast(required ? "Everyone needs a second factor now" : "A second factor is optional now");
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't change it";
    } finally {
      busy = false;
    }
  }
</script>

{#if required !== null || error}
  <div class="flex flex-wrap items-center gap-x-4 gap-y-2 border-y py-3 mb-6" data-testid="sign-in-policy">
    {#if required !== null}
      <p class="text-sm flex items-start gap-2 flex-1 min-w-60">
        {#if required}<ShieldCheck class="w-4 h-4 mt-0.5 shrink-0 text-success" />{:else}<ShieldAlert class="w-4 h-4 mt-0.5 shrink-0 text-muted-foreground" />{/if}
        <span>
          {required ? "Everyone needs a second factor." : "A second factor is optional."}
          <span class="text-muted-foreground">
            {#if !without}Everyone has one.{:else}{without} {without === 1 ? "person has" : "people have"} none{required ? ", until their next sign-in" : ""}.{/if}
          </span>
        </span>
      </p>
      {#if session}
        <Button variant="outline" size="sm" disabled={busy} onclick={change}>{required ? "Make it optional" : "Require it"}</Button>
      {:else}
        <p class="text-[13px] text-muted-foreground">Sign in with your password or passkey to change this.</p>
      {/if}
    {/if}
    {#if error}<p class="text-sm text-destructive w-full" role="alert">{error}</p>{/if}
  </div>
{/if}
