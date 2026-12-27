"use client";

import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../platform/storage";
import { createWorkspaceAwareStorage, registerForWorkspaceRehydration } from "../platform/workspace-storage";

// A personal, per-device choice to stop resurfacing a quiet project on Home.
// It ends after two weeks, or as soon as the project records newer progress.
const pause = 14 * 86_400_000;
type Reminder = { seen: string; until: number };

interface ProgressReminders {
  hidden: Record<string, Reminder>;
  hide: (projectId: string, seen: string, now: number) => void;
  show: (projectId: string) => void;
}

export const useProgressReminders = create<ProgressReminders>()(
  persist(
    (set) => ({
      hidden: {},
      hide: (projectId, seen, now) =>
        set((s) => ({ hidden: { ...s.hidden, [projectId]: { seen, until: now + pause } } })),
      show: (projectId) =>
        set((s) => {
          const { [projectId]: _, ...hidden } = s.hidden;
          return { hidden };
        }),
    }),
    {
      name: "multica_home_reminders",
      storage: createJSONStorage(() => createWorkspaceAwareStorage(defaultStorage)),
      partialize: (s) => ({ hidden: s.hidden }),
    },
  ),
);
registerForWorkspaceRehydration(() => useProgressReminders.persist.rehydrate());

export function isReminderHidden(entry: Reminder | undefined, seen: string, now: number) {
  return !!entry && entry.seen === seen && now < entry.until;
}
