<script lang="ts">
  import { tick } from "svelte";
  import { apiPath, curlFor, fields, groupEndpoints, loadSpec, typeLabel, type Endpoint, type Field, type Spec } from "$lib/docs";
  import { ChevronRight, FileText } from "lucide-svelte";

  let {
    anchor,
    tags = $bindable([]),
  }: { anchor?: string; tags?: { tag: string; label: string; count: number }[] } = $props();

  let spec = $state<Spec>();
  let codeHTML = $state<(text: string, lang?: string) => string>();
  let failed = $state(false);
  let query = $state("");
  let open = $state<Record<string, boolean>>({});

  // Examples point at this very server
  const origin = window.location.origin;

  let groups = $derived(spec ? groupEndpoints(spec) : []);
  let total = $derived(groups.reduce((n, g) => n + g.ops.length, 0));
  let terms = $derived(query.toLowerCase().split(/\s+/).filter(Boolean));
  let shown = $derived(
    groups
      .map((g) => ({ ...g, ops: g.ops.filter((e) => terms.every((t) => haystack(e).includes(t) || g.tag.includes(t))) }))
      .filter((g) => g.ops.length),
  );
  let allOpen = $derived(shown.length > 0 && shown.every((g) => g.ops.every((e) => open[e.id])));

  function haystack(e: Endpoint) {
    return `${e.method} ${apiPath(e.path)} ${e.op.summary ?? ""} ${e.op.description ?? ""}`.toLowerCase();
  }

  $effect(() => {
    Promise.all([loadSpec(), import("$lib/markdown")]).then(
      async ([s, m]) => {
        spec = s;
        codeHTML = m.codeHTML;
        tags = groupEndpoints(s).map((g) => ({ tag: g.tag, label: g.label, count: g.ops.length }));
        await tick();
        go(anchor, true);
      },
      () => (failed = true),
    );
  });

  // Following a link to an endpoint opens it
  let last: string | undefined;
  $effect(() => {
    const a = anchor;
    if (spec && a !== last) go(a);
  });

  async function go(id: string | undefined, fresh = false) {
    last = id;
    if (!id) {
      if (fresh) window.scrollTo(0, 0);
      return;
    }
    if (!id.startsWith("tag-")) open[id] = true;
    await tick();
    const el = document.getElementById(id);
    if (!el) return;
    el.scrollIntoView({ behavior: fresh ? "auto" : "smooth", block: "start" });
    el.classList.remove("flash");
    void el.offsetWidth;
    el.classList.add("flash");
  }

  function toggle(e: Endpoint, ev: Event) {
    const isOpen = (ev.currentTarget as HTMLDetailsElement).open;
    open[e.id] = isOpen;
    // A link to the endpoint, without scrolling or another history entry
    if (isOpen) {
      last = e.id;
      history.replaceState(history.state, "", `#/docs/api/${e.id}`);
    }
  }

  function expandAll() {
    const to = !allOpen;
    for (const g of shown) for (const e of g.ops) open[e.id] = to;
  }

  const code = (text: string, lang = "") => codeHTML?.(text, lang) ?? "";
  const authExample = `curl ${origin}/api/apps \\\n  -H "X-API-Key: $DOCKTRINE_API_KEY"`;
</script>

