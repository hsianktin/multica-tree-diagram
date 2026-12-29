// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseWithFallback } from "../api/schema";
import { ComputeSnapshotSchema } from "./schema";
import type { ComputeSnapshot } from "./types";

const parse = (raw: unknown) =>
  parseWithFallback<ComputeSnapshot>(raw, ComputeSnapshotSchema, { hosts: [], jobs: [] }, {
    endpoint: "GET /api/compute",
  });

describe("ComputeSnapshotSchema", () => {
  it("parses a daemon snapshot with defaults for missing numbers", () => {
    const out = parse({
      hosts: [{ daemon_id: "d1", hostname: "demo1", host: { cpus: 12 }, reported_at: "x", online: true }],
      jobs: [
        {
          id: "j1",
          workload: "sim",
          class: "test",
          status: "running",
          owner_issue_id: "i1", project_id: "p", project_title: "Plan", node_id: "n", node_title: "Estimate", issue_title: "Fit",
          owner_agent_id: "a1", issue_assignee_agent_id: "a2", issue_assignee_agent_name: "recipient",
          created_at: "2026-11-15T00:00:00Z",
          progress: { done: 5, total: 10, percent: 50, trend: "steady", rate_series: [{ t: "x", rate: 1 }] },
          resources: { cpu_util: 0.98, rss_bytes: 1024, series: [] },
          future_field: { anything: true },
        },
      ],
    });
    expect(out.hosts[0]?.host.cpus).toBe(12);
    expect(out.hosts[0]?.host.mem_total_bytes).toBe(0);
    expect(out.jobs[0]).toMatchObject({ project_id: "p", node_id: "n", node_title: "Estimate", issue_title: "Fit" });
    expect(out.jobs[0]).toMatchObject({ owner_agent_id: "a1", issue_assignee_agent_id: "a2", issue_assignee_agent_name: "recipient" });
    expect(out.jobs[0]?.progress?.percent).toBe(50);
    expect(out.jobs[0]?.resources?.peak_rss_bytes).toBe(0);
    expect(out.jobs[0]?.cancel_pending).toBe(false);
  });

  it("drops malformed entries instead of failing the response", () => {
    const out = parse({
      hosts: [{ hostname: "no daemon id" }, "garbage"],
      jobs: [{ id: "" }, null, { id: "ok", node_id: 42, node_title: {}, issue_assignee_agent_id: 42, issue_assignee_agent_name: {}, progress: "bad", resources: 7, exit: [] }],
    });
    expect(out.hosts).toHaveLength(0);
    expect(out.jobs.map((j) => j.id)).toEqual(["ok"]);
    expect(out.jobs[0]?.node_id).toBeUndefined();
    expect(out.jobs[0]?.node_title).toBeUndefined();
    expect(out.jobs[0]?.issue_assignee_agent_id).toBeUndefined();
    expect(out.jobs[0]?.issue_assignee_agent_name).toBeUndefined();
    expect(out.jobs[0]?.progress).toBeUndefined();
    expect(out.jobs[0]?.resources).toBeUndefined();
  });

  it("reads machine grouping and tolerates hosts from older servers", () => {
    const out = parse({
      hosts: [
        { daemon_id: "web", daemon_ids: ["main", "web", 7, ""], machine_id: "m1", hostname: "demo1", host: {}, reported_at: "x" },
        { daemon_id: "old", hostname: "lab-b", host: {}, reported_at: "x" },
        { daemon_id: "bad", daemon_ids: "web", machine_id: 42, hostname: "h", host: {}, reported_at: "x" },
      ],
    });
    expect(out.hosts.map((h) => [h.daemon_ids, h.machine_id])).toEqual([
      [["main", "web"], "m1"],
      [[], undefined],
      [[], undefined],
    ]);
  });

  it("reads compute-only hosts and fingerprints leniently", () => {
    const out = parse({
      hosts: [
        {
          daemon_id: "ms",
          hostname: "lab-b",
          compute_only: true,
          reported_at: "x",
          host: {
            cpus: 32,
            compute_only: true,
            fingerprint: { cpu_model: "Ryzen", isa_level: "x86-64-v4", tools: { julia: "1.11.3", node: 22, python3: "" } },
          },
        },
        { daemon_id: "old", hostname: "demo1", compute_only: "yes", reported_at: "x", host: { fingerprint: "bad" } },
        { daemon_id: "bad-tools", hostname: "h", reported_at: "x", host: { fingerprint: { tools: [1, 2] } } },
      ],
      jobs: [
        { id: "j", code_revision: "abc", dirty: true, fingerprint: { isa_level: "x86-64-v3", tools: { julia: "1.11.3" } } },
        { id: "k", dirty: "maybe", fingerprint: 5 },
      ],
    });
    expect(out.hosts[0]?.compute_only).toBe(true);
    expect(out.hosts[0]?.host.compute_only).toBe(true);
    expect(out.hosts[0]?.host.fingerprint?.tools).toEqual({ julia: "1.11.3" });
    expect(out.hosts[1]?.compute_only).toBe(false);
    expect(out.hosts[1]?.host.fingerprint).toBeUndefined();
    expect(out.hosts[2]?.host.fingerprint?.tools).toEqual({});
    expect(out.jobs[0]?.fingerprint?.isa_level).toBe("x86-64-v3");
    expect(out.jobs[0]?.code_revision).toBe("abc");
    expect(out.jobs[0]?.dirty).toBe(true);
    expect(out.jobs[1]?.dirty).toBe(false);
    expect(out.jobs[1]?.fingerprint).toBeUndefined();
  });

  it("reads placement leniently", () => {
    const out = parse({
      hosts: [
        { daemon_id: "ms", hostname: "lab-b", reported_at: "x", host: {}, accepts_placement: true, shared_root: "/mnt/storage" },
        { daemon_id: "old", hostname: "demo1", reported_at: "x", host: {}, accepts_placement: "yes", shared_root: 7 },
      ],
      jobs: [
        {
          id: "p",
          placement: { pending: false, shared_workdir: "/mnt/storage/p", staging: { files: 2, bytes: "big", seconds: 1 }, copy_back: { error: "EIO" } },
        },
        { id: "q", placement: { pending: true } },
        { id: "r", placement: "bad" },
      ],
    });
    expect(out.hosts.map((h) => [h.accepts_placement, h.shared_root])).toEqual([
      [true, "/mnt/storage"],
      [false, undefined],
    ]);
    expect(out.jobs[0]?.placement?.staging).toMatchObject({ files: 2, bytes: 0, seconds: 1 });
    expect(out.jobs[0]?.placement?.copy_back?.error).toBe("EIO");
    expect(out.jobs[1]?.placement?.pending).toBe(true);
    expect(out.jobs[2]?.placement).toBeUndefined();
  });

  it("reads gang parts leniently", () => {
    const out = parse({
      hosts: [],
      jobs: [
        {
          id: "m",
          class: "test",
          gang: { id: "g1", role: "master", master_job_id: "m", members: [{ job_id: "w", host: "lab-b", workers: "8" }, "junk"] },
        },
        { id: "w", class: "worker", gang: { id: "g1", role: "worker", master_job_id: "m", master_host: "demo1", workers: 8 } },
        { id: "x", gang: { role: "worker" } },
        { id: "y", gang: 7 },
      ],
    });
    expect(out.jobs).toHaveLength(4);
    expect(out.jobs[0]?.gang?.members).toEqual([]);
    expect(out.jobs[1]?.gang).toMatchObject({ role: "worker", workers: 8, master_host: "demo1", members: [] });
    expect(out.jobs[2]?.gang).toBeUndefined();
    expect(out.jobs[3]?.gang).toBeUndefined();
  });

  it("falls back to an empty snapshot for a non-object response", () => {
    expect(parse("oops")).toEqual({ hosts: [], jobs: [] });
    expect(parse({})).toEqual({ hosts: [], jobs: [] });
  });
});
