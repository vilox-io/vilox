import { defineConfig } from "vite";

export default defineConfig({
  root: import.meta.dirname,
  esbuild: { jsx: "automatic" },
  server: { port: 5133, strictPort: true },
});
