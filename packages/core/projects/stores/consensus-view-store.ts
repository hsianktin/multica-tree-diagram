"use client";

import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { createWorkspaceAwareStorage, registerForWorkspaceRehydration } from "../../platform/workspace-storage";
import { defaultStorage } from "../../platform/storage";

// Consensus organization is a client preference: which findings the reader
// wants to see, and the named views they keep. It never touches the graph on
// the server. Each scope is one (workspace, user, project) triple, so two
// people on one browser, or two projects in one workspace, never see each
// other's filters. Storage is also namespaced by workspace slug, matching the
// other view stores.

/** Composable filter. Each dimension is OR within itself; dimensions AND together. Empty = inactive. */
export interface ConsensusFilter {
  /** Free text; `#topic` tokens inside it are required topics. */
  text: string;
  /** Normalized topic names (lowercase, no leading `#`). */
  topics: string[];
  statuses: string[];
  /** Consensus entity types (ASSUMPTION, LEMMA, ...). */
  types: string[];
  /** Tree node ids; an entity matches when its source or a citation is in the node's subtree. */
  branches: string[];
}

export const EMPTY_CONSENSUS_FILTER: ConsensusFilter = Object.freeze({
  text: "",
  topics: [],
  statuses: [],
  types: [],
  branches: [],
}) as ConsensusFilter;

export interface SavedConsensusView {
  id: string;
  name: string;
  filter: ConsensusFilter;
}

export interface ConsensusViewScopeState {
  filter: ConsensusFilter;
  views: SavedConsensusView[];
  /** The saved view the current filter came from, if any. */
  activeViewId: string | null;
}

export const EMPTY_CONSENSUS_SCOPE: ConsensusViewScopeState = Object.freeze({
  filter: EMPTY_CONSENSUS_FILTER,
  views: [],
  activeViewId: null,
}) as ConsensusViewScopeState;

export function consensusViewScope(wsId: string, userId: string, projectId: string): string {
  return `${wsId}:${userId}:${projectId}`;
}

export interface ConsensusViewState {
  scopes: Record<string, ConsensusViewScopeState>;
  setFilter: (scope: string, filter: ConsensusFilter) => void;
  resetFilter: (scope: string) => void;
  /** Saves the current filter under `name` and returns the new view id. */
  saveView: (scope: string, name: string) => string | null;
  updateView: (scope: string, id: string, patch: { name?: string; filter?: ConsensusFilter }) => void;
  removeView: (scope: string, id: string) => void;
  applyView: (scope: string, id: string) => void;
}

function strings(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : [];
}

export function normalizeConsensusFilter(value: unknown): ConsensusFilter {
  if (!value || typeof value !== "object") return EMPTY_CONSENSUS_FILTER;
  const raw = value as Partial<Record<keyof ConsensusFilter, unknown>>;
  return {
    text: typeof raw.text === "string" ? raw.text : "",
    topics: strings(raw.topics),
    statuses: strings(raw.statuses),
    types: strings(raw.types),
    branches: strings(raw.branches),
  };
}

function normalizeScope(value: unknown): ConsensusViewScopeState {
  if (!value || typeof value !== "object") return EMPTY_CONSENSUS_SCOPE;
  const raw = value as Partial<Record<keyof ConsensusViewScopeState, unknown>>;
  const views = Array.isArray(raw.views)
    ? raw.views.flatMap((view): SavedConsensusView[] => {
      if (!view || typeof view !== "object") return [];
      const { id, name, filter } = view as Record<string, unknown>;
      return typeof id === "string" && typeof name === "string"
        ? [{ id, name, filter: normalizeConsensusFilter(filter) }]
        : [];
    })
    : [];
  const activeViewId = typeof raw.activeViewId === "string" && views.some((view) => view.id === raw.activeViewId)
    ? raw.activeViewId
    : null;
  return { filter: normalizeConsensusFilter(raw.filter), views, activeViewId };
}

let sequence = 0;
function newViewId() {
  sequence += 1;
  return `view-${Date.now().toString(36)}-${sequence.toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
}

export const useConsensusViewStore = create<ConsensusViewState>()(
  persist(
    (set, get) => {
      const patchScope = (scope: string, patch: (current: ConsensusViewScopeState) => ConsensusViewScopeState) =>
        set((state) => ({ scopes: { ...state.scopes, [scope]: patch(state.scopes[scope] ?? EMPTY_CONSENSUS_SCOPE) } }));
      return {
        scopes: {},
        setFilter: (scope, filter) => patchScope(scope, (current) => ({ ...current, filter: normalizeConsensusFilter(filter) })),
        resetFilter: (scope) => patchScope(scope, (current) => ({ ...current, filter: EMPTY_CONSENSUS_FILTER, activeViewId: null })),
        saveView: (scope, name) => {
          const trimmed = name.trim();
          if (!trimmed) return null;
          const id = newViewId();
          patchScope(scope, (current) => ({
            ...current,
            views: [...current.views, { id, name: trimmed, filter: current.filter }],
            activeViewId: id,
          }));
          return get().scopes[scope]?.activeViewId ?? id;
        },
        updateView: (scope, id, patch) => patchScope(scope, (current) => ({
          ...current,
          views: current.views.map((view) => view.id !== id ? view : {
            ...view,
            name: patch.name?.trim() || view.name,
            filter: patch.filter ? normalizeConsensusFilter(patch.filter) : view.filter,
          }),
        })),
        removeView: (scope, id) => patchScope(scope, (current) => ({
          ...current,
          views: current.views.filter((view) => view.id !== id),
          // The current filter stays: removing a view forgets the name, not what the reader is looking at.
          activeViewId: current.activeViewId === id ? null : current.activeViewId,
        })),
        applyView: (scope, id) => patchScope(scope, (current) => {
          const view = current.views.find((candidate) => candidate.id === id);
          return view ? { ...current, filter: view.filter, activeViewId: view.id } : current;
        }),
      };
    },
    {
      name: "multica_consensus_views",
      version: 1,
      storage: createJSONStorage(() => createWorkspaceAwareStorage(defaultStorage)),
      partialize: (state) => ({ scopes: state.scopes }),
      merge: (persisted, current) => {
        const raw = (persisted as { scopes?: unknown } | undefined)?.scopes;
        const scopes: Record<string, ConsensusViewScopeState> = {};
        if (raw && typeof raw === "object") {
          for (const [key, value] of Object.entries(raw)) scopes[key] = normalizeScope(value);
        }
        return { ...current, scopes };
      },
    },
  ),
);

registerForWorkspaceRehydration(() => useConsensusViewStore.persist.rehydrate());
