import { defineConfig } from "vite";
export default defineConfig({
  clearScreen: false,
  server: {
    strictPort: true,
    host: "127.0.0.1",
    port: 5123,
    proxy: process.env.VILOX_UI_BRIDGE
      ? {
          "/__vilox": {
            target: process.env.VILOX_UI_BRIDGE,
            changeOrigin: false,
            rewrite: (path) => path.replace(/^\/__vilox/, ""),
          },
        }
      : undefined,
  },
  build: { target: "es2022", outDir: "dist" },
});
