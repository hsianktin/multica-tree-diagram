package daemon

import (
	"context"
	"fmt"
	"net"
	"time"
)

// Compute-only mode (DEMO1-1184).
//
// A compute-only daemon turns a machine into a pure compute host. It
// registers no agent runtimes, so the server has nothing to route a task to,
// and it never starts the task poll, heartbeat or wakeup loops. What remains
// is the durable-compute supervisor, the compute report loop that publishes
// the host snapshot (with its machine id and environment fingerprint) to every
// workspace the account belongs to, token renewal and the self-update loop.

// computeOnlyWorkspaceSyncInterval is how often a compute-only daemon refreshes
// the set of workspaces it reports to.
const computeOnlyWorkspaceSyncInterval = 5 * time.Minute

func (d *Daemon) runComputeOnly(ctx context.Context, healthLn net.Listener) error {
	d.logger.Info("compute-only mode: no agent runtimes are registered and no tasks are claimed")
	go d.serveHealth(ctx, healthLn, time.Now())

	d.tryRenewToken(ctx)
	if err := d.syncComputeOnlyWorkspaces(ctx); err != nil {
		return err
	}

	go d.computeOnlyWorkspaceSyncLoop(ctx)
	go d.computeReportLoop(ctx)
	go d.autoUpdateLoop(ctx)
	go d.tokenRenewalLoop(ctx)

	d.ready.Store(true)
	<-ctx.Done()
	return ctx.Err()
}

// syncComputeOnlyWorkspaces tracks every workspace the account belongs to,
// with no runtimes, so the compute report loop reports to each of them. It
// never calls the register endpoint.
func (d *Daemon) syncComputeOnlyWorkspaces(ctx context.Context) error {
	apiCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	workspaces, err := d.client.ListWorkspaces(apiCtx)
	if err != nil {
		return fmt.Errorf("list workspaces: %w", err)
	}
	live := make(map[string]bool, len(workspaces))
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, ws := range workspaces {
		live[ws.ID] = true
		if _, ok := d.workspaces[ws.ID]; !ok {
			d.workspaces[ws.ID] = newWorkspaceState(ws.ID, nil, "", nil, nil)
			d.logger.Info("compute-only: reporting to workspace", "workspace_id", ws.ID, "name", ws.Name)
		}
	}
	for id := range d.workspaces {
		if !live[id] {
			delete(d.workspaces, id)
			d.logger.Info("compute-only: stopped reporting to workspace", "workspace_id", id)
		}
	}
	return nil
}

func (d *Daemon) computeOnlyWorkspaceSyncLoop(ctx context.Context) {
	ticker := time.NewTicker(computeOnlyWorkspaceSyncInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := d.syncComputeOnlyWorkspaces(ctx); err != nil {
				d.logger.Debug("compute-only workspace sync failed", "error", err)
			}
		}
	}
}
