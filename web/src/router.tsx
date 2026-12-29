import { lazy, Suspense } from "react";
import {
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  redirect,
} from "@tanstack/react-router";
import type { QueryClient } from "@tanstack/react-query";
import { AppShell } from "@/components/layout/AppShell";
import { Spinner } from "@/components/ui";
import { fetchMe, meKey } from "@/lib/auth";
import { api } from "@/lib/api";
import { base, embed } from "@/lib/env";
import { postToParent } from "@/lib/embed";
import { LoginPage } from "@/routes/login";
import { SetupPage } from "@/routes/setup";
import { OwnerPage } from "@/routes/owner";
import { EmbedAuthPage } from "@/routes/embed-auth";
import { SecuritySetupPage } from "@/routes/security-setup";
import { OverviewPage } from "@/routes/overview";
import { ServicesPage } from "@/routes/services";
import { LogsPage, validateLogsSearch } from "@/routes/logs";
import { ConfigIndexPage } from "@/routes/config-index";
import { JobsPage, JobPage } from "@/routes/jobs";
import { AuditPage } from "@/routes/audit";
import { UsersPage } from "@/routes/users";
import { ProfilePage } from "@/routes/profile";
import { SecretsPage } from "@/routes/secrets";
import { IMSSetupPage } from "@/routes/ims-setup";
import { PSTNPage, validatePSTNSearch } from "@/routes/pstn";
import { SMSPage, validateSMSSearch } from "@/routes/sms";
import { MMSPage, validateMMSSearch } from "@/routes/mms";
import { MMTelPage, validateMMTelSearch } from "@/routes/mmtel";
import { TestPhonePage, validateTestPhoneSearch } from "@/routes/testphone";
import { WiFiPage } from "@/routes/wifi";
import { validateWiFiSearch } from "@/lib/wifipage";
import { ChargingPage, validateChargingSearch } from "@/routes/charging";
import { CallsPage, validateCallsSearch } from "@/routes/calls";
import { SubscribersPage } from "@/routes/subscribers";
import { NetworkPage } from "@/routes/network";
import { validateNetworkSearch } from "@/lib/networktabs";
import { validateTraceSearch } from "@/lib/tracesearch";
import { HealthPage } from "@/routes/health";
import { AlertsPage, validateAlertsSearch } from "@/routes/alerts";
import { DashboardsPage } from "@/routes/dashboards";
import { PacketCorePage } from "@/routes/packet-core";
import { SystemPage, validateSystemSearch } from "@/routes/system";
import { HAPage } from "@/routes/ha";
import { DNSPage, validateDNSSearch } from "@/routes/dns";
import { validateHASearch } from "@/lib/hapage";
import { RestorePage } from "@/components/backup/RestoreProgress";
import { SubscriberDetailPage } from "@/routes/subscriber-detail";

// The component workspace pulls in Monaco; load it on demand.
const ComponentPage = lazy(() =>
  import("@/routes/component").then((m) => ({ default: m.ComponentPage })),
);

// The SIP trace pages carry the explanation knowledge base; load on demand.
const TracePage = lazy(() =>
  import("@/routes/trace").then((m) => ({ default: m.TracePage })),
);
const TraceDetailPage = lazy(() =>
  import("@/routes/trace-detail").then((m) => ({
    default: m.TraceDetailPage,
  })),
);

// The built-in documentation carries its pages and diagrams; load on demand.
const DocsPage = lazy(() =>
  import("@/routes/docs").then((m) => ({ default: m.DocsPage })),
);

// The API reference reads the live OpenAPI document and bundles the
// try-it console's JSON editor; load on demand.
const ApiDocsPage = lazy(() =>
  import("@/routes/api-docs").then((m) => ({ default: m.ApiDocsPage })),
);
const ApiOperationPage = lazy(() =>
  import("@/routes/api-docs").then((m) => ({ default: m.ApiOperationPage })),
);

