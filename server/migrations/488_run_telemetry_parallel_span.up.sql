-- Separates a tool call's true lifetime from the run's exclusive wall clock.
--
-- The eight-state swimlane stacks durations, so its rows must tile the run: two
-- parallel tool calls cannot both be counted in full without inflating the total.
-- But a call's real latency is what an operator reads ("this Read took 2 s"), and
-- truncating it to the part it was the blocked-on call reported a 2 s read as 1 s.
--
-- Rows therefore come in two kinds. A parallelism=false row is the exclusive lane
-- and the only kind that sums to wall clock. A parallelism=true row carries a
-- call's real start-to-result interval when another call overlapped it; it shares
-- its clock with the lane and a run-total reader must skip it. Tool spans only:
-- model and wait intervals are never parallel.
ALTER TABLE run_telemetry_spans
    ADD COLUMN IF NOT EXISTS parallelism boolean NOT NULL DEFAULT false;
