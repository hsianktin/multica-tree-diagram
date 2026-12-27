package agentquota

import (
	"strings"
	"testing"
	"time"
)

func TestReviewDispatchCarriedGroupTime(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	prior := now.Add(-time.Hour).Format(time.RFC3339)
	live := now.Format(time.RFC3339)
	group := func(name string, val float64) AntigravityGroup {
		return AntigravityGroup{Name: name, Windows: []AntigravityWindow{{Name: "5 hours", Window: "5h", Remaining: &val}, {Name: "Weekly", Window: "weekly", Remaining: &val}}}
	}
	current := []AntigravityGroup{group("Gemini", 62), {Name: "Claude/GPT"}}
	var response Response
	SetAntigravity(&response, &AntigravityReading{ReadAt: live, Groups: current}, now, now)
	first := response.AllowanceFor("agy")
	if len(first) != 2 || first[1].Tightest != nil || first[1].Status == "available" || len(first[1].Windows) != 2 {
		t.Fatalf("first read: %+v", first)
	}
	previous := []AntigravityGroup{group("Gemini", 80), group("Claude/GPT", 0)}
	merged := MergeAntigravityGroups(current, previous, prior, now)
	SetAntigravity(&response, &AntigravityReading{ReadAt: live, Groups: merged}, now, now)
	sources := response.AllowanceFor("agy")
	if len(sources) != 2 {
		t.Fatal(sources)
	}
	for _, src := range sources {
		t.Logf("%s status=%s remaining=%g read_at=%s error=%s", src.Group, src.Status, *src.Tightest.Remaining, *src.ReadAt, src.Error)
	}
	if sources[1].Status != "stale" || *sources[1].ReadAt != prior {
		t.Errorf("carried group's read_at must be %s; got %s", prior, *sources[1].ReadAt)
	}
}

// A carried group does not make the freshly read group stale, its gap is
// named on the carried source only, and a complete refresh restores both
// groups to current readings with the new time and no gap.
func TestDispatchCarriedGroupKeepsFreshGroupCurrentAndRecovers(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	prior, live := now.Add(-time.Hour).Format(time.RFC3339), now.Format(time.RFC3339)
	group := func(name string, val float64) AntigravityGroup {
		return AntigravityGroup{Name: name, Windows: []AntigravityWindow{{Name: "5 hours", Window: "5h", Remaining: &val}, {Name: "Weekly", Window: "weekly", Remaining: &val}}}
	}
	merged := MergeAntigravityGroups([]AntigravityGroup{group("Gemini", 62), {Name: "Claude/GPT"}}, []AntigravityGroup{group("Gemini", 80), group("Claude/GPT", 0)}, prior, now)
	var response Response
	SetAntigravity(&response, &AntigravityReading{ReadAt: live, Groups: merged}, now, now)
	if pq := response.Providers["antigravity"]; !pq.Incomplete || !pq.Stale || pq.Error == "" {
		t.Fatalf("provider summary must stay stale and incomplete: %+v", pq)
	}
	sources := response.AllowanceFor("agy")
	gem, cg := sources[0], sources[1]
	if gem.Status != AllowanceAvailable || gem.Incomplete || gem.Error != "" || *gem.ReadAt != live || *gem.Tightest.Remaining != 62 {
		t.Errorf("fresh group = %+v", gem)
	}
	if cg.Status != AllowanceStale || !cg.Incomplete || !strings.Contains(cg.Error, prior) || *cg.ReadAt != prior || *cg.Tightest.Remaining != 0 {
		t.Errorf("carried group = %+v", cg)
	}

	later := now.Add(time.Hour)
	fresh := later.Format(time.RFC3339)
	recovered := MergeAntigravityGroups([]AntigravityGroup{group("Gemini", 55), group("Claude/GPT", 40)}, merged, live, later)
	SetAntigravity(&response, &AntigravityReading{ReadAt: fresh, Groups: recovered}, later, later)
	if pq := response.Providers["antigravity"]; pq.Incomplete || pq.Stale || pq.Error != "" {
		t.Fatalf("complete refresh must clear the summary: %+v", pq)
	}
	for _, src := range response.AllowanceFor("agy") {
		if src.Status != AllowanceAvailable || src.Incomplete || src.Error != "" || *src.ReadAt != fresh {
			t.Errorf("recovered %s = %+v", src.Group, src)
		}
	}
}

// A failed refresh still marks every group stale with the reading's error,
// and a carried group adds its own gap after it.
func TestDispatchCarriedGroupUnderFailedRefresh(t *testing.T) {
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	prior, live := now.Add(-time.Hour).Format(time.RFC3339), now.Format(time.RFC3339)
	val := 30.0
	gem := AntigravityGroup{Name: "Gemini", Windows: []AntigravityWindow{{Name: "5 hours", Window: "5h", Remaining: &val}, {Name: "Weekly", Window: "weekly", Remaining: &val}}}
	carried := gem
	carried.Name, carried.ReadAt, carried.Stale = "Claude/GPT", prior, true
	var response Response
	SetAntigravity(&response, &AntigravityReading{ReadAt: live, Error: "agy usage timed out", Groups: []AntigravityGroup{gem, carried}}, now, now)
	sources := response.AllowanceFor("agy")
	for _, src := range sources {
		if src.Status != AllowanceStale || !strings.HasPrefix(src.Error, "agy usage timed out") {
			t.Errorf("%s = %+v", src.Group, src)
		}
	}
	if !sources[1].Incomplete || *sources[1].ReadAt != prior || sources[0].Incomplete || *sources[0].ReadAt != live {
		t.Errorf("group times and gaps = %+v", sources)
	}
}
