import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "node:path";
import { panelMock } from "./dev/mock-plugin";

// The build lands in ../static, which hxoad embeds (web/embed.go). HXOA_MOCK=1 npm run dev serves fixtures (dev/).
export default defineConfig({
  plugins: [react(), tailwindcss(), panelMock()],
  resolve: { alias: { "@": path.resolve(__dirname, "src") } },
  base: "./",
  build: { outDir: "../static", emptyOutDir: true, chunkSizeWarningLimit: 800 },
  server: { proxy: { "/api": "http://127.0.0.1:7071" } },
});
