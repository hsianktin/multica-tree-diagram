package handler

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"
)

// walkTimeline follows next_cursor from the newest page to the end and returns
// the pages in request order.
func walkTimeline(t *testing.T, issueID string, limit int) []timelinePaginatedResponse {
	t.Helper()
	query := "limit=" + strconv.Itoa(limit)
	var pages []timelinePaginatedResponse
	for {
		page, status := fetchTimelineWrapped(t, issueID, query)
		if status != http.StatusOK {
			t.Fatalf("page %d (%s): status = %d, want 200", len(pages), query, status)
		}
		if page.HasMoreBefore != (page.NextCursor != nil) {
			t.Fatalf("page %d: has_more_before = %v but next_cursor = %v", len(pages), page.HasMoreBefore, page.NextCursor)
		}
		pages = append(pages, page)
		if page.NextCursor == nil {
			return pages
		}
		if len(pages) > 50 {
			t.Fatal("cursor walk did not terminate")
		}
		query = "limit=" + strconv.Itoa(limit) + "&before=" + url.QueryEscape(*page.NextCursor)
	}
}

func timelineIDCounts(pages ...timelinePaginatedResponse) map[string]int {
	counts := map[string]int{}
	for _, page := range pages {
		for _, e := range page.Entries {
			counts[e.ID]++
		}
	}
	return counts
}

func TestListTimeline_PageBoundaries(t *testing.T) {
	for _, tc := range []struct{ comments, activities, pages int }{
		{0, 0, 1}, {1, 0, 1}, {60, 0, 1}, {61, 0, 2}, {120, 0, 2}, {121, 0, 3},
		// The kinds run out at different depths. The exhausted one must not
		// come back on later pages.
		{5, 130, 3}, {130, 5, 3},
	} {
		t.Run(strconv.Itoa(tc.comments)+"c"+strconv.Itoa(tc.activities)+"a", func(t *testing.T) {
			issueID := createIssueForTimeline(t, "page boundaries")
			start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
			bulkSeedComments(t, issueID, start, tc.comments)
			bulkSeedActivities(t, issueID, start, tc.activities)

			pages := walkTimeline(t, issueID, 60)
			if len(pages) != tc.pages {
				t.Errorf("pages = %d, want %d", len(pages), tc.pages)
			}
			counts := timelineIDCounts(pages...)
			if want := tc.comments + tc.activities; len(counts) != want {
				t.Errorf("distinct entries = %d, want %d", len(counts), want)
			}
			for id, n := range counts {
				if n != 1 {
					t.Errorf("entry %s returned %d times", id, n)
				}
			}
		})
	}
}

// Rows that share one created_at are ordered by id alone, so a cursor that
// carried only a timestamp would skip or repeat them.
func TestListTimeline_CursorSplitsIdenticalTimestamps(t *testing.T) {
	issueID := createIssueForTimeline(t, "identical timestamps")
	at := time.Now().UTC().Add(-time.Hour)
	for range 7 {
		seedComment(t, issueID, at, "same instant", nil)
	}
	counts := timelineIDCounts(walkTimeline(t, issueID, 3)...)
	if len(counts) != 7 {
		t.Fatalf("distinct entries = %d, want 7", len(counts))
	}
	for id, n := range counts {
		if n != 1 {
			t.Errorf("entry %s returned %d times", id, n)
		}
	}
}

