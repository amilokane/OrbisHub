import { i18nReady } from "./i18n";
import "@fontsource-variable/geist";
import "./styles.css";
import { QueryClientProvider } from "@tanstack/react-query";
import { Suspense, lazy } from "react";
import { createRoot } from "react-dom/client";
import {
  Navigate,
  Outlet,
  Route,
  RouterProvider,
  createBrowserRouter,
  createRoutesFromElements,
  useLocation,
  useParams,
} from "react-router-dom";
import { Toaster } from "sonner";
import { client, logout } from "./api";
import { appBase } from "./appPath";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { Skeleton } from "./components/ui";
import { useResolvedDarkTheme } from "./theme";

function ThemedToaster() {
  const dark = useResolvedDarkTheme();
  return (
    <Toaster
      theme={dark ? "dark" : "light"}
      position="top-right"
      richColors
      closeButton
    />
  );
}

const Login = lazy(() => import("./pages/LoginPage"));
const Shell = lazy(() => import("./AppShell"));
const Dashboard = lazy(() => import("./pages/DashboardPage"));
const Inbounds = lazy(() => import("./pages/InboundsPage"));
function LegacyHost() {
  const { id } = useParams();
  const { search, hash } = useLocation();
  return (
    <Navigate
      replace
      to={{ pathname: id ? `/hosts/${id}` : "/hosts", search, hash }}
    />
  );
}
const Nodes = lazy(() => import("./pages/NodesPage"));
const NodeDetail = lazy(() => import("./pages/NodeDetailPage"));
const Settings = lazy(() => import("./pages/SettingsPage"));
const Certificates = lazy(() => import("./pages/CertificatesPage"));
const Users = lazy(() => import("./pages/UsersPage"));
const Templates = lazy(() => import("./pages/TemplatesPage"));
const Portal = lazy(() => import("./pages/SubPortalPage"));

function isConsolePath(pathname: string): boolean {
  const rel =
    appBase && pathname.startsWith(appBase)
      ? pathname.slice(appBase.length) || "/"
      : pathname;
  return (
    rel === "/" ||
    /^\/(?:nodes|hosts|inbounds|settings|certificates|users|templates)(?:\/|$)/.test(
      rel,
    )
  );
}

window.addEventListener("storage", (event) => {
  if (
    event.key === "token" &&
    event.newValue === null &&
    isConsolePath(location.pathname)
  ) {
    logout();
  }
});

const root = document.getElementById("root");
if (root) {
  void i18nReady.finally(() => {
    const router = createBrowserRouter(
      createRoutesFromElements(
        <Route
          element={
            <ErrorBoundary>
              <Outlet />
            </ErrorBoundary>
          }
        >
          <Route path="/login" element={<Login />} />
          <Route element={<Shell />}>
            <Route index element={<Dashboard />} />
            <Route path="nodes" element={<LegacyHost />} />
            <Route path="nodes/:id" element={<LegacyHost />} />
            <Route path="inbounds" element={<Inbounds />} />
            <Route path="hosts" element={<Nodes />} />
            <Route path="hosts/:id" element={<NodeDetail />} />
            <Route path="settings" element={<Settings />} />
            <Route path="certificates" element={<Certificates />} />
            <Route path="users" element={<Users />} />
            <Route path="templates" element={<Templates />} />
          </Route>
          <Route path="*" element={<Portal />} />
        </Route>,
      ),
      { basename: appBase || "/" },
    );
    createRoot(root).render(
      <QueryClientProvider client={client}>
        <Suspense fallback={<Skeleton />}>
          <RouterProvider router={router} />
        </Suspense>
        <ThemedToaster />
      </QueryClientProvider>,
    );
  });
}
