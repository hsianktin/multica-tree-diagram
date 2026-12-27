// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseWithFallback } from "./schema";
import {
  ProjectManagerMemorySchema,
  emptyProjectManagerMemory,
  ListProjectManagerMemoryRevisionsResponseSchema,
  EMPTY_PROJECT_MANAGER_REVISIONS,
} from "./schemas";

describe("project manager schemas", () => {
  it("parses an empty memory (revision 0, no editor)", () => {
    const parsed = ProjectManagerMemorySchema.parse({ project_id: "p", revision: 0, body: "", editor_type: null, editor_id: null, note: "", created_at: null });
    expect(parsed).toEqual(emptyProjectManagerMemory("p"));
  });

  it("defaults fields an older backend omits and tolerates an unknown editor type", () => {
    const parsed = ProjectManagerMemorySchema.parse({ project_id: "p", revision: 2, body: "x", editor_type: "robot", editor_user_id: "u" });
    expect(parsed).toMatchObject({ revision: 2, body: "x", editor_type: null, editor_id: null, note: "" });
  });

  it("falls back on malformed responses instead of throwing", () => {
    const opts = { endpoint: "test" };
    expect(parseWithFallback("nope", ProjectManagerMemorySchema, emptyProjectManagerMemory("p"), opts)).toEqual(emptyProjectManagerMemory("p"));
    expect(parseWithFallback({ revisions: "bad" }, ListProjectManagerMemoryRevisionsResponseSchema, EMPTY_PROJECT_MANAGER_REVISIONS, opts)).toEqual(EMPTY_PROJECT_MANAGER_REVISIONS);
  });

  it("parses a revision page", () => {
    const parsed = ListProjectManagerMemoryRevisionsResponseSchema.parse({
      revisions: [{ revision: 2, editor_type: "agent", editor_id: "a", note: "n", size_bytes: 10, created_at: "t" }],
    });
    expect(parsed.has_more).toBe(false);
    expect(parsed.revisions[0]).toMatchObject({ revision: 2, editor_type: "agent" });
  });
});
