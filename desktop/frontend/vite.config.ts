import { fileURLToPath, URL } from "node:url"
import { defineConfig } from "vitest/config"
import react from "@vitejs/plugin-react"
import tailwind from "@tailwindcss/vite"
import wails from "@wailsio/runtime/plugins/vite"

const local = (path: string) => fileURLToPath(new URL(path, import.meta.url))
export default defineConfig(({ command, mode }) => ({
  plugins: [react(), tailwind(), ...(mode === "e2e" || mode === "test" ? [] : [wails("./bindings")])],
  resolve: {
    alias: {
      ...(command === "serve" && mode === "e2e" ? { "@/bridge": local("./e2e/bridge.ts") } : {}),
      "@": local("./src"),
      "@bindings": local("./bindings"),
    },
  },
  server: { host: "127.0.0.1", port: 9245, strictPort: true },
  build: {
    target: "es2022",
    emptyOutDir: true,
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            {
              name: "react",
              test: /[\\/]node_modules[\\/](react|react-dom|react-router|scheduler)[\\/]/,
              priority: 40,
            },
            {
              name: "ui",
              test: /[\\/]node_modules[\\/](@radix-ui|radix-ui|@floating-ui|lucide-react|@gravity-ui|sonner)[\\/]/,
              priority: 30,
            },
            {
              name: "forms",
              test: /[\\/]node_modules[\\/](react-hook-form|@hookform|zod)[\\/]/,
              priority: 20,
            },
            {
              name: "data",
              test: /[\\/]node_modules[\\/](@tanstack|date-fns|i18next|react-i18next)[\\/]/,
              priority: 10,
            },
          ],
        },
      },
    },
  },
  test: { environment: "jsdom", include: ["src/**/*.test.{ts,tsx}"] },
}))
