import { useEffect, useState, type ReactNode } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  Activity,
  BookOpen,
  ChevronDown,
  CircleDollarSign,
  FileCog,
  Gauge,
  Globe,
  KeyRound,
  ListChecks,
  LogOut,
  Menu as MenuIcon,
  Moon,
  ScrollText,
  Server,
  ServerCog,
  ShieldCheck,
  Sun,
  UserCircle,
  Users,
  Phone,
  PhoneCall,
  PhoneForwarded,
  PhoneOutgoing,
  Database,
  Radio,
  Network,
  BellRing,
  HeartPulse,
  Images,
  LineChart,
  MessageSquareText,
  RadioTower,
  Settings2,
  X,
  UserRound,
  Waypoints,
  Wifi,
} from "lucide-react";
import { api, unwrap } from "@/lib/api";
import { useCan, useLogout, useMe } from "@/lib/auth";
import { useTheme } from "@/lib/theme";
import { socket, type SocketState } from "@/lib/ws";
import { cn } from "@/lib/utils";
import { groupComponents, type NavEntry } from "@/lib/componentNav";
import { Badge, Dot, Tip } from "@/components/ui";

type NavItem = {
  to: string;
  label: string;
  icon: ReactNode;
  perm?: string;
  exact?: boolean;
};

const groupIcon: Record<string, ReactNode> = {
  ims: <Phone className="size-3.5" />,
  hss: <Database className="size-3.5" />,
  media: <Radio className="size-3.5" />,
  pstn: <PhoneOutgoing className="size-3.5" />,
  sms: <MessageSquareText className="size-3.5" />,
  mms: <Images className="size-3.5" />,
  mmtel: <PhoneForwarded className="size-3.5" />,
  charging: <CircleDollarSign className="size-3.5" />,
  data: <Database className="size-3.5" />,
  host: <Network className="size-3.5" />,
  monitoring: <LineChart className="size-3.5" />,
};

/**
 * Logo mark plus wordmark, as in EasyRMM. The sidebar is dark in both themes, so it passes `onDark`; elsewhere the
 * wordmark switches to its light-background variant in the light theme.
 */
export function Logo({
  className,
  onDark = false,
  large = false,
}: {
  className?: string;
  onDark?: boolean;
  large?: boolean;
}) {
  const mark = large ? "size-12" : "size-8";
  const word = cn("w-auto", large ? "h-10" : "h-7");
  return (
    <span className={cn("inline-flex items-center gap-2", className)}>
      <img src="/logo.svg" alt="" className={cn("shrink-0", mark)} />
      {onDark ? (
        <img src="/wordmark.svg" alt="EasyIMS" className={word} />
      ) : (
        <>
          <img
            src="/wordmark.svg"
            alt="EasyIMS"
            className={cn("hidden dark:block", word)}
          />
          <img
            src="/wordmark-light.svg"
            alt="EasyIMS"
            className={cn("dark:hidden", word)}
          />
        </>
      )}
    </span>
  );
}

export function ThemeToggle({ className }: { className?: string }) {
  const [theme, toggle] = useTheme();
  return (
    <button
      type="button"
      onClick={toggle}
      aria-label={
        theme === "dark" ? "Switch to light theme" : "Switch to dark theme"
      }
      title={theme === "dark" ? "Light theme" : "Dark theme"}
      className={cn(
        "inline-flex size-8 items-center justify-center rounded-md text-fg-muted hover:bg-surface-3 hover:text-fg",
        className,
      )}
    >
      {theme === "dark" ? (
        <Sun className="size-4" aria-hidden />
      ) : (
        <Moon className="size-4" aria-hidden />
      )}
    </button>
  );
}

const navItemClasses = (active: boolean) =>
  cn(
    "flex items-center gap-2.5 rounded-md px-3 py-2 text-sm transition-colors",
    active
      ? "bg-sidebar-active font-medium text-white"
      : "hover:bg-sidebar-active/60 hover:text-white",
  );

const isActive = (item: NavItem, path: string) =>
  item.exact
    ? path === item.to
    : path === item.to || path.startsWith(item.to + "/");

