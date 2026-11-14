import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// During development (`npm run dev`) API and WebSocket calls are proxied to a
// broker running on localhost:8080.
export default defineConfig({
  plugins: [react()],
  build: { outDir: "dist", emptyOutDir: true, sourcemap: false, chunkSizeWarningLimit: 800 },
  server: {
    proxy: {
      "/api": { target: "http://localhost:8080", ws: true, changeOrigin: false },
      "/healthz": "http://localhost:8080",
    },
  },
});
