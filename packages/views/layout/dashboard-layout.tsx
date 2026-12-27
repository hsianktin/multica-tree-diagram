"use client";

import type { ReactNode } from "react";
import { SidebarProvider, SidebarInset } from "@multica/ui/components/ui/sidebar";
import { ModalRegistry } from "../modals/registry";
import { SourceBackfillModal } from "../onboarding";
import { AppSidebar } from "./app-sidebar";
import { DashboardGuard } from "./dashboard-guard";
import { NavigationProgress } from "./navigation-progress";
import { WorkspacePresencePrefetch } from "./workspace-presence-prefetch";
import { GlobalShortcuts } from "./global-shortcuts";
import { AgentStatusBar } from "./agent-status-bar";
import { useVisibleViewportHeight } from "./use-visible-viewport-height";

interface DashboardLayoutProps {
  children: ReactNode;
  /** Rendered inside SidebarInset (e.g. ChatWindow, ChatFab — absolute-positioned overlays) */
  extra?: ReactNode;
  /** Rendered inside sidebar header as a search trigger */
  searchSlot?: ReactNode;
  /** Loading indicator */
  loadingIndicator?: ReactNode;
}

export function DashboardLayout({
  children,
  extra,
  searchSlot,
  loadingIndicator,
}: DashboardLayoutProps) {
  useVisibleViewportHeight();
  return (
    <DashboardGuard
      loadingFallback={
        <div className="flex h-svh items-center justify-center">
          {loadingIndicator}
        </div>
      }
    >
      <SidebarProvider
        // min(): never taller than 100svh, and never taller than the window
        // actually shows (see useVisibleViewportHeight).
        className="h-[min(100svh,var(--app-visible-height,100svh))] bg-app-shell"
      >
        <GlobalShortcuts />
        <WorkspacePresencePrefetch />
        <AppSidebar searchSlot={searchSlot} />
        <SidebarInset className="relative overflow-hidden">
          <NavigationProgress />
          {/* Page area sits above the global agent status bar; floating
              overlays in `extra` (chat launcher) position against it so they
              never cover the bar. */}
          <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
            {children}
            <ModalRegistry />
            <SourceBackfillModal />
            {extra}
          </div>
          <AgentStatusBar />
        </SidebarInset>
      </SidebarProvider>
    </DashboardGuard>
  );
}