/** The sidebar's sections, in order; items are listed by path. An item no
 * section lists still shows, in a section of its own at the end. */
const navSections: { key: string; title?: string; items: string[] }[] = [
  { key: "home", items: ["/"] },
  {
    key: "monitoring",
    title: "Monitoring",
    items: [
      "/health",
      "/alerts",
      "/dashboards",
      "/logs",
      "/trace",
      "/calls",
      "/testphone",
    ],
  },
  {
    key: "core",
    title: "IMS core",
    items: ["/ims", "/subscribers", "/packet-core", "/charging"],
  },
  {
    key: "services",
    title: "Voice & messaging",
    items: ["/mmtel", "/pstn", "/wifi", "/sms", "/mms"],
  },
  {
    key: "system",
    title: "System",
    items: ["/network", "/dns", "/services", "/jobs", "/system", "/ha"],
  },
  {
    key: "admin",
    title: "Administration",
    items: ["/users", "/secrets", "/audit"],
  },
];

const collapsedKey = "easyims.nav.collapsed";

/** Which sidebar sections are folded, remembered in this browser. */
function useCollapsedSections() {
  const [collapsed, setCollapsed] = useState<Set<string>>(() => {
    try {
      const v: unknown = JSON.parse(localStorage.getItem(collapsedKey) ?? "[]");
      return new Set(Array.isArray(v) ? v.map(String) : []);
    } catch {
      return new Set();
    }
  });
  const toggle = (key: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      try {
        localStorage.setItem(collapsedKey, JSON.stringify([...next]));
      } catch {
        // Private mode: the choice lasts for this page only.
      }
      return next;
    });
  return [collapsed, toggle] as const;
}

/** A titled sidebar section that folds; the one holding the current page
 * stays open. */
function NavGroup({
  title,
  open,
  onToggle,
  nested = false,
  children,
}: {
  title: string;
  open: boolean;
  onToggle: () => void;
  /** A section inside another one: closer to its neighbours. */
  nested?: boolean;
  children: ReactNode;
}) {
  return (
    <div className={nested ? "mt-1.5" : "mt-3"}>
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={open}
        className="mb-1 flex w-full items-center gap-1 rounded px-3 py-0.5 text-[11px] font-semibold tracking-wide text-sidebar-fg/60 uppercase hover:text-sidebar-fg"
      >
        <span className="flex-1 text-left">{title}</span>
        <ChevronDown
          className={cn("size-3 transition-transform", !open && "-rotate-90")}
          aria-hidden
        />
      </button>
      {open && <div className="space-y-0.5">{children}</div>}
    </div>
  );
}

function NavLink({ item }: { item: NavItem }) {
  const path = useRouterState({ select: (s) => s.location.pathname });
  const active = isActive(item, path);
  return (
    <Link to={item.to} className={navItemClasses(active)}>
      <span className="shrink-0">{item.icon}</span>
      <span className="truncate">{item.label}</span>
    </Link>
  );
}

function ComponentNav({
  collapsed,
  onToggle,
  isSubCollapsed,
  onToggleSub,
}: {
  collapsed: boolean;
  onToggle: () => void;
  isSubCollapsed: (key: string) => boolean;
  onToggleSub: (key: string) => void;
}) {
  const can = useCan();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const { data } = useQuery({
    queryKey: ["components"],
    queryFn: () => unwrap(api.GET("/config/components")),
    enabled: can("config.read"),
    staleTime: 15_000,
  });
  if (!can("config.read")) return null;
  const byName = new Map((data ?? []).map((c) => [c.name, c]));
  const groups = groupComponents(data ?? []);
  const isCurrent = (e: NavEntry) =>
    e.names.some(
      (n) => path === `/config/${n}` || path.startsWith(`/config/${n}/`),
    );
  return (
    <NavGroup
      title="Components"
      open={!collapsed || path.startsWith("/config/")}
      onToggle={onToggle}
    >
      {groups.map((g) => (
        <NavGroup
          key={g.key}
          nested
          title={g.title}
          open={!isSubCollapsed(g.key) || g.entries.some(isCurrent)}
          onToggle={() => onToggleSub(g.key)}
        >
          {g.entries.map((e) => {
            const active = isCurrent(e);
            const members = e.names.map((n) => byName.get(n)!);
            const draft = members.some((c) => c.has_draft);
            const busy = members.some((c) => c.busy);
            return (
              <Link
                key={e.name}
                to="/config/$component"
                params={{ component: e.name }}
                className={cn(
                  "flex items-center gap-2.5 rounded-md px-3 py-1.5 text-sm transition-colors",
                  active
                    ? "bg-sidebar-active font-medium text-white"
                    : "hover:bg-sidebar-active/60 hover:text-white",
                )}
              >
                <span className={active ? "text-white" : "text-sidebar-fg/70"}>
                  {groupIcon[members[0].group] ?? (
                    <FileCog className="size-3.5" />
                  )}
                </span>
                <span className="flex-1 truncate">{e.title}</span>
                {/* The sidebar is dark in both themes, so its status dots take the dark tones. */}
                {draft && (
                  <Tip content="Unapplied changes">
                    <span className="dark size-1.5 rounded-full bg-warn" />
                  </Tip>
                )}
                {busy && (
                  <span className="dark size-1.5 animate-pulse rounded-full bg-info" />
                )}
              </Link>
            );
          })}
        </NavGroup>
      ))}
    </NavGroup>
  );
}

