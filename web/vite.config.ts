import { defineConfig } from "vitest/config";
import { playwright } from "@vitest/browser-playwright";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "node:path";

const chromiumPath = process.env.CHROME;

export default defineConfig({
  base: "/static/",
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
  build: {
    outDir: path.resolve(__dirname, "../server/internal/api/static"),
    emptyOutDir: true,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return;
          if (id.includes("elkjs") || id.includes("cytoscape-elk")) return "layout-elk";
          if (id.includes("klayjs") || id.includes("cytoscape-klay")) return "layout-klay";
          if (id.includes("cytoscape-dagre") || id.includes("/dagre/") || id.includes("/graphlib/") || id.includes("/lodash/")) {
            return "layout-dagre";
          }
          if (id.includes("/cytoscape/")) return "cytoscape";
          if (id.includes("/react/") || id.includes("/react-dom/") || id.includes("react-router")) {
            return "react-vendor";
          }
        },
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      "/api": "http://127.0.0.1:8000",
    },
  },
  test: {
    include: ["src/**/*.test.{ts,tsx}"],
    setupFiles: ["src/test-setup.ts"],
    browser: {
      enabled: true,
      headless: true,
      instances: [{ browser: "chromium" }],
      provider: playwright(chromiumPath ? { launchOptions: { executablePath: chromiumPath } } : {}),
    },
  },
});
