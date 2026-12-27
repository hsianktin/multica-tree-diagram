import { describe, expect, it } from "vitest";
import {
  DEFAULT_PROJECT_HOME_TEMPLATE,
  readProjectHomeSettings,
  resolveProjectHome,
  writeProjectHomeSettings,
} from "./home-template";

describe("readProjectHomeSettings", () => {
  it("drops a cover that is not an image URL (a bare attachment ID)", () => {
    const settings = readProjectHomeSettings({
      project_home: {
        projects: {
          a: { cover: "02b1b018-35d2-7d55-952e-71c8944ada05", cover_credit: "x" },
          b: { cover: "/uploads/workspaces/w/b.jpg" },
          c: { cover: "https://example.com/c.jpg" },
        },
      },
    });
    expect(settings.projects.a?.cover).toBeUndefined();
    expect(settings.projects.b?.cover).toBe("/uploads/workspaces/w/b.jpg");
    expect(settings.projects.c?.cover).toBe("https://example.com/c.jpg");
  });

  it("falls back to the default root when nothing is stored", () => {
    const s = readProjectHomeSettings({});
    expect(s.root).toBe(DEFAULT_PROJECT_HOME_TEMPLATE);
    expect(s.projects).toEqual({});
  });

  it("drops malformed sections, links and overrides instead of throwing", () => {
    const s = readProjectHomeSettings({
      project_home: {
        root: { sections: [{ type: "hero" }, { nope: 1 }, "x"] },
        projects: {
          p1: {
            cover: "https://img/c.png",
            hide: ["rhythm", 4],
            add: [{ type: "links", items: [{ label: "Win", url: "https://x/a.exe" }, { label: 3 }] }, { title: "no type" }],
          },
          p2: "garbage",
        },
      },
    });
    expect(s.root.sections).toEqual([{ type: "hero" }]);
    expect(s.projects.p1).toEqual({
      cover: "https://img/c.png",
      hide: ["rhythm"],
      add: [{ type: "links", items: [{ label: "Win", url: "https://x/a.exe" }] }],
    });
    expect(s.projects.p2).toBeUndefined();
  });
});

describe("resolveProjectHome", () => {
  const root = { sections: [{ type: "hero" }, { type: "actions" }, { type: "lanes" }, { type: "rhythm" }] };

  it("hides, patches and inserts after an anchor", () => {
    const r = resolveProjectHome(root, {
      hide: ["rhythm"],
      patch: { lanes: { title: "Now playing" } },
      add: [{ type: "links", id: "downloads", title: "Download", after: "actions", items: [] }],
      accent: "#4cc2ff",
    });
    expect(r.sections.map((s) => s.id)).toEqual(["hero", "actions", "downloads", "lanes"]);
    expect(r.sections[3]).toMatchObject({ type: "lanes", title: "Now playing" });
    expect(r.accent).toBe("#4cc2ff");
    expect(r.cover).toBeNull();
  });

  it("appends without an anchor and keeps ids unique", () => {
    const r = resolveProjectHome(root, { add: [{ type: "markdown" }, { type: "markdown" }, { type: "hero" }] });
    expect(r.sections.map((s) => s.id)).toEqual(["hero", "actions", "lanes", "rhythm", "markdown", "markdown-2", "hero-2"]);
  });

  it("is the root itself when a project has no override", () => {
    expect(resolveProjectHome(root, undefined).sections.map((s) => s.id)).toEqual(["hero", "actions", "lanes", "rhythm"]);
  });
});

describe("writeProjectHomeSettings", () => {
  it("keeps unrelated workspace settings and never stores the default root", () => {
    const next = readProjectHomeSettings({});
    expect(writeProjectHomeSettings({ other: true }, next)).toEqual({
      other: true,
      project_home: { version: 1, projects: {} },
    });
  });

  it("stores a customized root", () => {
    const next = { ...readProjectHomeSettings({}), root: { sections: [{ type: "hero" }] } };
    expect(writeProjectHomeSettings({}, next).project_home).toMatchObject({ root: { sections: [{ type: "hero" }] } });
  });

  it("reads cover attribution and only resolves it alongside a cover", () => {
    const s = readProjectHomeSettings({
      project_home: { projects: { p1: { cover: "/uploads/a.jpg", cover_credit: "Ann · CC BY 4.0", cover_source: "https://x" }, p2: { cover_credit: "orphan" } } },
    });
    expect(resolveProjectHome(s.root, s.projects.p1)).toMatchObject({ cover: "/uploads/a.jpg", coverCredit: "Ann · CC BY 4.0", coverSource: "https://x" });
    expect(resolveProjectHome(s.root, s.projects.p2).coverCredit).toBeNull();
  });
});
