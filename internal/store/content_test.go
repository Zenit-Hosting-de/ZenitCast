package store_test

import (
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestSourceItemFingerprintExistsAny(t *testing.T) {
	s := storetest.New(t)
	c := ctx(t)
	src := &domain.Source{Type: "rss", Name: "Feed", Enabled: true, PollInterval: time.Hour}
	must(t, s.CreateSource(c, src))
	if _, err := s.InsertSourceItem(c, &domain.SourceItem{SourceID: src.ID, ExternalID: "a", Title: "A", Fingerprint: "fp-a"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fps  []string
		want bool
	}{
		{[]string{"fp-a"}, true}, // the item's own source counts too
		{[]string{"fp-x", "fp-a"}, true},
		{[]string{"fp-x"}, false},
		{nil, false},
	} {
		got, err := s.SourceItemFingerprintExistsAny(c, tc.fps...)
		if err != nil || got != tc.want {
			t.Errorf("%v: %v, %v; want %v", tc.fps, got, err, tc.want)
		}
	}
	// The cross-source check still ignores the own source.
	if ok, err := s.SourceItemFingerprintExists(c, "fp-a", src.ID); err != nil || ok {
		t.Fatalf("own source: %v %v", ok, err)
	}
}
