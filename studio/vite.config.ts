import { defineConfig, type ProxyOptions } from "vite";

const bridge = process.env.VILOX_UI_BRIDGE;

function bridgeProxy(target: string): ProxyOptions {
  return {
    target,
    changeOrigin: true,
    configure(proxy) {
      proxy.on("proxyReq", request => request.setHeader("Origin", target));
    },
  };
}

export default defineConfig({
  clearScreen: false,
  server: {
    strictPort: true,
    host: "127.0.0.1",
    port: 5123,
    proxy: bridge
      ? {
          "/__vilox": bridgeProxy(bridge),
          "/v1/events": bridgeProxy(bridge),
          "/v1/files": bridgeProxy(bridge),
          "/v1/screen": bridgeProxy(bridge),
        }
      : undefined,
  },
  build: { target: "es2022", outDir: "dist" },
});
