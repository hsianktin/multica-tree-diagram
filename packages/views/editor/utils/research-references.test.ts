// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  parseResearchReferenceHref,
  preprocessResearchReferences,
} from "@multica/ui/markdown";
import { preprocessMarkdown } from "./preprocess";

/**
 * Pure detector for plain-text research references. Lives in
 * @multica/ui/markdown (no test runner there), exercised here. Resolution and
 * navigation are covered in rich-content/research-reference-links.test.tsx.
 */
const ID = "4c59f621-4e8a-45b7-a4a2-dc1a958018d5";

describe("preprocessResearchReferences", () => {
  it("recognizes full node IDs only in prose and preserves the label", () => {
    const label = `Node: ${ID.toUpperCase()}`;
    const text = [label, `\`node ${ID}\``, `$node ${ID}$`, `[node ${ID}](mention://issue/${ID})`].join(" ");
    expect(preprocessMarkdown(text, { cdnDomain: "" })).toBe(text);
    expect(preprocessMarkdown(text, { cdnDomain: "", autolinkIssueIdentifiers: true })).toBe(
      text.replace(label, `[${label}](mention://node/${ID})`),
    );
  });

  it("links a consensus reference and keeps the author's text as the label", () => {
    expect(preprocessResearchReferences(`See consensus ${ID} for the bound.`)).toBe(
      `See [consensus ${ID}](mention://consensus/${ID}) for the bound.`,
    );
  });

  it("accepts the entry form, a colon, the 8-character short id and upper-case hex", () => {
    expect(preprocessResearchReferences("Consensus entry 4C59F621.")).toBe(
      "[Consensus entry 4C59F621](mention://consensus/4c59f621).",
    );
    expect(preprocessResearchReferences(`consensus: ${ID}`)).toBe(
      `[consensus: ${ID}](mention://consensus/${ID})`,
    );
  });

  it("keeps status and final reports with the same version distinct", () => {
    expect(preprocessResearchReferences("Compare status report v3 with final report v3.")).toBe(
      "Compare [status report v3](mention://report/status/3) with [final report v3](mention://report/final/3).",
    );
    expect(preprocessResearchReferences("Status report S12")).toBe(
      "[Status report S12](mention://report/status/12)",
    );
  });

  it("leaves prose that only looks like a reference alone", () => {
    for (const text of [
      "node 4c59f621",
      `node ${ID.slice(0, -1)}`,
      `node ${ID}-extra`,
      `anode ${ID}`,
      `node ${ID}.txt`,
      `/node ${ID}/x`,
      "the final report 3 weeks late",
      "final report S3",
      "status report v0",
      "consensus about 4c59f62",
      "consensus 4c59f621a",
      "status report v3.1",
      "status report v3x",
      "reached consensus quickly",
    ]) {
      expect(preprocessResearchReferences(text)).toBe(text);
    }
  });

  it("leaves code spans, code blocks, math and existing links alone", () => {
    const text = [
      "`status report v3`",
      "```",
      `consensus ${ID}`,
      "```",
      "[final report v3](https://example.com/r)",
      "$status report v3$",
      "status report v3",
    ].join("\n");
    expect(preprocessResearchReferences(text)).toBe(
      text.replace(/status report v3$/, "[status report v3](mention://report/status/3)"),
    );
  });

  it("leaves references inside URLs and paths alone", () => {
    const text = `https://example.com/consensus ${ID}/x and docs/status report v3/`;
    expect(preprocessResearchReferences(text)).toBe(text);
  });
});

describe("parseResearchReferenceHref", () => {
  it("round-trips the hrefs the preprocessor writes", () => {
    expect(parseResearchReferenceHref(`mention://node/${ID}`)).toEqual({ kind: "node", id: ID });
    expect(parseResearchReferenceHref(`mention://consensus/${ID}`)).toEqual({ kind: "consensus", id: ID });
    expect(parseResearchReferenceHref("mention://consensus/4c59f621")).toEqual({ kind: "consensus", id: "4c59f621" });
    expect(parseResearchReferenceHref("mention://report/final/3")).toEqual({
      kind: "report",
      reportKind: "final",
      version: 3,
    });
  });

  it("rejects anything else", () => {
    for (const href of [
      "mention://node/4c59f621",
      `mention://node/${ID}/extra`,
      `mention://node/${ID}?issue=1`,
      `mention://node/${ID}#fragment`,
      "mention://consensus/4c59",
      "mention://consensus/../../x",
      "mention://report/draft/3",
      "mention://report/status/0",
      "mention://report/status/3?x=1",
      "mention://issue/MUL-1",
    ]) {
      expect(parseResearchReferenceHref(href)).toBeNull();
    }
  });
});

describe("preprocessMarkdown opt-in", () => {
  it("rewrites references only for the readonly renderer", () => {
    expect(preprocessMarkdown("status report v3", { cdnDomain: "" })).toBe("status report v3");
    expect(preprocessMarkdown("status report v3", { cdnDomain: "", autolinkIssueIdentifiers: true })).toBe(
      "[status report v3](mention://report/status/3)",
    );
  });
});
