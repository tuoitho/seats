import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// In development the Go API runs on :8080; the proxy keeps the browser on a
// single origin, matching production where Go serves both the API and the SPA.
export default defineConfig({
  plugins: [react()],
  server: {
    proxy: {
      "/api": "http://localhost:8080",
    },
  },
});
