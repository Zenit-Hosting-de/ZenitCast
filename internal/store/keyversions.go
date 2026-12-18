package store

import (
	"context"
	"sort"
	"strconv"
)

// KeyVersionsInUse returns, per encryption key version (decimal string),
// how many stored values are sealed with it. It covers every encrypted
// column: secret.value_enc (excluding auth.setup-key, which holds salted
// password-style hashes rather than keyring-encrypted secrets) and
// platform_account.credentials_enc (rows without credentials are skipped).
// The result is empty when nothing is encrypted yet.
func (s *Store) KeyVersionsInUse(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.Query(ctx, `
		SELECT key_version, count(*) FROM (
			SELECT key_version FROM secret WHERE scope <> 'auth.setup-key'
			UNION ALL
			SELECT key_version FROM platform_account WHERE credentials_enc IS NOT NULL
		) v GROUP BY key_version`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var v, n int
		if err := rows.Scan(&v, &n); err != nil {
			return nil, err
		}
		out[strconv.Itoa(v)] = n
	}
	return out, mapErr(rows.Err())
}

// UnknownKeyVersions returns the entries of inUse (as returned by
// KeyVersionsInUse) whose version is not among known, i.e. stored values
// none of the configured keys can open, and their total count.
func UnknownKeyVersions(inUse map[string]int, known ...int) (map[string]int, int) {
	ok := make(map[string]bool, len(known))
	for _, k := range known {
		ok[strconv.Itoa(k)] = true
	}
	out := map[string]int{}
	total := 0
	for v, n := range inUse {
		if !ok[v] {
			out[v] = n
			total += n
		}
	}
	return out, total
}

// SortedKeyVersions returns the versions of m in ascending numeric order
// (for stable output).
func SortedKeyVersions(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := strconv.Atoi(out[i])
		b, _ := strconv.Atoi(out[j])
		return a < b
	})
	return out
}
