<script lang="ts">
  // Findings, as the API sorts them: exploited first, then by EPSS, then
  // severity. With showEnv, each row names its environment.
  import type { Finding } from "$lib/api";
  import { sevClass, epss } from "./util";
  import AppIcon from "../ui/AppIcon.svelte";

  let { findings, showEnv = false }: { findings: (Finding & { app?: string; env?: string })[]; showEnv?: boolean } = $props();
</script>

<div class="riveted overflow-x-auto relative">
  <table class="w-full text-[13px]" data-testid="findings">
    <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
      <tr class="border-b">
        <th class="font-medium px-4 py-2.5">Vulnerability</th>
        {#if showEnv}<th class="font-medium px-3 py-2.5">Environment</th>{/if}
        <th class="font-medium px-3 py-2.5">Package</th>
        <th class="font-medium px-3 py-2.5">Fix</th>
        <th class="font-medium px-3 py-2.5">Exploitation</th>
        <th class="font-medium px-3 py-2.5">Virtual patch</th>
      </tr>
    </thead>
    <tbody>
      {#each findings as f (f.vuln_id + f.pkg_name + f.installed_version + (f.app ?? "") + (f.env ?? ""))}
        <tr class="border-b last:border-0 align-top" data-testid="finding" data-vuln={f.vuln_id}>
          <td class="px-4 py-2">
            <span class="font-semibold text-[11px] tracking-wide {sevClass[f.severity] ?? ''}">{f.severity}</span>
            {#if f.url}<a href={f.url} target="_blank" rel="noopener noreferrer" class="text-link hover:underline font-mono ml-1">{f.vuln_id}</a>{:else}<span class="font-mono ml-1">{f.vuln_id}</span>{/if}
            {#if f.title}<span class="block text-[12px] text-muted-foreground max-w-xs truncate" title={f.title}>{f.title}</span>{/if}
            {#if f.accepted}<span class="block text-[12px] text-warning" title="Accepted by {f.accepted.accepted_by}: {f.accepted.reason}" data-testid="finding-accepted">Risk accepted until {new Date(f.accepted.expires_at).toLocaleDateString()}</span>{/if}
          </td>
          {#if showEnv}
            <td class="px-3 py-2 whitespace-nowrap"><a class="text-link hover:underline" href="#/apps/{encodeURIComponent(f.app ?? '')}/{encodeURIComponent(f.env ?? '')}/vulnerabilities"><AppIcon app="{f.app}/{f.env}" class="inline size-4 -mt-0.5 mr-1.5 text-brass" />{f.app}/{f.env}</a></td>
          {/if}
          <td class="px-3 py-2 max-w-56 break-all">
            <span class="font-mono">{f.pkg_name}</span> <span class="text-muted-foreground font-mono">{f.installed_version}</span>
            <span class="block text-[12px] text-muted-foreground">{f.services?.length ? f.services.join(", ") : f.images.join(", ")}</span>
          </td>
          <td class="px-3 py-2 font-mono max-w-40">{#if f.fixed_version}{f.fixed_version.split(", ").join(" · ")}{:else}<span class="text-muted-foreground font-sans">none yet</span>{/if}</td>
          <td class="px-3 py-2 whitespace-nowrap">
            {#if f.kev}<span class="font-semibold text-destructive" title="In CISA's Known Exploited Vulnerabilities catalog since {f.kev.added}">Exploited</span>{#if f.kev.ransomware}<span class="block text-[12px] text-destructive">ransomware</span>{/if}{/if}
            {#if f.epss}<span class="block text-[12px] text-muted-foreground" title="EPSS: the probability of exploitation in the next 30 days">EPSS {epss(f.epss)}</span>{/if}
          </td>
          <td class="px-3 py-2 whitespace-nowrap">{#if f.patch}<span class="text-success">{f.patch}</span>{:else}<span class="text-muted-foreground">—</span>{/if}</td>
        </tr>
      {/each}
    </tbody>
  </table>
</div>
