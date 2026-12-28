// @vitest-environment node

import { describe, expect, it } from "vitest";
import { ProjectSchema } from "./schemas";

const project = {
  id: "project-1",
  workspace_id: "workspace-1",
  title: "Project",
  description: null,
  icon: null,
  status: "planned",
  priority: "none",
  lead_type: null,
  lead_id: null,
  created_at: "2026-12-11T00:00:00Z",
  updated_at: "2026-12-11T00:00:00Z",
};

describe("project mode at the API boundary", () => {
  it.each([undefined, null, 42, "other"])("defaults mode %s to Development", (mode) => {
    expect(ProjectSchema.parse({ ...project, mode })).toMatchObject({
      id: project.id,
      mode: "development",
    });
  });

  it("rejects malformed mode mapping entries", () => {
    expect(ProjectSchema.safeParse({ ...project, mode_mapping: [{ action: 42 }] }).success).toBe(false);
  });

  it("keeps Research mode", () => {
    expect(ProjectSchema.parse({ ...project, mode: "research" }).mode).toBe("research");
  });
});
