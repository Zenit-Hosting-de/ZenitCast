package store_test

import (
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// Deleting a referenced row runs the ON DELETE action of each foreign key
// once per row; without an index on the referencing column every run is a
// sequential scan of the referencing table. These columns are hit by bulk
// deletes (LLM job retention, deleting a source with its items) or by
// deleting an account or a campaign.
func TestForeignKeysOfBulkDeletesAreIndexed(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	for _, fk := range []struct{ table, column string }{
		{"idea", "llm_job_id"},
		{"platform_draft", "llm_job_id"},
		{"idea", "source_item_id"},
		{"platform_draft", "account_id"},
		{"publication", "account_id"},
		{"idea", "campaign_id"},
		{"campaign_suggestion", "source_id"},
		{"campaign_suggestion", "source_item_id"},
		{"campaign_suggestion", "campaign_id"},
	} {
		var ok bool
		must(t, s.Pool().QueryRow(c, `
			SELECT EXISTS (SELECT 1 FROM pg_index x
				JOIN pg_class t ON t.oid = x.indrelid
				JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum = x.indkey[0]
				WHERE t.relnamespace = current_schema()::regnamespace AND t.relname = $1 AND a.attname = $2)`,
			fk.table, fk.column).Scan(&ok))
		if !ok {
			t.Errorf("no index leads with %s.%s", fk.table, fk.column)
		}
	}
}
