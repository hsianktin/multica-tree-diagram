// @vitest-environment node
import type { ConsensusEntity } from "@multica/core/api/schemas";
import { describe, expect, it } from "vitest";
import { buildConsensusWikilinks } from "./consensus-wikilinks";

function entry(id: string, title: string, summary = ""): ConsensusEntity {
  return {
    id, title, summary, workspace_id: "ws", project_id: "p", entity_type: "LEMMA",
    source_node_id: null, cited_node_ids: [], status: "valid", created_at: "", updated_at: "",
  };
}

describe("buildConsensusWikilinks", () => {
  it("keeps the two directions of a cycle, deduplicates aliases and never infers logical edges", () => {
    const a = entry("a", "Alpha", "**[[β]]** [[ β |Beta]] [[id:b]] #Data #data");
    const b = entry("b", "Β", "[[alpha]]");
    const graph = { entities: [a, b], edges: [] };
    expect(buildConsensusWikilinks(graph.entities)).toEqual({
      links: [{ from: "a", to: "b" }, { from: "b", to: "a" }],
      tagsById: new Map([["a", ["data"]], ["b", []]]),
    });
    expect(graph.edges).toEqual([]);
    expect(a.summary).toContain("[[ β |Beta]]");
  });

  it("matches Unicode titles and topics in prose, excluding escapes, anchors and numbers", () => {
    const a = entry("a", "Alpha", "见[[ Cafe\u0301 定理 ]]。#数学/分析 #E\u0301té #a-b_1 \\#escaped #123 file#anchor");
    const result = buildConsensusWikilinks([a, entry("b", "Café 定理")]);
    expect(result.tagsById.get("a")).toEqual(["数学/分析", "été", "a-b_1"]);
    expect(result.links).toEqual([{ from: "a", to: "b" }]);
  });

  it("never guesses between duplicate titles or resolves across projects or workspaces", () => {
    const a = entry("a", "A", "[[duplicate]] [[Other]] [[id:d]] [[id:e|foreign]]");
    const b = entry("b", "Duplicate");
    const c = entry("c", "DUPLICATE");
    const d = { ...entry("d", "Other"), project_id: "other" };
    const e = { ...entry("e", "Other"), workspace_id: "other" };
    expect(buildConsensusWikilinks([a, b, c, d, e]).links).toEqual([]);
    expect(buildConsensusWikilinks([a, b, { ...c, project_id: "other" }]).links)
      .toEqual([{ from: "a", to: "b" }]);
  });

  it("keeps stable references through renames and drops deleted targets without retargeting IDs", () => {
    const a = entry("a", "A", "[[Before]]");
    const b = entry("b", "Before");
    const c = entry("c", "C", "[[id:b|Before]]");
    expect(buildConsensusWikilinks([a, b, c]).links).toHaveLength(2);
    expect(buildConsensusWikilinks([a, { ...b, title: "After" }, c]).links)
      .toEqual([{ from: "c", to: "b" }]);
    expect(buildConsensusWikilinks([a, c, entry("d", "id:b")]).links).toEqual([]);
  });

  it("accepts a full UUID and resumes after HTML blocks without turning embeds into links", () => {
    const id = "12345678-1234-1234-1234-123456789abc";
    const a = entry("a", "A", `<pre>[[Beta]]</pre>\n\n![[Beta]] [[${id}|full ID]]`);
    expect(buildConsensusWikilinks([a, entry("b", "Beta"), entry(id, "Gamma")]).links)
      .toEqual([{ from: "a", to: id }]);
  });

  it("leaves code, math, links, images, escaped text and HTML anchors alone", () => {
    const a = entry("a", "A", [
      "\\[[Beta]] `[[Beta]] #code` $[[Beta]] #math$",
      "[**[[Beta]] #link**](https://example.org) ![[[Beta]]](x) [[Beta]](x)",
      "[[[Beta]] #ref][ref] <a href=\"foo\">[[Beta]] #html</a>",
      "", "[ref]: /path", "", "    [[Beta]] #indented", "",
      "~~~md", "[[Beta]] #fence", "~~~", "", "```", "[[Beta]] #unclosed",
    ].join("\n"));
    const index = buildConsensusWikilinks([a, entry("b", "Beta")]);
    expect(index.tagsById.get("a")).toEqual([]);
    expect(index.links).toEqual([]);
  });
});
