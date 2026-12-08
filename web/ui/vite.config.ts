import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "node:path";
import { panelMock } from "./dev/mock-plugin";

// hxoad gives index.html a relative <base> per path; the dev server runs at the root.
const devBase: Plugin = { name: "dev-base", apply: "serve", transformIndexHtml: (html) => html.replace("<head>", '<head>\n    <base href="/" />') };

// The build lands in ../static, which hxoad embeds (web/embed.go). HXOA_MOCK=1 npm run dev serves fixtures (dev/).
// Asset URLs stay relative so the panel also works under a proxy prefix; the <base> anchors them on deep paths.
export default defineConfig({
  plugins: [react(), tailwindcss(), panelMock(), devBase],
  resolve: { alias: { "@": path.resolve(__dirname, "src") } },
  base: "./",
  build: { outDir: "../static", emptyOutDir: true, chunkSizeWarningLimit: 800 },
  server: { proxy: { "/api": "http://127.0.0.1:7071" } },
});
