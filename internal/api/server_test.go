package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"chlorinecalc/internal/api"
	"chlorinecalc/internal/calc"
	"chlorinecalc/internal/model"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(api.New().Handler())
	t.Cleanup(srv.Close)
	return srv
}

func TestHealthExampleAndUI(t *testing.T) {
	srv := newTestServer(t)

	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("healthz status %d", resp.StatusCode)
	}
	var hc map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&hc); err != nil || hc["status"] != "ok" {
		t.Fatalf("healthz body abnormal: %v %v", hc, err)
	}

	resp2, err := http.Get(srv.URL + "/api/v1/example")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	var ex model.Input
	if err := json.NewDecoder(resp2.Body).Decode(&ex); err != nil {
		t.Fatal(err)
	}
	if len(ex.Nodes) != 26 || len(ex.Pipes) != 31 || len(ex.DosePoints) != 5 {
		t.Fatalf("example shape wrong: nodes=%d pipes=%d dps=%d", len(ex.Nodes), len(ex.Pipes), len(ex.DosePoints))
	}

	resp3, err := http.Get(srv.URL + "/api/v1/example?variant=conflict")
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	var cf model.Input
	if err := json.NewDecoder(resp3.Body).Decode(&cf); err != nil {
		t.Fatal(err)
	}
	if cf.Quality.THMLimitUgL != 30 {
		t.Errorf("conflict variant THM limit = %.0f, want 30", cf.Quality.THMLimitUgL)
	}

	resp4, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp4.Body.Close()
	html, _ := io.ReadAll(resp4.Body)
	if resp4.StatusCode != 200 || !strings.Contains(string(html), "投氯") {
		t.Errorf("UI root status=%d bodyLen=%d", resp4.StatusCode, len(html))
	}

	resp5, err := http.Get(srv.URL + "/api/v1/example?variant=bogus")
	if err != nil {
		t.Fatal(err)
	}
	defer resp5.Body.Close()
	if resp5.StatusCode != http.StatusBadRequest {
		t.Errorf("bad variant should 400, got %d", resp5.StatusCode)
	}
}

func TestCalculateSmallNetwork(t *testing.T) {
	srv := newTestServer(t)
	body, _ := json.Marshal(model.SmallNetwork())
	resp, err := http.Post(srv.URL+"/api/v1/calculate", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("calculate status %d: %s", resp.StatusCode, raw)
	}
	var rep calc.Report
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatal(err)
	}
	if rep.Status == "" {
		t.Fatal("empty report status")
	}
	if len(rep.Plans) != 2 {
		t.Errorf("plans = %d, want 2", len(rep.Plans))
	}
	for _, p := range rep.Plans {
		if len(p.DoseMgL) != 24 || len(p.MassKgH) != 24 {
			t.Errorf("plan %s schedules not 24h", p.ID)
		}
	}
	if len(rep.NodeSeries) != 7 {
		t.Errorf("node series = %d, want 7", len(rep.NodeSeries))
	}
	if rep.Policy.ID != "residual_safety_first" {
		t.Errorf("policy id = %q", rep.Policy.ID)
	}
	t.Logf("small calc status=%s total=%.2f kg/d minRes=%.3f maxTHM=%.1f",
		rep.Status, rep.Summary.TotalDoseKgDay, rep.Summary.MinTerminalResidual, rep.Summary.MaxTHMUGL)
}

func TestCalculateErrors(t *testing.T) {
	srv := newTestServer(t)

	resp, err := http.Post(srv.URL+"/api/v1/calculate", "application/json", strings.NewReader("{not json"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad json status = %d, want 400", resp.StatusCode)
	}

	bad := model.Input{Name: "x", Nodes: []model.Node{{ID: "N1"}}, DosePoints: []model.DosePoint{{ID: "D1", NodeID: "N1", MaxMgL: 1}}}
	body, _ := json.Marshal(bad)
	resp2, err := http.Post(srv.URL+"/api/v1/calculate", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest {
		raw, _ := io.ReadAll(resp2.Body)
		t.Errorf("invalid topology status = %d, want 400; body=%s", resp2.StatusCode, raw)
	}
}
