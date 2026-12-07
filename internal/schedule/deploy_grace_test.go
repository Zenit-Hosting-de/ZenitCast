package schedule

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// The app runs the scheduler and waits for a publish in flight on shutdown.
// Its stop grace period in every shipped deployment must leave room for a
// full publish plus the database updates after it.
func TestDeployGracePeriodCoversPublishTimeout(t *testing.T) {
	want := DefaultPublishTimeout + 20*time.Second
	read := func(p string) []byte {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	check := func(where string, got time.Duration) {
		t.Helper()
		if got < want {
			t.Errorf("%s: grace period %s, want at least %s", where, got, want)
		}
	}

	var k8s struct {
		Spec struct {
			Template struct {
				Spec struct {
					Grace int `json:"terminationGracePeriodSeconds"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(read("../../deploy/k8s/30-deployment-app.json"), &k8s); err != nil {
		t.Fatal(err)
	}
	check("k8s app", time.Duration(k8s.Spec.Template.Spec.Grace)*time.Second)

	m := regexp.MustCompile(`(?m)^\s*terminationGracePeriodSeconds: (\d+)\s*$`).FindSubmatch(read("../../deploy/helm/zenitcast/templates/deployment-app.yaml"))
	if m == nil {
		t.Fatal("helm: terminationGracePeriodSeconds not found in the app deployment template")
	}
	n, _ := strconv.Atoi(string(m[1]))
	check("helm app", time.Duration(n)*time.Second)

	var compose struct {
		Services map[string]struct {
			StopGrace string `json:"stop_grace_period"`
		} `json:"services"`
	}
	if err := json.Unmarshal(read("../../deploy/compose/compose.json"), &compose); err != nil {
		t.Fatal(err)
	}
	d, err := time.ParseDuration(compose.Services["app"].StopGrace)
	if err != nil {
		t.Fatalf("compose app stop_grace_period: %v", err)
	}
	check("compose app", d)
}