export function makeRouter(qc: QueryClient) {
  const root = createRootRoute({ component: () => <Outlet /> });

  const login = createRoute({
    getParentRoute: () => root,
    path: "/login",
    component: LoginPage,
    validateSearch: (s: Record<string, unknown>): { next?: string } =>
      typeof s.next === "string" ? { next: s.next } : {},
  });
  const setup = createRoute({
    getParentRoute: () => root,
    path: "/setup",
    component: SetupPage,
  });
  // A full restore's progress: no sign-in (the restore ends every session).
  const restore = createRoute({
    getParentRoute: () => root,
    path: "/restore",
    component: RestorePage,
  });
  // Embedded and not signed in: EasyManager is told and signs the person in.
  const embedAuth = createRoute({
    getParentRoute: () => root,
    path: "/embed-auth",
    component: EmbedAuthPage,
  });
  const securitySetup = createRoute({
    getParentRoute: () => root,
    path: "/security-setup",
    component: SecuritySetupPage,
    beforeLoad: async () => {
      const me = await qc.fetchQuery({
        queryKey: meKey,
        queryFn: fetchMe,
        staleTime: 0,
      });
      if (!me) throw redirect({ to: "/login" });
      if (!me.mfa_setup_required) throw redirect({ to: "/" });
    },
  });

  const app = createRoute({
    getParentRoute: () => root,
    id: "app",
    beforeLoad: async ({ location }) => {
      const me = await qc.fetchQuery({
        queryKey: meKey,
        queryFn: fetchMe,
        staleTime: 60_000,
      });
      if (!me && embed) {
        // Embedded: EasyManager signs the person in (single sign-on).
        postToParent({ type: "auth" });
        throw redirect({ to: "/embed-auth" });
      }
      if (!me) {
        const { data } = await api.GET("/setup/status");
        if (data?.needs_setup) throw redirect({ to: "/setup" });
        throw redirect({
          href: `/login?next=${encodeURIComponent(location.href)}`,
        });
      }
      if (me.mfa_setup_required) throw redirect({ to: "/security-setup" });
      return { me };
    },
    component: () => (
      <AppShell>
        <Suspense
          fallback={
            <div className="grid h-64 place-items-center">
              <Spinner />
            </div>
          }
        >
          <Outlet />
        </Suspense>
      </AppShell>
    ),
  });

  const route = <P extends string>(path: P, component: () => React.ReactNode) =>
    createRoute({ getParentRoute: () => app, path, component });

  const tree = root.addChildren([
    login,
    setup,
    restore,
    embedAuth,
    securitySetup,
    app.addChildren([
      route("/", OverviewPage),
      route("/services", ServicesPage),
      createRoute({
        getParentRoute: () => app,
        path: "/logs",
        component: LogsPage,
        validateSearch: validateLogsSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/trace",
        component: () => <TracePage />,
        // The list's filters (kind, outcome, access) live in the URL, so
        // the Overview's cards and shared links open it filtered.
        validateSearch: validateTraceSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/trace/$id",
        component: () => <TraceDetailPage />,
        validateSearch: (s: Record<string, unknown>): { view?: string } =>
          typeof s.view === "string" ? { view: s.view } : {},
      }),
      route("/ims", IMSSetupPage),
      createRoute({
        getParentRoute: () => app,
        path: "/pstn",
        component: PSTNPage,
        validateSearch: validatePSTNSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/sms",
        component: SMSPage,
        validateSearch: validateSMSSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/mms",
        component: MMSPage,
        validateSearch: validateMMSSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/mmtel",
        component: MMTelPage,
        validateSearch: validateMMTelSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/testphone",
        component: TestPhonePage,
        validateSearch: validateTestPhoneSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/wifi",
        component: WiFiPage,
        validateSearch: validateWiFiSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/charging",
        component: ChargingPage,
        validateSearch: validateChargingSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/dns",
        component: DNSPage,
        validateSearch: validateDNSSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/calls",
        component: CallsPage,
        validateSearch: validateCallsSearch,
      }),
      route("/subscribers", SubscribersPage),
      createRoute({
        getParentRoute: () => app,
        path: "/network",
        component: NetworkPage,
        validateSearch: validateNetworkSearch,
      }),
      route("/health", HealthPage),
      createRoute({
        getParentRoute: () => app,
        path: "/alerts",
        component: AlertsPage,
        validateSearch: validateAlertsSearch,
      }),
      route("/dashboards", DashboardsPage),
      route("/packet-core", PacketCorePage),
      createRoute({
        getParentRoute: () => app,
        path: "/system",
        component: SystemPage,
        validateSearch: validateSystemSearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/ha",
        component: HAPage,
        validateSearch: validateHASearch,
      }),
      createRoute({
        getParentRoute: () => app,
        path: "/subscribers/$imsi",
        component: SubscriberDetailPage,
        validateSearch: (s: Record<string, unknown>): { tab?: string } =>
          typeof s.tab === "string" ? { tab: s.tab } : {},
      }),
      route("/config", ConfigIndexPage),
      route("/config/$component", () => <ComponentPage />),
      route("/jobs", JobsPage),
      route("/jobs/$id", JobPage),
      route("/audit", AuditPage),
      route("/users", UsersPage),
      route("/profile", ProfilePage),
      route("/secrets", SecretsPage),
      route("/owner", OwnerPage),
      route("/docs", () => <DocsPage />),
      route("/docs/$section/$slug", () => <DocsPage />),
      // Static "api" segment: ranks above /docs/$section/$slug.
      route("/docs/api", () => <ApiDocsPage />),
      route("/docs/api/$operationId", () => <ApiOperationPage />),
    ]),
  ]);

  return createRouter({
    routeTree: tree,
    basepath: base || undefined,
    defaultPreload: "intent",
    context: {},
  });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof makeRouter>;
  }
}
