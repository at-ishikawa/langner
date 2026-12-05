import { defineConfig, configDefaults } from "vitest/config";
import react from "@vitejs/plugin-react";
import path from "path";

export default defineConfig({
  plugins: [react()],
  test: {
    environment: "jsdom",
    // The page tests drive whole sessions with user-event (typing, clicking
    // through rounds). Alone each takes well under a second, but a full run
    // executes every file in parallel and a CPU-bound test can pass the 5s
    // default; 20s keeps a slow run from failing a correct test.
    testTimeout: 20_000,
    setupFiles: ["./vitest.setup.ts"],
    // e2e/** holds Playwright BDD sources; .features-gen/** holds the specs
    // bddgen generates from them. Both use @playwright/test and must never be
    // run by vitest.
    exclude: [...configDefaults.exclude, "e2e/**", ".features-gen/**"],
    coverage: {
      provider: "v8",
      include: ["src/**/*.{ts,tsx}"],
      exclude: ["src/**/*.test.{ts,tsx}", "src/gen-protos/**"],
    },
  },
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
});
