// Markdown and syntax highlighting for the docs. Imported on demand, so the
// rest of the app doesn't load them.
import { marked } from "marked";
import hljs from "highlight.js/lib/core";
import bash from "highlight.js/lib/languages/bash";
import yaml from "highlight.js/lib/languages/yaml";
import json from "highlight.js/lib/languages/json";
import ini from "highlight.js/lib/languages/ini";
import dockerfile from "highlight.js/lib/languages/dockerfile";
import go from "highlight.js/lib/languages/go";
import javascript from "highlight.js/lib/languages/javascript";
import typescript from "highlight.js/lib/languages/typescript";
import powershell from "highlight.js/lib/languages/powershell";
import python from "highlight.js/lib/languages/python";
import xml from "highlight.js/lib/languages/xml";
import { esc, resolveLink, slugger, type Guide } from "./docs";

for (const [name, lang] of Object.entries({ bash, yaml, json, ini, dockerfile, go, javascript, typescript, powershell, python, xml })) {
  hljs.registerLanguage(name, lang);
}
const ALIASES: Record<string, string> = {
  sh: "bash", shell: "bash", console: "bash", zsh: "bash", yml: "yaml", env: "ini", dotenv: "ini", toml: "ini",
  js: "javascript", ts: "typescript", ps1: "powershell", pwsh: "powershell", py: "python", html: "xml",
};

export function highlight(text: string, lang = ""): string {
  const l = ALIASES[lang] || lang;
  if (l && hljs.getLanguage(l)) return hljs.highlight(text, { language: l, ignoreIllegals: true }).value;
  return esc(text);
}

const COPY = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>';

// A copyable code block; Docs.svelte handles the copy button's clicks
export function codeHTML(text: string, lang = ""): string {
  const label = lang && !["text", "plaintext"].includes(lang) ? `<span class="lang">${esc(lang)}</span>` : "";
  return `<div class="doc-code" data-copy="${esc(text)}">${label}<pre><code>${highlight(text, lang)}</code></pre><button class="copy" type="button" aria-label="Copy" title="Copy">${COPY}</button></div>`;
}

// The guides say docktrine.example.com; here, every snippet and sentence
// names the address this Docktrine is actually reached at
export function withHost(md: string, origin = location.origin): string {
  const host = new URL(origin).host;
  return md.replace(/https?:\/\/docktrine\.example\.com/g, origin).replace(/docktrine\.example\.com/g, host);
}

// A guide as HTML ready for the page: GitHub-style heading ids with anchors,
// links that work here, pictures that follow the app's theme and copyable,
// highlighted code
export function renderGuide(md: string, doc: Guide): HTMLElement {
  const div = document.createElement("div");
  div.innerHTML = marked.parse(withHost(md), { gfm: true, async: false });
  const slug = slugger();
  div.querySelectorAll("h1, h2, h3, h4").forEach((h) => {
    h.id = slug(h.textContent ?? "");
    if (h.tagName !== "H1")
      h.insertAdjacentHTML("afterbegin", `<a class="anchor" href="#/docs/${doc.slug}/${h.id}" aria-hidden="true" tabindex="-1">#</a>`);
  });
  div.querySelectorAll<HTMLAnchorElement>("a[href]").forEach((a) => {
    if (a.classList.contains("anchor")) return;
    const r = resolveLink(a.getAttribute("href")!, doc);
    a.setAttribute("href", r.href);
    if (r.external) {
      a.target = "_blank";
      a.rel = "noopener";
    }
  });
  // GitHub's light/dark <picture> pairs follow the app's theme instead
  div.querySelectorAll("picture").forEach((pic) => {
    const dark = pic.querySelector('source[media*="dark"]');
    const img = pic.querySelector("img");
    if (!dark || !img) return;
    const d = img.cloneNode() as HTMLImageElement;
    d.setAttribute("src", dark.getAttribute("srcset") ?? "");
    d.alt = "";
    img.classList.add("theme-img-light");
    d.classList.add("theme-img-dark");
    pic.replaceWith(img, d);
  });
  div.querySelectorAll<HTMLImageElement>("img[src]").forEach((img) => {
    const src = img.getAttribute("src")!;
    if (!/^[a-z]+:/i.test(src)) img.src = "/api/docs" + new URL(src, `https://x/${doc.path}`).pathname;
    img.loading = "lazy";
  });
  div.querySelectorAll("pre > code").forEach((code) => {
    const lang = code.className.match(/language-(\S+)/)?.[1] ?? "";
    const tmp = document.createElement("div");
    tmp.innerHTML = codeHTML(code.textContent ?? "", lang);
    code.parentElement!.replaceWith(tmp.firstElementChild!);
  });
  div.querySelectorAll("table").forEach((t) => {
    const w = document.createElement("div");
    w.className = "table-wrap";
    t.replaceWith(w);
    w.append(t);
  });
  return div;
}
