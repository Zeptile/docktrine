// The prototype on its own: the product's parts, styles and sidebar, with a
// navigation that has Databases in it and an API that isn't there.
import { defineConfig } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import autoprefixer from "autoprefixer";
import tailwindcss from "tailwindcss";
import path from "path";
import base from "../../tailwind.config.js";

const here = import.meta.dirname;
const web = path.resolve(here, "../..");

export default defineConfig({
  root: here,
  publicDir: path.join(web, "public"),
  plugins: [svelte({ configFile: false })],
  resolve: {
    alias: [
      { find: /^\$lib\/nav$/, replacement: path.join(here, "nav.ts") },
      { find: "$lib", replacement: path.join(web, "src/lib") },
    ],
  },
  css: {
    postcss: {
      plugins: [
        tailwindcss({ ...base, content: [path.join(web, "src/**/*.{svelte,ts}"), path.join(here, "**/*.{svelte,ts}")] }),
        autoprefixer(),
      ],
    },
  },
  server: { port: 5179, fs: { allow: [web] } },
});
