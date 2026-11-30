import { fileURLToPath, URL } from "node:url";
import process from "node:process";

import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import yaml from "@modyfi/vite-plugin-yaml";

const backendTarget = process.env.TAO_DEV_PROXY_TARGET || "http://127.0.0.1:8023";

export default defineConfig({
  plugins: [react(), yaml()],
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  server: {
    port: 18023,
    open: true,
    proxy: {
      "/svr": {
        target: backendTarget,
        changeOrigin: true,
      },
    },
  },
  build: {
    outDir: "dist",
    // Static output only: the Go service serves dist/ directly.
    target: "es2022",
  },
  test: {
    include: ["test/**/*.test.{js,ts}"],
    environment: "node",
  },
});
