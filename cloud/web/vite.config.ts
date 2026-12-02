import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "node:path";

// Output goes straight into the Go embed root (internal/cloud/webdist, //go:embed all:webdist).
export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { "@": path.resolve(import.meta.dirname, "./src") },
  },
  build: {
    outDir: "../../internal/cloud/webdist",
    emptyOutDir: true,
    assetsDir: "assets",
    // CSP: script-src 'self' only, so no inline module preload polyfill.
    modulePreload: { polyfill: false },
    // CSP: font-src/img-src 'self' only, so never inline assets as data: URIs.
    assetsInlineLimit: 0,
    chunkSizeWarningLimit: 900,
  },
  server: {
    proxy: {
      "/api": { target: process.env.MEMTWIG_CLOUD_DEV_API ?? "http://localhost:18091", changeOrigin: false },
    },
  },
});
