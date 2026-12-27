# Isolated harness

This package is a side-effect-free pre-deployment harness. `SimulatorConfig`
uses an isolated runtime/project/notification namespace and three role-specific
contracts. `Handle` binds events to deterministic `(issue, agent, role)`
thread/context IDs, coalesces duplicate event IDs, enforces one active run per
binding, and freezes dispatch while blocked until a recovery event arrives.

## Reasoning-tree and issue granularity gates

`RegisterNode(id, parentID, NodeSpec)` requires every root and child node to
declare one scalar goal plus `deliverable`, `acceptance`, `dependency`, and
`stop_condition`. A tree has exactly one root; children must reference an
already registered parent. A node represents a macro objective and may own
many concrete issues through `BindIssueToNode`; each issue belongs to exactly
one node, and rebinding an issue to another node is rejected. Events whose
issue is not bound to a node are rejected as `orphan_issue`. Every bound issue
keeps its own canonical `(issue, agent, role)` thread/context and run, even
when several issues share a node. `SetSuccessor` accepts one forward successor
per node and rejects alternate successors, shared successor targets, self
edges, and cycles. `ValidateTree` checks the structural invariants and that
every node/issue binding is consistent in both directions.

A `node-manager` decision packet must name the canonical recipient:
`main-agent` for the root node, or `node-manager:<parent-node-id>` for a child.
Any other recipient is rejected as `noncanonical_handoff`.

## Execution gates enforced by `Handle` / `Replay`

- canonical `(issue, agent, role)` thread and context IDs; requests for another
  thread are merged into the canonical one and recorded as `duplicate_thread`;
- one active run per issue, with `concurrent_run` rejecting a second binding;
- duplicate event IDs are coalesced (`duplicate_event`), and a second accept for
  an issue is rejected (`duplicate_accept`);
- a `blocked` issue freezes dispatch (`dispatch_while_blocked`) until an
  explicit `resume`/`recovery`, `reassign`, or `blocked` decision with a valid
  packet arrives;
- settlement and decision events require the full structured handoff packet
  (`decision`, `rationale`, `evidence`, `next_action`, `recipient`), otherwise
  they are rejected as `invalid_handoff`;
- node-manager handoffs must use the canonical recipient
  (`noncanonical_handoff`);
- every event issue must belong to exactly one reasoning node
  (`orphan_issue`); a node may own many issues.

## DEMO1-3594 audit rerun

`newDEMO13594Harness` registers root DEMO1-3595, children DEMO1-3596 and
DEMO1-3597 with full node specs, binds one backing issue per node, and sets the
single successor child-A -> child-B. `Replay` then processes the recorded
DEMO1-3594 failure events. `TestDEMO13594AuditReport` verifies all gates and,
when `HARNESS_AUDIT_REPORT` is set, writes the machine-readable audit report.

```bash
cd server
go test ./pkg/agent/isolatedharness -v -count=1
HARNESS_AUDIT_REPORT=... go test ./pkg/agent/isolatedharness -run TestDEMO13594AuditReport -count=1
go vet ./pkg/agent/isolatedharness
```

This package never starts a provider and never touches production projects,
notifications or deployments.

## Production-wired integration

The real `AutopilotService` dispatch boundary exposes `SetDispatchAdmission`.
An isolated harness can be attached without importing service internals:

```go
h, _ := isolatedharness.New(isolatedharness.SimulatorConfig())
svc.SetDispatchAdmission(h.AdmissionFunc())
```

The callback runs before the durable autopilot run is created and rejects the
dispatch when a gate fails. The caller must register the production issue/node
bindings in the harness before enabling it. This is the production-wired
verification seam. The replay tests and tarball remain package-only artifacts
until an owner explicitly configures this callback for a deployment candidate.