{#snippet fieldTable(list: Field[])}
  <table>
    <thead><tr><th>Field</th><th>Type</th><th>Description</th></tr></thead>
    <tbody>
      {#each list as f}
        <tr>
          <td>{f.name}{#if f.required}<span class="req">required</span>{/if}</td>
          <td><span class="type">{f.type}</span></td>
          <td>
            {f.description}
            {#if f.nested}
              <details class="nested">
                <summary>Fields of {f.nested.label}</summary>
                {@render fieldTable(f.nested.fields)}
              </details>
            {/if}
          </td>
        </tr>
      {/each}
    </tbody>
  </table>
{/snippet}

{#snippet endpoint(s: Spec, e: Endpoint)}
  {@const params = (e.op.parameters ?? []).filter((p) => p.in !== "body")}
  {@const body = (e.op.parameters ?? []).find((p) => p.in === "body")}
  {@const resps = Object.entries(e.op.responses ?? {})}
  {@const ok = resps.find(([c]) => c.startsWith("2"))?.[1]}
  {@const bodyFields = body ? fields(s, body.schema ?? {}) : []}
  <details class="riveted api-op" id={e.id} open={open[e.id]} ontoggle={(ev) => toggle(e, ev)}>
    <summary>
      <span class="method m-{e.method}">{e.method.toUpperCase()}</span>
      <span class="path">{@html apiPath(e.path).replace(/[&<>]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;" })[c]!).replace(/\{(\w+)\}/g, "<b>{$1}</b>")}</span>
      <span class="sum">{e.op.summary ?? ""}</span>
      <ChevronRight class="chev w-4 h-4" />
    </summary>
    {#if open[e.id]}
      <div class="api-op-body">
        <div class="min-w-0">
          {#if e.op.description || e.op.summary}<p class="mb-1.5">{e.op.description || e.op.summary}</p>{/if}
          {#if params.length}
            <h5>Parameters</h5>
            <table>
              <tbody>
                {#each params as p}
                  <tr>
                    <td>{p.name}{#if p.required}<span class="req">required</span>{/if}<div class="where">{p.in}</div></td>
                    <td><span class="type">{typeLabel(p)}</span></td>
                    <td>{p.description ?? ""}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          {/if}
          {#if body}
            <h5>Request body {#if body.schema?.$ref}<span class="schema-name">{typeLabel(body.schema)}</span>{/if}</h5>
            {#if bodyFields.length}{@render fieldTable(bodyFields)}{:else}<p class="schema-name">{body.description || typeLabel(body.schema)}</p>{/if}
          {/if}
          {#if ok?.schema && (ok.schema.$ref || ok.schema.items)}
            {@const out = fields(s, ok.schema)}
            <h5>Returns <span class="schema-name">{typeLabel(ok.schema)}</span></h5>
            {#if out.length}{@render fieldTable(out)}{/if}
          {/if}
        </div>
        <div class="min-w-0">
          <h5>Example</h5>
          {@html code(curlFor(s, e, origin), "bash")}
          <h5>Responses</h5>
          <div class="flex gap-1.5 flex-wrap">
            {#each resps as [c, r]}
              <span class="status {c.startsWith('2') ? 'ok' : 'err'}" title={r.description ?? ""}>{c} {r.description ?? ""}</span>
            {/each}
          </div>
        </div>
      </div>
    {/if}
  </details>
{/snippet}

<p class="eyebrow mb-3">Reference</p>
{#if failed}
  <p class="py-16 text-muted-foreground">Couldn't load the API reference. Try reloading the page.</p>
{:else if !spec}
  <p class="flex items-center gap-3 py-16 text-muted-foreground"><span class="light light-deploying"></span> Loading the API reference…</p>
{:else}
  <div class="doc-prose">
    <h1>API reference</h1>
    <p>
      Everything the web UI and the CLI do goes through this HTTP API: {total} endpoints, all JSON. Anything you can click,
      you can script. The examples below use this server's address.
    </p>
  </div>
  <div class="grid grid-cols-1 md:grid-cols-2 gap-4 mt-6 max-w-[61rem]">
    <div class="riveted px-5 py-4">
      <h3 class="section-title mb-1">Authenticate</h3>
      <p class="text-sm text-muted-foreground">
        Send an API key from your <a class="text-link hover:underline" href="#/account">Account page</a> (or
        <code>docktrine keys create</code>) in <code>X-API-Key</code>, or as <code>Authorization: Bearer</code>. A key acts
        with its owner's <a class="text-link hover:underline" href="#/docs/access">access</a>.
      </p>
      <div class="mt-3">{@html code(authExample, "bash")}</div>
    </div>
    <div class="riveted px-5 py-4">
      <h3 class="section-title mb-1">Long-running work</h3>
      <p class="text-sm text-muted-foreground">
        Deploys, rollbacks, updates and backups return at once with an ID and carry on in the background. Poll
        <code>GET /api/deployments/&lbrace;id&rbrace;</code> until it succeeds or fails.
      </p>
      <p class="text-sm text-muted-foreground mt-2.5">
        Prefer an assistant? The same actions are tools on the <a class="text-link hover:underline" href="#/docs/mcp">MCP server</a>.
      </p>
    </div>
  </div>

  <div class="flex gap-2.5 items-center mt-7 max-w-[61rem]">
    <input class="input flex-1" type="search" bind:value={query} placeholder="Filter endpoints: deploy, secrets, POST /api/apps…" aria-label="Filter endpoints" />
    <button class="h-10 px-3.5 rounded-md border border-input bg-card text-sm font-medium hover:border-brass whitespace-nowrap" onclick={expandAll}>
      {allOpen ? "Collapse all" : "Expand all"}
    </button>
  </div>

  {#each shown as g (g.tag)}
    <section class="api-tag" id="tag-{g.tag}">
      <h2>{g.label} <small>{g.ops.length} endpoint{g.ops.length > 1 ? "s" : ""}</small></h2>
      <p>{g.blurb}</p>
      {#each g.ops as e (e.id)}
        {@render endpoint(spec, e)}
      {/each}
    </section>
  {:else}
    <p class="py-10 text-muted-foreground">No endpoint matches that.</p>
  {/each}

  <p class="mt-10 inline-flex items-center gap-1.5 text-[13px] text-muted-foreground">
    <FileText class="w-3.5 h-3.5" /> Generated from this server's
    <a class="text-link hover:underline" href="/api/swagger/" target="_blank" rel="noopener">OpenAPI spec</a>, where you can also try each endpoint.
  </p>
{/if}
