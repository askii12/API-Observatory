import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// The dev server proxies the API, so the browser sees one origin, as behind
// nginx in production (ADR-0007). From the node container the API on the
// host is host.docker.internal.
const apiTarget = process.env.API_PROXY_TARGET ?? "http://host.docker.internal:8080";

export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      "/api": apiTarget,
      "/healthz": apiTarget,
    },
  },
  build: {
    // No inline scripts or styles, so the CSP can stay default-src 'self'.
    assetsInlineLimit: 0,
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test-setup.ts"],
  },
});
