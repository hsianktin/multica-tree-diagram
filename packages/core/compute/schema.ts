import { z } from "zod";

// Lenient parsing of the compute snapshot: numbers default to 0, unknown
// keys pass through, and a malformed job or host is dropped rather than
// failing the whole response.

const num = z.number().finite().catch(0).default(0);
const optNum = z.number().finite().optional().catch(undefined);
const str = z.string().catch("").default("");
const optStr = z.string().optional().catch(undefined);

const RatePointSchema = z.object({ t: z.string(), rate: num });

const ProgressSchema = z.object({
  done: num,
  total: optNum,
  unit: optStr,
  message: optStr,
  percent: optNum,
  rate_short: num,
  rate_long: num,
  rate_early: num,
  rate_slope_per_hour: num,
  eta_seconds: optNum,
  trend: z.string().catch("unknown").default("unknown"),
  updated_at: optStr,
  rate_series: z.array(RatePointSchema).catch([]).default([]),
});

const SampleSchema = z.object({
  t: z.string(),
  cpu_util: num,
  rss_bytes: num,
  read_bytes_per_s: num,
  write_bytes_per_s: num,
});

const ResourcesSchema = z.object({
  pinned_cpu: optNum,
  cpu_util: num,
  rss_bytes: num,
  read_bytes_per_s: num,
  write_bytes_per_s: num,
  processes: num,
  peak_rss_bytes: num,
  cpu_seconds: num,
  wall_seconds: num,
  write_bytes: num,
  output_bytes: num,
  series: z.array(SampleSchema).catch([]).default([]),
});

const optObject = <T extends z.ZodTypeAny>(schema: T) =>
  schema.optional().nullable().catch(undefined).transform((v) => v ?? undefined);

/** Tool name → version; non-string values are dropped. */
const ToolsSchema = z
  .record(z.string(), z.unknown())
  .catch({})
  .default({})
  .transform((tools) =>
    Object.fromEntries(
      Object.entries(tools).filter((e): e is [string, string] => typeof e[1] === "string" && e[1] !== ""),
    ),
  );

const FingerprintSchema = z.object({
  os: optStr,
  arch: optStr,
  cpu_model: optStr,
  isa_level: optStr,
  kernel: optStr,
  glibc: optStr,
  tools: ToolsSchema,
  at: optStr,
});

const TransferSchema = z.object({
  files: num,
  bytes: num,
  skipped: num,
  seconds: num,
  error: optStr,
  completed_at: optStr,
});

const PlacementSchema = z.object({
  pending: z.boolean().catch(false).default(false),
  reason: optStr,
  shared_workdir: optStr,
  shared_artifact_root: optStr,
  staging: optObject(TransferSchema),
  copy_back: optObject(TransferSchema),
});

const GangMemberSchema = z.object({ job_id: str, host: str, workers: num });

const GangSchema = z.object({
  id: z.string().min(1),
  role: str,
  master_job_id: str,
  master_host: optStr,
  members: z.array(GangMemberSchema).catch([]).default([]),
  workers: optNum,
});

export const ComputeJobSchema = z.object({
  id: z.string().min(1),
  workload: str,
  class: str,
  status: str,
  status_text: optStr,
  project_id: optStr,
  project_title: optStr,
  node_id: optStr,
  node_title: optStr,
  issue_title: optStr,
  owner_issue_id: str,
  owner_agent_id: str,
  owner_agent_name: optStr,
  issue_assignee_agent_id: optStr,
  issue_assignee_agent_name: optStr,
  created_at: str,
  started_at: optStr,
  completed_at: optStr,
  heartbeat_at: optStr,
  exit: optObject(z.object({ class: str, code: num, message: optStr })),
  progress: optObject(ProgressSchema),
  resources: optObject(ResourcesSchema),
  prediction: optObject(
    z.object({ peak_rss_bytes: num, cores: num, disk_bytes: num, wall_seconds: num, basis: optStr }),
  ),
  admission: optObject(z.object({ decision: str, reason: str })),
  actual: optObject(
    z.object({ peak_rss_bytes: num, wall_seconds: num, rss_ratio: optNum, wall_ratio: optNum }),
  ),
  code_revision: optStr,
  dirty: z.boolean().catch(false).default(false),
  fingerprint: optObject(FingerprintSchema),
  cancel_pending: z.boolean().catch(false).default(false),
  placement: optObject(PlacementSchema),
  gang: optObject(GangSchema),
  daemon_id: optStr,
  hostname: optStr,
});

const HostSnapshotSchema = z.object({
  hostname: optStr,
  cpus: num,
  mem_total_bytes: num,
  mem_available_bytes: num,
  load1: num,
  disk_total_bytes: num,
  disk_free_bytes: num,
  jobs_running: num,
  jobs_queued: num,
  jobs_rss_bytes: num,
  reserved_bytes: num,
  jobs_cores: num,
  compute_only: z.boolean().catch(false).default(false),
  fingerprint: optObject(FingerprintSchema),
});

export const ComputeHostSchema = z.object({
  daemon_id: z.string().min(1),
  daemon_ids: z
    .array(z.unknown())
    .catch([])
    .default([])
    .transform((ids) => ids.filter((id): id is string => typeof id === "string" && id !== "")),
  machine_id: optStr,
  hostname: str,
  host: z.unknown().transform((raw) => HostSnapshotSchema.parse(raw && typeof raw === "object" ? raw : {})),
  reported_at: str,
  online: z.boolean().catch(false).default(false),
  compute_only: z.boolean().catch(false).default(false),
  accepts_placement: z.boolean().catch(false).default(false),
  shared_root: optStr,
});

/** Drops entries that fail their schema instead of rejecting the array. */
function lenientArray<T extends z.ZodTypeAny>(item: T) {
  return z
    .array(z.unknown())
    .catch([])
    .default([])
    .transform((items) =>
      items.flatMap((raw) => {
        const parsed = item.safeParse(raw);
        return parsed.success ? [parsed.data as z.infer<T>] : [];
      }),
    );
}

export const ComputeSnapshotSchema = z.object({
  hosts: lenientArray(ComputeHostSchema),
  jobs: lenientArray(ComputeJobSchema),
});