function SocketStatus() {
  const [state, setState] = useState<SocketState>(socket.state);
  useEffect(() => {
    // The header's own subscription keeps the shared socket open while the
    // app is open (pages subscribe only to their own topics). "jobs" is
    // allowed to anyone who may read jobs; for anyone else the hub answers
    // "forbidden" on that topic and leaves the socket open, so the dot still
    // shows the link.
    const offTopic = socket.subscribe("jobs", () => {});
    const off = socket.onState(setState);
    setState(socket.state);
    return () => {
      off();
      offTopic();
    };
  }, []);
  const view = {
    idle: { tone: "neutral", tip: "Live updates are off: the page is not connected to the appliance" },
    connecting: { tone: "neutral", tip: "Connecting to live updates" },
    up: { tone: "ok", tip: "Live updates connected: job progress, logs and status arrive as they happen" },
    reconnecting: { tone: "warn", tip: "Live updates dropped; reconnecting. Pages still refresh on their own timers" },
  }[state] as { tone: "neutral" | "ok" | "warn"; tip: string };
  return (
    <Tip content={view.tip} side="bottom">
      <span className="flex items-center gap-1.5 text-xs text-fg-muted" data-socket-state={state}>
        <Dot tone={view.tone} pulse={state === "reconnecting"} />
        live
      </span>
    </Tip>
  );
}

/** Opens the built-in documentation (/docs), next to the live indicator. */
function DocsButton({ active }: { active: boolean }) {
  return (
    <Tip content="Documentation" side="bottom">
      <Link
        to="/docs"
        aria-label="Documentation"
        aria-current={active ? "page" : undefined}
        className={cn(
          "inline-flex size-8 items-center justify-center rounded-md hover:bg-surface-3 hover:text-fg",
          active ? "bg-surface-3 text-accent" : "text-fg-muted",
        )}
      >
        <BookOpen className="size-4" aria-hidden />
      </Link>
    </Tip>
  );
}

