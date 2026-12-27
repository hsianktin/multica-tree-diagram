package migrations

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/testdb"
)

func TestConversationFilePinBackfillKeepsLegacyPins(t *testing.T) {
	dbURL := testdb.FromEnv()
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect to Postgres: %v", err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire Postgres connection: %v", err)
	}
	defer conn.Release()
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	// Temporary tables shadow the real ones on this connection only.
	exec(`SET search_path = pg_temp;
		CREATE TABLE issue (id uuid, workspace_id uuid, project_id uuid);
		CREATE TABLE attachment (id uuid, workspace_id uuid, issue_id uuid, chat_session_id uuid, source_context_id uuid);`)
	defer conn.Exec(ctx, `DISCARD ALL`)
	applyMigrationFile(t, ctx, conn.Conn(), "522_project_file_pin.up.sql")

	// IDs: workspace 1 and 2, project 11 and 12, issue 21.., attachment 31..
	exec(`CREATE FUNCTION pg_temp.u(n int) RETURNS uuid LANGUAGE sql AS $$ SELECT lpad(n::text, 32, '0')::uuid $$;
		INSERT INTO issue VALUES (pg_temp.u(21), pg_temp.u(1), pg_temp.u(11)), (pg_temp.u(22), pg_temp.u(1), pg_temp.u(11)),
			(pg_temp.u(23), pg_temp.u(1), pg_temp.u(12)), (pg_temp.u(24), pg_temp.u(2), pg_temp.u(11));
		INSERT INTO attachment VALUES (pg_temp.u(31), pg_temp.u(1), pg_temp.u(21), NULL, NULL), (pg_temp.u(32), pg_temp.u(1), pg_temp.u(22), NULL, NULL),
			(pg_temp.u(33), pg_temp.u(1), pg_temp.u(23), NULL, NULL), (pg_temp.u(34), pg_temp.u(2), pg_temp.u(24), NULL, NULL),
			(pg_temp.u(35), pg_temp.u(1), pg_temp.u(21), NULL, pg_temp.u(9)), (pg_temp.u(36), pg_temp.u(1), pg_temp.u(21), pg_temp.u(9), NULL);
		INSERT INTO project_file_pin (workspace_id, project_id, label, path, attachment_id) VALUES
			(pg_temp.u(1), pg_temp.u(11), 'first', '', pg_temp.u(31)), (pg_temp.u(1), pg_temp.u(11), 'second', '', pg_temp.u(32)),
			(pg_temp.u(1), pg_temp.u(11), 'moved', '', pg_temp.u(33)), (pg_temp.u(1), pg_temp.u(11), 'tenant', '', pg_temp.u(34)),
			(pg_temp.u(1), pg_temp.u(11), 'source', '', pg_temp.u(35)), (pg_temp.u(1), pg_temp.u(11), 'chat', '', pg_temp.u(36)),
			(pg_temp.u(1), pg_temp.u(11), 'missing', '', pg_temp.u(39)), (pg_temp.u(1), pg_temp.u(11), 'path', 'a.pdf', NULL);`)
	for _, name := range []string{"525_conversation_file_pin.up.sql", "526_conversation_file_pin_label.up.sql", "527_conversation_file_pin_backfill.up.sql", "527_conversation_file_pin_backfill.up.sql"} {
		applyMigrationFile(t, ctx, conn.Conn(), name)
	}
	check := func(want string, sql string) {
		t.Helper()
		var got string
		if err := conn.QueryRow(ctx, sql).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	// One copy each, on the attachment's own issue. Nothing is guessed.
	check("first:issue:21,second:issue:22", `SELECT string_agg(label || ':' || conversation_type || ':' || right(conversation_id::text, 2), ',' ORDER BY label) FROM conversation_file_pin`)
	check("8", `SELECT count(*)::text FROM project_file_pin`)

	for _, name := range []string{"527_conversation_file_pin_backfill.down.sql", "526_conversation_file_pin_label.down.sql", "525_conversation_file_pin.down.sql"} {
		applyMigrationFile(t, ctx, conn.Conn(), name)
	}
	check("8", `SELECT count(*)::text FROM project_file_pin`)
}
