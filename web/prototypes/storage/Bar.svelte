<script lang="ts">
  // The prototype's own controls, which the product doesn't have
  import { theme } from "$lib/theme";
  import { Moon, Smartphone, Sun, X } from "lucide-svelte";
  import { INSTALLS } from "./data";
  import { which } from "./store.svelte";
  let { hash }: { hash: string } = $props();

  let phone = $state("");
  const dark = () => document.documentElement.classList.contains("dark");
  function pick(id: string) {
    const url = new URL(location.href);
    url.searchParams.set("install", id);
    location.href = url.href;
  }
  function show() {
    const url = new URL(location.href);
    url.searchParams.set("frame", "1");
    phone = phone ? "" : url.href;
  }
  const button = "h-8 px-2.5 inline-flex items-center gap-1.5 rounded-md hover:bg-white/10";
</script>

<aside aria-label="Prototype" class="fixed bottom-0 inset-x-0 z-50 bg-iron text-iron-foreground border-t-2 border-brass px-3 sm:px-4 py-1.5 flex items-center gap-2 text-[13px]">
  <span class="hidden sm:block smallcaps !text-iron-muted">Prototype, made-up data</span>
  <select aria-label="Install to show" class="select-on-iron h-8 min-w-0 pl-2.5 pr-7 rounded-md bg-white/10 border-0" value={which} onchange={(e) => pick(e.currentTarget.value)}>
    {#each INSTALLS as i (i.id)}<option class="text-black" value={i.id}>{i.label}</option>{/each}
  </select>
  <button class="{button} ml-auto" onclick={() => { theme.set(dark() ? "light" : "dark"); if (phone) { const p = phone; phone = ""; setTimeout(() => (phone = p)); } }}><Sun class="size-4 hidden dark:block" /><Moon class="size-4 dark:hidden" /><span class="hidden sm:inline dark:hidden">Dark</span><span class="hidden dark:sm:inline">Light</span></button>
  <button class="{button} hidden sm:inline-flex" onclick={show} aria-pressed={!!phone}>{#if phone}<X class="size-4" /> Close the phone{:else}<Smartphone class="size-4" /> Phone{/if}</button>
</aside>
{#if phone}
  <div class="fixed inset-x-0 top-0 bottom-12 z-40 grid place-items-center bg-[rgb(var(--terminal)/0.75)]" data-hash={hash}>
    <iframe title="At a phone's width" src={phone} class="w-[390px] h-[min(844px,calc(100vh-5rem))] rounded-lg border-4 border-iron bg-background"></iframe>
  </div>
{/if}
