<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type UserView } from "$lib/api";
  import { me } from "$lib/session";
  import { toast } from "$lib/toast";
  import { confirmAction } from "$lib/confirm";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Setting from "../ui/Setting.svelte";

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

{#if required !== null}
  <Setting title={required ? "Everyone needs a second factor" : "A second factor is optional"} class="mb-6" data-testid="sign-in-policy">
    <p>{#if !without}Everyone has one.{:else}{without} {without === 1 ? "person has" : "people have"} none{required ? ", until their next sign-in" : ""}.{/if}{#if !session}{" "}Sign in with your password or passkey to change this.{/if}</p>
    {#if error}<p class="text-destructive" role="alert">{error}</p>{/if}
    {#snippet action()}
      {#if session}<Button variant="outline" size="sm" disabled={busy} onclick={change}>{required ? "Make it optional" : "Require it"}</Button>{/if}
    {/snippet}
  </Setting>
{:else if error}
  <Alert class="mb-6">{error}</Alert>
{/if}
