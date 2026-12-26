import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { Toaster } from "sonner";
import { TooltipProvider } from "@/components/ui";
import { makeRouter } from "@/router";
import { StandbyGate } from "@/routes/standby";
import { ApiError } from "@/lib/api";
import { embed, withBase } from "@/lib/env";
import { postToParent } from "@/lib/embed";
import { applyTheme, getStoredTheme, useTheme } from "@/lib/theme";
import "./index.css";

applyTheme(getStoredTheme());

const qc = new QueryClient({
  defaultOptions: {
    queries: {
      retry: (n, e) => !(e instanceof ApiError && e.status < 500) && n < 2,
      refetchOnWindowFocus: true,
    },
  },
});

const router = makeRouter(qc);

window.addEventListener("easyims:unauthorized", () => {
  qc.setQueryData(["me"], null);
  if (embed) {
    // Embedded in EasyManager: it signs the person in again.
    postToParent({ type: "auth" });
    return;
  }
  router.navigate({
    href: withBase(`/login?next=${encodeURIComponent(location.pathname)}`),
  });
});

// Toasts follow the theme; they sit on the surface like EasyRMM's.
function ThemedToaster() {
  const [theme] = useTheme();
  return (
    <Toaster
      theme={theme}
      position="bottom-right"
      toastOptions={{
        classNames: {
          toast: "!rounded-lg !border-line !bg-surface !text-fg !shadow-lg",
          description: "!text-fg-muted",
        },
      }}
    />
  );
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <StandbyGate>
          <RouterProvider router={router} />
        </StandbyGate>
        <ThemedToaster />
      </TooltipProvider>
    </QueryClientProvider>
  </StrictMode>,
);
