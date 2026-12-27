import { create } from "zustand";

// One return point per window. Never persist work titles or response data.
type ReturnPoint = {
  scope: string;
  top: number;
  focus: string;
  toggles: string[];
  range: string;
  order: { projects: string[]; rows: string[]; stale: string[] };
};

export const useProgressView = create<{ point?: ReturnPoint }>(() => ({}));
