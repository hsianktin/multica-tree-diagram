import { create } from "zustand";
import { createDraftStore } from "../drafts/create-draft-store";
import type { NodeMessage } from "../api/schemas";

export const useResearchDraftStore = createDraftStore<{ messages: Record<string, string> }>({
  storageKey: "multica-research-drafts",
  emptyData: { messages: {} },
  hasMeaningful: (draft) => Object.values(draft.messages).some((content) => !!content.trim()),
});

export interface ResearchSend {
  message: NodeMessage;
  status: "sending" | "failed";
  error?: string;
}

export const useResearchSendStore = create<{
  sends: Record<string, ResearchSend | undefined>;
  setSend: (key: string, send: ResearchSend | undefined) => void;
}>()((set) => ({
  sends: {},
  setSend: (key, send) => set(({ sends }) => {
    const { [key]: _, ...remaining } = sends;
    return { sends: send ? { ...remaining, [key]: send } : remaining };
  }),
}));
