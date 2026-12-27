import { describe, expect, it } from "vitest";
import {
  DEFAULT_RESEARCH_FRONT_WINDOW_MINUTES,
  isValidProjectFilesFolder,
  quotaAccountKey,
  readWorkspaceFeatures,
  updateWorkspaceFeatures,
} from "./features";

describe("readWorkspaceFeatures", () => {
  it("returns defaults for empty or malformed settings", () => {
    for (const settings of [undefined, null, {}, { features: null }, { features: [] }, { features: { research: "bad" } }]) {
      const features = readWorkspaceFeatures(settings as Record<string, unknown> | null | undefined);
      expect(features.statusBar.hiddenQuota).toEqual([]);
      expect(features.projectFiles.folders).toEqual({});
      expect(features.research).toEqual({
        defaultProjectMode: "development",
        frontWindowMinutes: DEFAULT_RESEARCH_FRONT_WINDOW_MINUTES,
        personalDaemonId: "",
      });
    }
  });

  it("reads valid feature values and drops invalid folders", () => {
    const features = readWorkspaceFeatures({
      features: {
        status_bar: { hidden_quota: [" quota:stepfun ", "quota:stepfun", "", 3] },
        project_files: {
          folders: {
            p1: " papers/2026 ",
            p2: "../escape",
            p3: "/absolute",
            p4: "a\\b",
            p5: "node_modules/pkg",
            p6: ".hidden/x",
          },
        },
        research: {
          default_project_mode: "research",
          front_window_minutes: 45,
          personal_daemon_id: " daemon-1 ",
        },
      },
    });
    expect(features.statusBar.hiddenQuota).toEqual(["quota:stepfun"]);
    expect(features.projectFiles.folders).toEqual({ p1: "papers/2026" });
    expect(features.research).toEqual({
      defaultProjectMode: "research",
      frontWindowMinutes: 45,
      personalDaemonId: "daemon-1",
    });
  });

  it("rejects invalid front window values", () => {
    for (const minutes of [0, -1, 1441, 1.5, Number.NaN]) {
      const features = readWorkspaceFeatures({
        features: { research: { front_window_minutes: minutes } },
      });
      expect(features.research.frontWindowMinutes).toBe(DEFAULT_RESEARCH_FRONT_WINDOW_MINUTES);
    }
  });
});

describe("updateWorkspaceFeatures", () => {
  it("merges feature patches and preserves other settings", () => {
    const next = updateWorkspaceFeatures(
      {
        github_enabled: true,
        features: {
          status_bar: { hidden_quota: ["quota:antigravity"], extra: "keep" },
          research: { default_project_mode: "research", extra: "keep" },
        },
      },
      {
        statusBar: { hiddenQuota: ["quota:stepfun", "quota:stepfun"] },
        projectFiles: { folders: { p1: "papers", p2: "../bad" } },
        research: { defaultProjectMode: "development", frontWindowMinutes: 30, personalDaemonId: " d1 " },
      },
    );
    expect(next.github_enabled).toBe(true);
    expect(next.features).toEqual({
      status_bar: { hidden_quota: ["quota:stepfun"], extra: "keep" },
      project_files: { folders: { p1: "papers" } },
      research: {
        default_project_mode: "development",
        front_window_minutes: 30,
        personal_daemon_id: "d1",
        extra: "keep",
      },
    });
  });

  it("clamps the front window and clears invalid folders", () => {
    const next = updateWorkspaceFeatures({}, {
      projectFiles: { folders: { p1: ".git", p2: "ok" } },
      research: { defaultProjectMode: "research", frontWindowMinutes: 99999, personalDaemonId: "" },
    });
    expect(next.features).toEqual({
      project_files: { folders: { p2: "ok" } },
      research: {
        default_project_mode: "research",
        front_window_minutes: 1440,
        personal_daemon_id: "",
      },
    });
  });
});

describe("folder and quota helpers", () => {
  it("validates relative published folders", () => {
    expect(isValidProjectFilesFolder("papers/2026")).toBe(true);
    expect(isValidProjectFilesFolder(" papers ")).toBe(true);
    for (const bad of ["", " ", "/abs", "../x", "a/../b", "a/./b", ".git", "a/.git", "node_modules", "a/Node_Modules/x", "a\\b"]) {
      expect(isValidProjectFilesFolder(bad)).toBe(false);
    }
  });

  it("builds stable quota keys", () => {
    expect(quotaAccountKey("codex", "Codex")).toBe("quota:codex:Codex");
  });
});
