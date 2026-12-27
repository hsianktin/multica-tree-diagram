package testdb

import "testing"

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		ci, ok    bool
	}{
		{"default", DefaultURL, false, true},
		{"production", "postgres://multica:multica@localhost:5432/multica", false, false},
		{"production, other database", "postgres://u:p@127.0.0.1:5432/scratch", false, false},
		{"production over IPv6", "postgres://u:p@[::1]:5432/multica", false, false},
		{"port omitted", "postgres://u:p@localhost/multica", false, false},
		{"query overrides authority", "postgres://u:p@localhost:15432/multica?port=5432", false, false},
		{"keyword form", "host=localhost port=5432 user=u dbname=multica", false, false},
		{"disposable container", "postgres://u:p@127.0.0.1:33037/multica", false, true},
		{"remote", "postgres://u:p@db.example.com:5432/multica", false, true},
		{"CI service container", "postgres://multica:multica@localhost:5432/multica", true, true},
		{"malformed", "postgres://u:p@localhost:notaport/x", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := check(tc.url, tc.ci); (err == nil) != tc.ok {
				t.Errorf("check(%q, ci=%v) = %v, want ok=%v", tc.url, tc.ci, err, tc.ok)
			}
		})
	}
}

func TestURLPanicsOnProduction(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("DATABASE_URL", "postgres://multica:multica@localhost:5432/multica")
	defer func() {
		if recover() == nil {
			t.Error("URL returned the production database instead of panicking")
		}
	}()
	URL()
}
