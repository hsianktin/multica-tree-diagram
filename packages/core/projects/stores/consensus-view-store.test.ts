// @vitest-environment jsdom
import { afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { consensusViewScope, EMPTY_CONSENSUS_FILTER, useConsensusViewStore } from "./consensus-view-store";
import { setCurrentWorkspace } from "../../platform/workspace-storage";

const flush = () => new Promise((resolve) => queueMicrotask(() => resolve(null)));

// Same in-memory Storage shim as view-store.test.ts: Node 25's partial jsdom
// localStorage lacks clear/removeItem.
beforeAll(() => {
  if (typeof globalThis.localStorage?.clear !== "function") {
    const values = new Map<string, string>();
    const storage: Storage = {
      get length() { return values.size; },
      clear: () => values.clear(),
      getItem: (k) => values.get(k) ?? null,
      key: (i) => Array.from(values.keys())[i] ?? null,
      removeItem: (k) => { values.delete(k); },
      setItem: (k, v) => { values.set(k, v); },
    };
    Object.defineProperty(globalThis, "localStorage", { configurable: true, value: storage });
    Object.defineProperty(window, "localStorage", { configurable: true, value: storage });
  }
});

const projectA = consensusViewScope("ws-1", "user-1", "project-a");
const projectB = consensusViewScope("ws-1", "user-1", "project-b");
const otherUser = consensusViewScope("ws-1", "user-2", "project-a");
const topicFilter = { ...EMPTY_CONSENSUS_FILTER, topics: ["proof"], types: ["LEMMA"] };

beforeEach(async () => {
  localStorage.clear();
  setCurrentWorkspace(null, null);
  await flush();
  useConsensusViewStore.setState({ scopes: {} });
});
afterEach(() => setCurrentWorkspace(null, null));

describe("useConsensusViewStore", () => {
  it("keeps filters and saved views separate per project and per user", () => {
    const store = useConsensusViewStore.getState();
    store.setFilter(projectA, topicFilter);
    store.saveView(projectA, "Proofs");
    const scopes = useConsensusViewStore.getState().scopes;
    expect(scopes[projectA]?.filter).toEqual(topicFilter);
    expect(scopes[projectA]?.views.map((view) => view.name)).toEqual(["Proofs"]);
    expect(scopes[projectB]).toBeUndefined();
    expect(scopes[otherUser]).toBeUndefined();
  });

  it("restores saved views after a reload of the same workspace and hides them in another", async () => {
    setCurrentWorkspace("alpha", "ws-1");
    await flush();
    useConsensusViewStore.getState().setFilter(projectA, topicFilter);
    const id = useConsensusViewStore.getState().saveView(projectA, "Proofs");
    expect(localStorage.getItem("multica_consensus_views:alpha")).toContain("Proofs");

    // Simulate a reload: memory forgets, storage keeps what was written.
    const saved = localStorage.getItem("multica_consensus_views:alpha")!;
    useConsensusViewStore.setState({ scopes: {} });
    localStorage.setItem("multica_consensus_views:alpha", saved);
    await useConsensusViewStore.persist.rehydrate();
    expect(useConsensusViewStore.getState().scopes[projectA]).toMatchObject({ filter: topicFilter, activeViewId: id });

    setCurrentWorkspace("beta", "ws-2");
    await flush();
    await flush();
    expect(useConsensusViewStore.getState().scopes[projectA]).toBeUndefined();

    setCurrentWorkspace("alpha", "ws-1");
    await flush();
    await flush();
    expect(useConsensusViewStore.getState().scopes[projectA]?.views[0]?.name).toBe("Proofs");
  });

  it("applies, updates, renames and removes a saved view without touching other views", () => {
    const store = useConsensusViewStore.getState();
    store.setFilter(projectA, topicFilter);
    const proofs = store.saveView(projectA, "Proofs")!;
    store.setFilter(projectA, { ...EMPTY_CONSENSUS_FILTER, statuses: ["refuted"] });
    const refuted = store.saveView(projectA, " Refuted ")!;
    expect(useConsensusViewStore.getState().scopes[projectA]?.views[1]?.name).toBe("Refuted");

    store.applyView(projectA, proofs);
    expect(useConsensusViewStore.getState().scopes[projectA]).toMatchObject({ filter: topicFilter, activeViewId: proofs });

    store.updateView(projectA, proofs, { name: "Induction", filter: { ...topicFilter, text: "induction" } });
    store.removeView(projectA, refuted);
    const scope = useConsensusViewStore.getState().scopes[projectA]!;
    expect(scope.views).toEqual([{ id: proofs, name: "Induction", filter: { ...topicFilter, text: "induction" } }]);

    store.removeView(projectA, proofs);
    // Removing the active view forgets its name, not what the reader is looking at.
    expect(useConsensusViewStore.getState().scopes[projectA]).toMatchObject({ views: [], activeViewId: null, filter: topicFilter });
  });

  it("refuses an empty view name and resets to the empty filter", () => {
    const store = useConsensusViewStore.getState();
    store.setFilter(projectA, topicFilter);
    expect(store.saveView(projectA, "   ")).toBeNull();
    store.resetFilter(projectA);
    expect(useConsensusViewStore.getState().scopes[projectA]).toMatchObject({ filter: EMPTY_CONSENSUS_FILTER, views: [], activeViewId: null });
  });

  it("drops malformed persisted values instead of crashing", async () => {
    setCurrentWorkspace("alpha", "ws-1");
    await flush();
    localStorage.setItem("multica_consensus_views:alpha", JSON.stringify({
      version: 1,
      state: { scopes: { [projectA]: { filter: { topics: "proof", types: [1, "LEMMA"] }, views: [{ id: 3 }, { id: "v", name: "Kept", filter: null }], activeViewId: "gone" } } },
    }));
    await useConsensusViewStore.persist.rehydrate();
    expect(useConsensusViewStore.getState().scopes[projectA]).toEqual({
      filter: { ...EMPTY_CONSENSUS_FILTER, types: ["LEMMA"] },
      views: [{ id: "v", name: "Kept", filter: EMPTY_CONSENSUS_FILTER }],
      activeViewId: null,
    });
  });
});
