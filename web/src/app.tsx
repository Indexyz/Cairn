import { lazy, Suspense } from "react";
import { BrowserRouter, Route, Routes } from "react-router-dom";

import { AppShell } from "@/components/app-shell";
import { Spinner } from "@/components/ui/spinner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { PrefsProvider } from "@/hooks/use-prefs";
import { ThemeProvider } from "@/hooks/use-theme";
import { ToastProvider } from "@/hooks/use-toast";
import { ProjectsPage } from "@/pages/projects";

const ProjectPage = lazy(() => import("@/pages/project").then((m) => ({ default: m.ProjectPage })));
const ModelsPage = lazy(() => import("@/pages/models").then((m) => ({ default: m.ModelsPage })));
const MCPPage = lazy(() => import("@/pages/mcp").then((m) => ({ default: m.MCPPage })));
const NotificationsPage = lazy(() =>
  import("@/pages/notifications").then((m) => ({ default: m.NotificationsPage })),
);
const SchedulesPage = lazy(() =>
  import("@/pages/schedules").then((m) => ({ default: m.SchedulesPage })),
);
const SettingsPage = lazy(() =>
  import("@/pages/settings").then((m) => ({ default: m.SettingsPage })),
);

function RouteFallback() {
  return (
    <div className="flex h-full items-center justify-center">
      <Spinner className="size-4 text-muted-foreground" />
    </div>
  );
}

export function App() {
  return (
    <ThemeProvider>
      <TooltipProvider delay={300}>
        <ToastProvider>
          <PrefsProvider>
            <BrowserRouter>
              <Suspense fallback={<RouteFallback />}>
                <Routes>
                  <Route element={<AppShell />}>
                    <Route index element={<ProjectsPage />} />
                    <Route path="models" element={<ModelsPage />} />
                    <Route path="mcp" element={<MCPPage />} />
                    <Route path="notifications" element={<NotificationsPage />} />
                    <Route path="schedules" element={<SchedulesPage />} />
                    <Route path="settings" element={<SettingsPage />} />
                    <Route path="projects/:projectId" element={<ProjectPage />} />
                  </Route>
                </Routes>
              </Suspense>
            </BrowserRouter>
          </PrefsProvider>
        </ToastProvider>
      </TooltipProvider>
    </ThemeProvider>
  );
}
