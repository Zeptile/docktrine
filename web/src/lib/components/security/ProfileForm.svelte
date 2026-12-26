<script lang="ts">
  // The profile and its adjustments, as in docktrine.yaml's security:. Used
  // to try one, and in Configure. A stack's services each have their own.
  // was: what it runs with, for a try: that can't take it out of gVisor, and
  // a service may keep a profile that isn't offered.
  import Choice from "../ui/Choice.svelte";
  import type { ProfileName, SecurityProfile } from "$lib/api";
  import { PROFILES, ofService } from "$lib/security";

  interface Props { value: SecurityProfile; services?: string[]; profiles?: ProfileName[]; was?: SecurityProfile }
  let { value = $bindable(), services, profiles = ["docker", "default", "strict"], was }: Props = $props();

  const id = $props.id();
  // "" is the stack itself, or the app when it has one container
  let at = $state("");
  let own = $derived(at ? value.services?.[at] : undefined);
  let edited = $derived<SecurityProfile>(at ? (own ?? { profile: "" }) : value);
  let options = $derived([
    ...(at ? [{ id: "", label: "The stack's", text: `As every other service: ${value.profile}.` }] : []),
    ...PROFILES.filter((p) => profiles.includes(p.id) || (at && was?.services?.[at]?.profile === p.id)),
  ]);
  let names = $derived(services && [...new Set([...services, ...Object.keys(value.services ?? {})])].sort());
  let sandboxed = $derived(!!was && (at ? ofService(was, at) : was).sandbox === "gvisor");
  let strict = $derived((edited.profile || value.profile) === "strict");

  function set(change: Partial<SecurityProfile>) {
    const next = { ...edited, ...change };
    if (!at) { value = { ...next, services: value.services }; return; }
    const { [at]: _, ...others } = value.services ?? {};
    const left = Object.entries(next).some(([, v]) => (Array.isArray(v) ? v.length : v));
    value = { ...value, services: left ? { ...others, [at]: next } : others };
  }
  const words = (s: string) => s.split(/[\s,]+/).filter(Boolean);
</script>

<div class="space-y-5">
  {#if names?.length}
    <div>
      <label class="label" for="{id}-at">Settings of</label>
      <select id="{id}-at" class="input" bind:value={at}>
        <option value="">Every service</option>
        {#each names as s (s)}<option value={s}>{s}{value.services?.[s] ? " (its own)" : ""}</option>{/each}
      </select>
    </div>
  {/if}
  {#key at}
    {#if options.length === 1}<p class="text-sm"><span class="font-medium">{options[0].label}.</span> <span class="text-muted-foreground">{options[0].text}</span></p>
    {:else}<Choice legend="Profile" {options} bind:value={() => edited.profile, (profile) => set({ profile })} />{/if}
    <div class="grid gap-4 sm:grid-cols-2">
      <div>
        <label class="label" for="{id}-user">Runs as</label>
        <input id="{id}-user" class="input font-mono" placeholder="The image's user" autocomplete="off" spellcheck="false" value={edited.user ?? ""} oninput={(e) => set({ user: e.currentTarget.value.trim() || undefined })} />
        <p class="hint">A name or number{strict ? ". Needed when the image runs as root" : ""}.</p>
      </div>
      <div>
        <label class="label" for="{id}-pids">Processes and threads</label>
        <input id="{id}-pids" class="input font-mono" type="number" min="1" placeholder={{ docker: "No limit", default: "2048", strict: "1024" }[edited.profile || value.profile || "docker"]} value={edited.pids ?? ""} oninput={(e) => set({ pids: Number(e.currentTarget.value) || undefined })} />
      </div>
      {#if strict}
        <div class="sm:col-span-2">
          <label class="label" for="{id}-writable">Directories it writes to</label>
          <textarea id="{id}-writable" class="input font-mono h-auto py-2" rows="3" placeholder="/run" spellcheck="false" value={(edited.writable ?? []).join("\n")} oninput={(e) => set({ writable: words(e.currentTarget.value) })}></textarea>
          <p class="hint">One per line, besides /tmp and its volumes. They're in memory: empty at each start, and they hide what the image has there.</p>
        </div>
      {/if}
      {#if edited.user === "root" || edited.cap_add?.length}
        <div class="sm:col-span-2">
          <label class="label" for="{id}-caps">Capabilities it keeps</label>
          <input id="{id}-caps" class="input font-mono" placeholder="CHOWN, SETUID, SETGID" autocomplete="off" spellcheck="false" value={(edited.cap_add ?? []).join(", ")} onchange={(e) => set({ cap_add: words(e.currentTarget.value.toUpperCase()) })} />
          <p class="hint">For an image that starts as root and switches user itself. Only ones Docker gives by default.</p>
        </div>
      {/if}
      <label class="sm:col-span-2 flex items-start gap-2.5 text-sm">
        <input type="checkbox" disabled={sandboxed} class="size-4 mt-0.5 accent-[rgb(var(--brass))]" checked={(edited.sandbox ?? (at ? value.sandbox : undefined)) === "gvisor"} onchange={(e) => set({ sandbox: e.currentTarget.checked ? "gvisor" : at && value.sandbox ? "none" : undefined })} />
        <span>Run it in gVisor<span class="block text-[13px] text-muted-foreground">With a kernel of its own, for code you don't trust. Slower on disk, and the node needs runsc.{sandboxed ? " Taking it out is for Configure." : ""}</span></span>
      </label>
    </div>
  {/key}
</div>
