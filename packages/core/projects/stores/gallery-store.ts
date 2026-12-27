"use client";

import { create } from "zustand";

// The way back from a project to the Projects gallery. Opening a project from
// the gallery flies its cover onto the project's banner; while the reader
// stays in that project, the banner offers "← Projects", which flies it back.
export interface ProjectGalleryState {
  /** The project last opened from the gallery. */
  returnable: string | null;
  setReturnable: (projectId: string) => void;
  /** The gallery is showing again: there is nothing to go back to. */
  forgetReturn: () => void;
}

export const useProjectGalleryStore = create<ProjectGalleryState>()((set) => ({
  returnable: null,
  setReturnable: (projectId) => set({ returnable: projectId }),
  forgetReturn: () => set({ returnable: null }),
}));