// An offset cursor shifts when rows arrive or disappear between two reads; a
// keyset cursor must return the same page.
func TestListTimeline_CursorIsStableUnderWrites(t *testing.T) {
	issueID := createIssueForTimeline(t, "stable cursor")
	start := time.Now().UTC().Add(-time.Hour)
	var ids []string
	for i := range 9 {
		ids = append(ids, seedComment(t, issueID, start.Add(time.Duration(i)*time.Second), "c", nil))
	}
	first, _ := fetchTimelineWrapped(t, issueID, "limit=3")
	if first.NextCursor == nil {
		t.Fatal("first page has no next_cursor")
	}
	seedComment(t, issueID, start.Add(time.Minute), "arrived later", nil)
	for _, id := range ids[7:] {
		if _, err := testPool.Exec(t.Context(), `DELETE FROM comment WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
	}
	second, _ := fetchTimelineWrapped(t, issueID, "limit=3&before="+url.QueryEscape(*first.NextCursor))
	want := []string{ids[5], ids[4], ids[3]}
	if len(second.Entries) != len(want) {
		t.Fatalf("second page has %d entries, want %d", len(second.Entries), len(want))
	}
	for i, id := range want {
		if second.Entries[i].ID != id {
			t.Errorf("entry %d = %s, want %s", i, second.Entries[i].ID, id)
		}
	}
}

// `from` re-reads what a client already holds, plus whatever is new, and hands
// back a cursor that continues from the same place.
func TestListTimeline_FromCursorRefreshesLoadedWindow(t *testing.T) {
	issueID := createIssueForTimeline(t, "from cursor")
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	bulkSeedComments(t, issueID, start, 10)
	bulkSeedActivities(t, issueID, start, 4)

	first, _ := fetchTimelineWrapped(t, issueID, "limit=3")
	second, _ := fetchTimelineWrapped(t, issueID, "limit=3&before="+url.QueryEscape(*first.NextCursor))
	if second.NextCursor == nil {
		t.Fatal("second page has no next_cursor")
	}
	added := seedComment(t, issueID, start.Add(time.Minute), "new", nil)

	fresh, status := fetchTimelineWrapped(t, issueID, "limit=2000&from="+url.QueryEscape(*second.NextCursor))
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	want := timelineIDCounts(first, second)
	want[added] = 1
	got := timelineIDCounts(fresh)
	if len(got) != len(want) {
		t.Errorf("entries = %d, want %d", len(got), len(want))
	}
	for id := range want {
		if got[id] != 1 {
			t.Errorf("entry %s returned %d times, want 1", id, got[id])
		}
	}
	// Comments still have history; activities ran out on the second page.
	if fresh.NextCursor == nil {
		t.Fatal("refreshed window lost its next_cursor")
	}
	rest, _ := fetchTimelineWrapped(t, issueID, "limit=60&before="+url.QueryEscape(*fresh.NextCursor))
	for id := range timelineIDCounts(rest) {
		if got[id] != 0 {
			t.Errorf("entry %s is in both the refreshed window and the next page", id)
		}
		got[id]++
	}
	if len(got) != 15 {
		t.Errorf("window plus rest = %d entries, want 15", len(got))
	}
}

// A page boundary that falls inside a thread must not orphan the replies, and
// the root restored from further back must not move the cursor.
func TestListTimeline_PagesKeepThreadsWhole(t *testing.T) {
	issueID := createIssueForTimeline(t, "threads across pages")
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	root := seedComment(t, issueID, start, "root", nil)
	bulkSeedComments(t, issueID, start.Add(time.Second), 8)
	bulkSeedReplies(t, issueID, root, start.Add(time.Minute), 5)

	pages := walkTimeline(t, issueID, 3)
	for _, page := range pages {
		assertNoOrphanedReplies(t, page.Entries)
	}
	if got := timelineIDCounts(pages[0])[root]; got != 1 {
		t.Errorf("first page holds the thread root %d times, want 1", got)
	}
	if got := len(timelineIDCounts(pages...)); got != 14 {
		t.Errorf("distinct entries = %d, want 14", got)
	}
}

func TestListTimeline_MalformedCursorIsRejected(t *testing.T) {
	issueID := createIssueForTimeline(t, "malformed cursor")
	noPosition := timelineCursor{}.encode()
	badID := timelineCursor{Comment: &timelinePosition{At: time.Now(), ID: "nope"}}.encode()
	for _, param := range []string{"before", "from"} {
		for _, cursor := range []string{"60", "%25%25", noPosition, badID} {
			if _, status := fetchTimelineWrapped(t, issueID, "limit=60&"+param+"="+cursor); status != http.StatusBadRequest {
				t.Errorf("%s=%s: status = %d, want 400", param, cursor, status)
			}
		}
	}
}

// A page also carries older comments that only complete a thread. Clients that
// render one chronological conversation need to know where the page starts.
func TestListTimeline_ReportsWhereLoadedCommentsStart(t *testing.T) {
	issueID := createIssueForTimeline(t, "first comment")
	start := time.Now().UTC().Add(-time.Hour)
	root := seedComment(t, issueID, start, "old root", nil)
	middle := seedComment(t, issueID, start.Add(time.Second), "between", nil)
	reply := seedComment(t, issueID, start.Add(2*time.Second), "late reply", &root)

	first, _ := fetchTimelineWrapped(t, issueID, "limit=1")
	if timelineIDCounts(first)[root] != 1 {
		t.Fatal("first page does not complete the thread")
	}
	if first.FirstCommentID == nil || *first.FirstCommentID != reply {
		t.Fatalf("first_comment_id = %v, want the reply %s", first.FirstCommentID, reply)
	}
	cursor := url.QueryEscape(*first.NextCursor)
	second, _ := fetchTimelineWrapped(t, issueID, "limit=1&before="+cursor)
	if second.FirstCommentID == nil || *second.FirstCommentID != middle {
		t.Fatalf("second page first_comment_id = %v, want %s", second.FirstCommentID, middle)
	}
	refresh, _ := fetchTimelineWrapped(t, issueID, "limit=50&from="+cursor)
	if refresh.FirstCommentID == nil || *refresh.FirstCommentID != reply {
		t.Fatalf("refresh first_comment_id = %v, want %s", refresh.FirstCommentID, reply)
	}
	all, _ := fetchTimelineWrapped(t, issueID, "limit=50")
	if all.FirstCommentID != nil {
		t.Fatalf("complete history first_comment_id = %s, want null", *all.FirstCommentID)
	}
}
