"use client";

import {
  createContext,
  useContext,
  type ReactNode,
} from "react";

export type CurrentIssueRenderContextValue = Readonly<{
  id: string;
  identifier: string;
  // Local reply links can land in unloaded history, even in the inbox.
  onJumpToComment?: (id: string) => void;
  cachedIdentifier?: (id: string) => string | undefined;
}>;

/**
 * The issue identity that owns the content currently being rendered.
 *
 * It intentionally defaults to null: content renderers are shared by issue
 * detail, inbox, chat, and other surfaces, and only an explicit issue-detail
 * owner may opt into current-issue semantics.
 */
const CurrentIssueRenderContext =
  createContext<CurrentIssueRenderContextValue | null>(null);

export function CurrentIssueRenderContextProvider({
  value,
  children,
}: {
  value: CurrentIssueRenderContextValue | null;
  children: ReactNode;
}) {
  return (
    <CurrentIssueRenderContext.Provider value={value}>
      {children}
    </CurrentIssueRenderContext.Provider>
  );
}

export function useCurrentIssueRenderContext(): CurrentIssueRenderContextValue | null {
  return useContext(CurrentIssueRenderContext);
}
