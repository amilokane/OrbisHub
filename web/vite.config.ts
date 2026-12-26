import tailwind from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
const target = "http://127.0.0.1:8080";
export default defineConfig({
  base: "./",
  plugins: [react(), tailwind()],
  server: {
    proxy: {
      "/api": target,
      "/ws": { target, ws: true },
      "^/sub/": {
        target,
        bypass: (req) =>
          req.headers.accept?.includes("text/html") &&
          !req.url?.includes("download=1")
            ? "/index.html"
            : undefined,
      },
      "/healthz": target,
    },
  },
  build: {
    outDir: "dist",
    rollupOptions: {
      output: {
        manualChunks(id) {
          const name = id.split("/node_modules/").pop()?.split("/");
          if (!name || !id.includes("/node_modules/")) return;
          const pkg = name[0].startsWith("@")
            ? name.slice(0, 2).join("/")
            : name[0];
          if (
            [
              "react",
              "react-dom",
              "react-is",
              "react-router",
              "react-router-dom",
              "scheduler",
              "use-sync-external-store",
            ].includes(pkg)
          )
            return "vendor-react";
          if (pkg.startsWith("@tanstack/")) return "vendor-query";
          if (["react-hook-form", "@hookform/resolvers", "zod"].includes(pkg))
            return "vendor-forms";
          if (["lucide-react", "sonner"].includes(pkg)) return "vendor-ui";
          if (pkg.startsWith("i18next") || pkg === "react-i18next")
            return "vendor-i18n";
        },
      },
    },
  },
});
