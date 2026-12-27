package handler

import (
	"slices"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestChangedComputeOwnersIgnoresRoutineReports(t *testing.T) {
	at := time.Now()
	job := func(id, status, owner string, ago time.Duration) service.FrontComputeJob {
		return service.FrontComputeJob{ID: id, Status: status, OwnerIssueID: owner, ReportedAt: at.Add(-ago)}
	}
	before := []service.FrontComputeJob{job("steady", "running", "i-steady", time.Minute), job("starts", "queued", "i-starts", time.Minute), job("ends", "running", "i-ends", time.Minute)}
	after := []service.FrontComputeJob{job("steady", "running", "i-steady", 0), job("starts", "running", "i-starts", 0), job("new", "queued", "i-new", 0)}
	got := changedComputeOwners(before, after)
	slices.Sort(got)
	// A newer report alone changes nothing; a state change, a finish and a
	// new job each recompute their owner's project.
	if want := []string{"i-ends", "i-new", "i-starts"}; !slices.Equal(got, want) {
		t.Fatalf("changed owners = %v, want %v", got, want)
	}
	if got := changedComputeOwners(after, after); len(got) != 0 {
		t.Fatalf("identical reports changed %v", got)
	}
}
