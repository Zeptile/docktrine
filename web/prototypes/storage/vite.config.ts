// The storage prototype: the product's sidebar, parts and styles, with pages
// of its own and no API. "vite build" makes one file that opens by itself.
import { defineConfig, type Plugin } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import tailwindcss, { type Config } from "tailwindcss";
import autoprefixer from "autoprefixer";
import path from "path";
import tailwind from "../../tailwind.config.js";

const here = import.meta.dirname;
const web = path.resolve(here, "../..");

// Scripts and styles into the page: from a file, a browser loads no others
const oneFile = (): Plugin => ({
  name: "one-file",
  enforce: "post",
  generateBundle(_, bundle) {
    const page = bundle["index.html"];
    if (page?.type !== "asset") return;
    let html = String(page.source);
    for (const [name, f] of Object.entries(bundle)) {
      if (f.type === "chunk") html = html.replace(/<script type="module"[^>]*src="[^"]*"[^>]*><\/script>/, () => `<script type="module">${f.code.replaceAll("</script", "<\\/script")}</script>`);
      else if (name.endsWith(".css")) html = html.replace(/<link rel="stylesheet"[^>]*>/, () => `<style>${f.source}</style>`);
      else continue;
      delete bundle[name];
    }
    page.source = html;
  },
});

export default defineConfig({
  root: here,
  base: "./",
  publicDir: path.join(web, "public"),
  plugins: [svelte({ configFile: false }), oneFile()],
  resolve: { alias: { $lib: path.join(web, "src/lib") } },
  css: { postcss: { plugins: [tailwindcss({ ...(tailwind as Config), content: [`${web}/src/**/*.{svelte,ts}`, `${here}/*.{svelte,ts}`, `${here}/{pages,ui}/*.svelte`] }), autoprefixer()] } },
  build: { outDir: path.join(here, "dist"), emptyOutDir: true, copyPublicDir: false, assetsInlineLimit: 1e8, cssCodeSplit: false, modulePreload: false, rollupOptions: { output: { inlineDynamicImports: true } } },
  server: { port: 5181, fs: { allow: [web] } },
});
