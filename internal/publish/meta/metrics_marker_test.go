package meta

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

// TestFetchMetricsMarksImpressionsMetric checks that every snapshot records
// whether Impressions holds Meta's views or the old impressions, so series
// across Meta's switch are not compared as if they were the same metric.
func TestFetchMetricsMarksImpressionsMetric(t *testing.T) {
	tests := []struct {
		name, id, metrics, insights, want string
	}{
		{name: "facebook views", id: "1111_2222", metrics: "post_media_view",
			insights: `{"data":[{"name":"post_media_view","values":[{"value":5}]}]}`, want: ImpressionsViews},
		{name: "facebook impressions", id: "1111_2222", metrics: "post_impressions",
			insights: `{"data":[{"name":"post_impressions","values":[{"value":5}]}]}`, want: ImpressionsLegacy},
		{name: "instagram views", id: "901", metrics: "views",
			insights: `{"data":[{"name":"views","values":[{"value":5}]}]}`, want: ImpressionsViews},
		{name: "instagram impressions", id: "901", metrics: "impressions",
			insights: `{"data":[{"name":"impressions","values":[{"value":5}]}]}`, want: ImpressionsLegacy},
		{name: "no impressions", id: "901", metrics: "reach",
			insights: `{"data":[{"name":"reach","values":[{"value":5}]}]}`, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFake(t)
			f.on("GET /"+tt.id, jsonReply(`{"id":"`+tt.id+`"}`))
			f.on("GET /"+tt.id+"/insights", func(w http.ResponseWriter, r *http.Request) { jsonReply(tt.insights)(w, r) })
			c := newConn(srv, func(o *Options) {
				o.PageMetrics = []string{tt.metrics}
				o.InstagramMetrics = []string{tt.metrics}
			})
			acc := account(Settings{})
			if tt.id == "901" {
				acc = igAccount("https://img.example/a.jpg")
			}
			m, err := c.FetchMetrics(context.Background(), acc, tt.id)
			if err != nil {
				t.Fatal(err)
			}
			var raw map[string]any
			if err := json.Unmarshal(m.Raw, &raw); err != nil {
				t.Fatal(err)
			}
			got, _ := raw[ImpressionsMetricKey].(string)
			if got != tt.want {
				t.Fatalf("%s = %q, want %q (raw %s)", ImpressionsMetricKey, got, tt.want, m.Raw)
			}
			if (tt.want == "") != (m.Impressions == nil) {
				t.Fatalf("impressions %v with marker %q", m.Impressions, tt.want)
			}
		})
	}
}
