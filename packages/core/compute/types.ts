// Durable compute supervision snapshot (GET /api/compute). Every field is
// optional on the wire: the daemon owns the shape and installed clients may
// talk to newer daemons, so consumers default defensively.

export type ComputeTrend = "unknown" | "steady" | "slowing" | "stalled" | "complete";

export interface ComputeRatePoint {
  t: string;
  rate: number;
}

export interface ComputeProgress {
  done: number;
  total?: number;
  unit?: string;
  message?: string;
  percent?: number;
  rate_short: number;
  rate_long: number;
  rate_early: number;
  rate_slope_per_hour: number;
  eta_seconds?: number;
  trend: string;
  updated_at?: string;
  rate_series: ComputeRatePoint[];
}

export interface ComputeResourceSample {
  t: string;
  cpu_util: number;
  rss_bytes: number;
  read_bytes_per_s: number;
  write_bytes_per_s: number;
}

export interface ComputeResources {
  pinned_cpu?: number;
  cpu_util: number;
  rss_bytes: number;
  read_bytes_per_s: number;
  write_bytes_per_s: number;
  processes: number;
  peak_rss_bytes: number;
  cpu_seconds: number;
  wall_seconds: number;
  write_bytes: number;
  output_bytes: number;
  series: ComputeResourceSample[];
}

export interface ComputePrediction {
  peak_rss_bytes: number;
  cores: number;
  disk_bytes: number;
  wall_seconds: number;
  basis?: string;
}

export interface ComputeAdmission {
  decision: string;
  reason: string;
}

export interface ComputeActual {
  peak_rss_bytes: number;
  wall_seconds: number;
  rss_ratio?: number;
  wall_ratio?: number;
}

export interface ComputeExit {
  class: string;
  code: number;
  message?: string;
}

/** Toolchain and CPU a host runs, or a job ran, under (DEMO1-1184). */
export interface ComputeFingerprint {
  os?: string;
  arch?: string;
  cpu_model?: string;
  /** x86-64 micro-architecture level, e.g. "x86-64-v4". */
  isa_level?: string;
  kernel?: string;
  glibc?: string;
  /** Tool name (julia, python3, pypy3, node) → version. */
  tools: Record<string, string>;
  at?: string;
}

export interface ComputeJob {
  id: string;
  workload: string;
  class: string;
  status: string;
  status_text?: string;
  project_id?: string;
  project_title?: string;
  node_id?: string;
  node_title?: string;
  issue_title?: string;
  owner_issue_id: string;
  owner_agent_id: string;
  owner_agent_name?: string;
  issue_assignee_agent_id?: string;
  issue_assignee_agent_name?: string;
  created_at: string;
  started_at?: string;
  completed_at?: string;
  heartbeat_at?: string;
  exit?: ComputeExit;
  progress?: ComputeProgress;
  resources?: ComputeResources;
  prediction?: ComputePrediction;
  admission?: ComputeAdmission;
  actual?: ComputeActual;
  code_revision?: string;
  dirty: boolean;
  /** Environment the job last started under. */
  fingerprint?: ComputeFingerprint;
  cancel_pending: boolean;
  /** Set on a job placed on this host from another one (`--host`). */
  placement?: ComputePlacement;
  /** Set on the parts of a multi-host Julia gang (`--workers`). */
  gang?: ComputeGang;
  daemon_id?: string;
  hostname?: string;
}

/** One staging or copy-back pass of a placed job. */
export interface ComputeTransfer {
  files: number;
  bytes: number;
  skipped: number;
  seconds: number;
  error?: string;
  completed_at?: string;
}

/** One worker group of a gang: a job of class "worker" on its host. */
export interface ComputeGangMember {
  job_id: string;
  host: string;
  workers: number;
}

/** A job's part in a multi-host Julia gang. */
export interface ComputeGang {
  id: string;
  /** "master" or "worker". */
  role: string;
  master_job_id: string;
  master_host?: string;
  members: ComputeGangMember[];
  /** Worker groups only: how many julia workers this job runs. */
  workers?: number;
}

export interface ComputePlacement {
  /** The server has routed the job; the target daemon has not picked it up. */
  pending: boolean;
  /** Why this host was chosen. */
  reason?: string;
  shared_workdir?: string;
  shared_artifact_root?: string;
  staging?: ComputeTransfer;
  copy_back?: ComputeTransfer;
}

export interface ComputeHostSnapshot {
  hostname?: string;
  cpus: number;
  mem_total_bytes: number;
  mem_available_bytes: number;
  load1: number;
  disk_total_bytes: number;
  disk_free_bytes: number;
  jobs_running: number;
  jobs_queued: number;
  jobs_rss_bytes: number;
  reserved_bytes: number;
  jobs_cores: number;
  /** Daemon-reported flag; ComputeHost.compute_only is the merged value. */
  compute_only?: boolean;
  fingerprint?: ComputeFingerprint;
}

export interface ComputeHost {
  /** Most recently reporting daemon on this machine. */
  daemon_id: string;
  /** Every daemon whose report was merged into this host. */
  daemon_ids: string[];
  /** Hashed machine id; absent for daemons that predate machine grouping. */
  machine_id?: string;
  hostname: string;
  host: ComputeHostSnapshot;
  reported_at: string;
  online: boolean;
  /** Every daemon on the machine hosts no agent runtimes; it only runs jobs. */
  compute_only: boolean;
  /** A daemon on the machine runs jobs placed from other hosts. */
  accepts_placement: boolean;
  /** Path placed jobs must live under (the shared NFS namespace). */
  shared_root?: string;
}

export interface ComputeSnapshot {
  hosts: ComputeHost[];
  jobs: ComputeJob[];
}

/** Which jobs GET /api/compute returns; empty means the whole workspace. */
export interface ComputeScope {
  /** Compact workspace status bar snapshot without hosts or sample series. */
  activeOnly?: boolean;
  /** Jobs owned by this issue or any of its sub-issues. */
  issueId?: string;
  /** Jobs whose owning issue is in this project. */
  projectId?: string;
}
