package store_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// An own schema via search_path in the URL: the migrations, the goose
// version table and the lock table all land in that schema.
func TestMigrateIntoOwnSchema(t *testing.T) {
	t.Parallel()
	c := ctx(t)
	s, scoped := storetest.NewUnmigrated(t)
	must(t, s.Migrate(c))
	var schema string
	must(t, s.Pool().QueryRow(c, "SELECT current_schema()").Scan(&schema))
	if schema == "public" || !strings.HasPrefix(schema, "test_") {
		t.Fatalf("current_schema = %q, want the test schema", schema)
	}
	for _, table := range []string{"goose_db_version", "goose_lock", "app_user", "platform_draft"} {
		var n int
		must(t, s.Pool().QueryRow(c,
			"SELECT count(*) FROM information_schema.tables WHERE table_schema = $1 AND table_name = $2",
			schema, table).Scan(&n))
		if n != 1 {
			t.Errorf("table %s.%s missing", schema, table)
		}
	}
	// A second store on the same URL sees the schema as up to date.
	s2, err := store.Open(c, scoped)
	must(t, err)
	defer s2.Close()
	must(t, s2.Migrate(c))
}

// A search_path naming a schema that does not exist fails with a clear
// message instead of migrating into another schema.
func TestMigrateMissingSchema(t *testing.T) {
	t.Parallel()
	c := ctx(t)
	u, err := url.Parse(storetest.URL(t))
	must(t, err)
	q := u.Query()
	q.Set("search_path", "zenitcast_missing_schema_x")
	u.RawQuery = q.Encode()
	s, err := store.Open(c, u.String())
	must(t, err)
	defer s.Close()
	err = s.Migrate(c)
	if err == nil || !strings.Contains(err.Error(), "create the schema first") {
		t.Fatalf("Migrate = %v, want missing schema error", err)
	}
}

// PgBouncer in transaction pooling needs a query exec mode without named
// prepared statements; default_query_exec_mode in the URL selects it, and
// the store then sets no session state (plan_cache_mode) on connect.
func TestOpenWithQueryExecModeFromURL(t *testing.T) {
	t.Parallel()
	c := ctx(t)
	_, scoped := storetest.NewUnmigrated(t)
	for _, tc := range []struct {
		mode string
		want pgx.QueryExecMode
		plan string
	}{
		{"exec", pgx.QueryExecModeExec, "auto"},
		{"cache_describe", pgx.QueryExecModeCacheDescribe, "auto"},
		{"", pgx.QueryExecModeCacheStatement, "force_custom_plan"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			u, err := url.Parse(scoped)
			must(t, err)
			if tc.mode != "" {
				q := u.Query()
				q.Set("default_query_exec_mode", tc.mode)
				u.RawQuery = q.Encode()
			}
			s, err := store.Open(c, u.String())
			must(t, err)
			defer s.Close()
			if got := s.Pool().Config().ConnConfig.DefaultQueryExecMode; got != tc.want {
				t.Fatalf("exec mode = %v, want %v", got, tc.want)
			}
			must(t, s.Migrate(c))
			if _, err := s.CountUsers(c); err != nil {
				t.Fatalf("query in mode %q: %v", tc.mode, err)
			}
			var plan string
			must(t, s.Pool().QueryRow(c, "SHOW plan_cache_mode").Scan(&plan))
			if plan != tc.plan {
				t.Fatalf("plan_cache_mode = %q, want %q", plan, tc.plan)
			}
		})
	}
}