export function AppShell({ children }: { children: ReactNode }) {
  const { data: me } = useMe();
  const can = useCan();
  const logout = useLogout();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const [collapsed, toggleSection] = useCollapsedSections();
  const [mobileOpen, setMobileOpen] = useState(false);
  useEffect(() => setMobileOpen(false), [path]);
  const { data: sys } = useQuery({
    queryKey: ["system"],
    queryFn: () => unwrap(api.GET("/system")),
    enabled: can("system.read"),
    refetchInterval: 30_000,
  });

  const nav: NavItem[] = [
    {
      to: "/",
      label: "Overview",
      icon: <Gauge className="size-4" />,
      exact: true,
    },
    {
      to: "/health",
      label: "Health",
      icon: <HeartPulse className="size-4" />,
      perm: "services.read",
    },
    {
      to: "/alerts",
      label: "Alerts",
      icon: <BellRing className="size-4" />,
      perm: "system.read",
    },
    {
      to: "/dashboards",
      label: "Dashboards",
      icon: <LineChart className="size-4" />,
      perm: "services.read",
    },
    {
      to: "/services",
      label: "Services",
      icon: <Server className="size-4" />,
      perm: "services.read",
    },
    {
      to: "/logs",
      label: "Logs",
      icon: <ScrollText className="size-4" />,
      perm: "logs.read",
    },
    {
      to: "/trace",
      label: "SIP trace",
      icon: <Waypoints className="size-4" />,
      perm: "logs.read",
    },
    {
      to: "/testphone",
      label: "Test phone",
      icon: <PhoneCall className="size-4" />,
      perm: "testphone.read",
    },
    {
      to: "/dns",
      label: "DNS",
      icon: <Globe className="size-4" />,
      perm: "config.read",
    },
    {
      to: "/network",
      label: "Network",
      icon: <Network className="size-4" />,
      perm: "network.read",
    },
    {
      to: "/ims",
      label: "IMS setup",
      icon: <Radio className="size-4" />,
      perm: "config.read",
    },
    {
      to: "/pstn",
      label: "PSTN Breakout",
      icon: <PhoneOutgoing className="size-4" />,
      perm: "config.read",
    },
    {
      to: "/sms",
      label: "SMS",
      icon: <MessageSquareText className="size-4" />,
      perm: "sms.read",
    },
    {
      to: "/mms",
      label: "MMS",
      icon: <Images className="size-4" />,
      perm: "mms.read",
    },
    {
      to: "/mmtel",
      label: "MMTel services",
      icon: <PhoneForwarded className="size-4" />,
      perm: "config.read",
    },
    {
      to: "/wifi",
      label: "Wi-Fi Calling",
      icon: <Wifi className="size-4" />,
      perm: "config.read",
    },
    {
      to: "/calls",
      label: "Call records",
      icon: <PhoneCall className="size-4" />,
      perm: "cdr.read",
    },
    {
      to: "/charging",
      label: "Charging",
      icon: <CircleDollarSign className="size-4" />,
      perm: "config.read",
    },
    {
      to: "/packet-core",
      label: "Packet core",
      icon: <RadioTower className="size-4" />,
      perm: "config.read",
    },
    {
      to: "/subscribers",
      label: "Subscribers",
      icon: <UserRound className="size-4" />,
      perm: "subscribers.read",
    },
    {
      to: "/jobs",
      label: "Jobs",
      icon: <ListChecks className="size-4" />,
      perm: "jobs.read",
    },
    {
      to: "/audit",
      label: "Audit log",
      icon: <ShieldCheck className="size-4" />,
      perm: "audit.read",
    },
    {
      to: "/users",
      label: "Users & access",
      icon: <Users className="size-4" />,
      perm: "users.manage",
    },
    {
      to: "/system",
      label: "System",
      icon: <Settings2 className="size-4" />,
      perm: "system.read",
    },
    {
      to: "/ha",
      label: "High availability",
      icon: <ServerCog className="size-4" />,
      perm: "ha.read",
    },
    {
      to: "/secrets",
      label: "Secrets",
      icon: <KeyRound className="size-4" />,
      perm: "config.read",
    },
  ];

  const visible = nav.filter((n) => !n.perm || can(n.perm));
  const listed = new Set(navSections.flatMap((s) => s.items));
  const sections = [
    ...navSections.map((s) => ({
      ...s,
      items: s.items.flatMap((to) => visible.filter((n) => n.to === to)),
    })),
    {
      key: "other",
      title: "Other",
      items: visible.filter((n) => !listed.has(n.to)),
    },
  ].filter((s) => s.items.length > 0);

  const name = me?.display_name || me?.username;
  const sidebar = (
    <nav
      aria-label="Main"
      className="flex h-full flex-col bg-sidebar text-sidebar-fg"
    >
      <div className="flex h-14 shrink-0 items-center justify-between px-4 text-white">
        <Link to="/" aria-label="EasyIMS overview">
          <Logo onDark />
        </Link>
        <button
          type="button"
          className="rounded p-1 lg:hidden"
          onClick={() => setMobileOpen(false)}
          aria-label="Close menu"
        >
          <X className="size-5" aria-hidden />
        </button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 py-2">
        {sections.map((sec) =>
          sec.title ? (
            <NavGroup
              key={sec.key}
              title={sec.title}
              open={
                !collapsed.has(sec.key) ||
                sec.items.some((n) => isActive(n, path))
              }
              onToggle={() => toggleSection(sec.key)}
            >
              {sec.items.map((n) => (
                <NavLink key={n.to} item={n} />
              ))}
            </NavGroup>
          ) : (
            <div key={sec.key} className="space-y-0.5">
              {sec.items.map((n) => (
                <NavLink key={n.to} item={n} />
              ))}
            </div>
          ),
        )}
        <ComponentNav
          collapsed={collapsed.has("components")}
          onToggle={() => toggleSection("components")}
          isSubCollapsed={(k) => collapsed.has(`components.${k}`)}
          onToggleSub={(k) => toggleSection(`components.${k}`)}
        />
      </div>
      <div className="border-t border-white/10 px-2 py-2">
        <Link
          to="/profile"
          title="Profile & security"
          className={navItemClasses(path === "/profile")}
        >
          <UserCircle className="size-4 shrink-0" aria-hidden />
          <span className="min-w-0 flex-1">
            <span className="block truncate">{name}</span>
            <span className="block truncate text-xs font-normal text-sidebar-fg/70">
              {me?.display_name ? me.username : "Profile & security"}
            </span>
          </span>
        </Link>
        <button
          type="button"
          onClick={logout}
          className="mt-0.5 flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-sm hover:bg-sidebar-active/60 hover:text-white"
        >
          <LogOut className="size-4" aria-hidden />
          Sign out
        </button>
        {sys?.version && (
          <p className="mono truncate px-3 pt-1.5 text-[11px] text-sidebar-fg/50">
            {sys.version}
          </p>
        )}
      </div>
    </nav>
  );

  return (
    <div className="flex h-full">
      <a
        href="#main"
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded focus:bg-surface focus:px-3 focus:py-2"
      >
        Skip to content
      </a>
      <aside className="hidden w-60 shrink-0 lg:block">{sidebar}</aside>
      {mobileOpen && (
        <div className="fixed inset-0 z-40 lg:hidden">
          <div
            className="absolute inset-0 bg-black/50"
            onClick={() => setMobileOpen(false)}
            aria-hidden
          />
          <aside className="relative h-full w-64 shadow-xl">{sidebar}</aside>
        </div>
      )}

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-14 shrink-0 items-center gap-3 border-b border-line bg-surface px-4">
          <button
            type="button"
            className="rounded-md p-1.5 text-fg-muted hover:bg-surface-3 lg:hidden"
            onClick={() => setMobileOpen(true)}
            aria-label="Open menu"
          >
            <MenuIcon className="size-5" aria-hidden />
          </button>
          <div className="hidden sm:block lg:hidden">
            <Logo />
          </div>
          <div className="flex min-w-0 items-center gap-2.5 text-sm">
            <Activity className="size-4 shrink-0 text-fg-subtle" />
            <span className="truncate font-medium text-fg">
              {sys?.host?.hostname ?? "—"}
            </span>
            {sys?.host && (
              <span className="hidden truncate text-fg-muted md:inline">
                {sys.host.os}
              </span>
            )}
            {sys && !sys.db_ok && (
              <Badge tone="err">database unreachable</Badge>
            )}
            {sys?.agent_error && <Badge tone="err">agent unreachable</Badge>}
          </div>
          <div className="flex-1" />
          <SocketStatus />
          <DocsButton active={path === "/docs" || path.startsWith("/docs/")} />
          <ThemeToggle />
        </header>
        <main id="main" className="min-h-0 flex-1 overflow-y-auto">
          {children}
        </main>
      </div>
    </div>
  );
}

export function Page({
  children,
  wide,
  className,
}: {
  children: ReactNode;
  wide?: boolean;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "mx-auto px-4 py-5 sm:px-6 lg:px-8",
        wide ? "max-w-none" : "max-w-[1440px]",
        className,
      )}
    >
      {children}
    </div>
  );
}
