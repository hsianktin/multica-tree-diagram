"use client";

import { createContext, useContext, type ReactNode } from "react";

/**
 * The project that owns the content currently being rendered.
 *
 * Plain-text research references (`consensus <id>`, `status report v3`) only
 * name a record within a project, so the readonly renderer resolves them
 * against this value. It defaults to null: surfaces that do not belong to one
 * project (inbox, chat, a project-less issue) leave references as plain text
 * rather than guess a project.
 */
const ResearchProjectRenderContext = createContext<string | null>(null);

export function ResearchProjectRenderContextProvider({
  projectId,
  children,
}: {
  projectId: string | null | undefined;
  children: ReactNode;
}) {
  return (
    <ResearchProjectRenderContext.Provider value={projectId || null}>
      {children}
    </ResearchProjectRenderContext.Provider>
  );
}

export function useResearchProjectRenderContext(): string | null {
  return useContext(ResearchProjectRenderContext);
}
