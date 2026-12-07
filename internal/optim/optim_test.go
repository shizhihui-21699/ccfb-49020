package optim

import (
	"testing"

	"chlorinecalc/internal/hydraulics"
	"chlorinecalc/internal/model"
	"chlorinecalc/internal/wq"
)

func TestOptimizeSmallNetwork(t *testing.T) {
	in := model.SmallNetwork()
	fl, _, _, err := hydraulics.Solve(in)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Optimize(in, fl)
	if err != nil {
		t.Fatalf("optimize: %v", err)
	}
	if len(res.Doses) != len(in.DosePoints) {
		t.Fatalf("dose rows = %d, want %d", len(res.Doses), len(in.DosePoints))
	}
	for p, dp := range in.DosePoints {
		if len(res.Doses[p]) != 24 {
			t.Fatalf("point %s schedule len %d", dp.ID, len(res.Doses[p]))
		}
		for h, v := range res.Doses[p] {
			if v < dp.MinMgL-1e-9 || v > dp.MaxMgL+1e-9 {
				t.Errorf("dose %s h%d = %.3f 超出 bounds [%.2f, %.2f]", dp.ID, h, v, dp.MinMgL, dp.MaxMgL)
			}
		}
	}
	if res.Sim == nil {
		t.Fatal("final sim result is nil")
	}
	switch res.Report.Status {
	case "ok", "conflict", "infeasible":
	default:
		t.Errorf("unexpected status %q", res.Report.Status)
	}
	t.Logf("small optimize: status=%s evals=%d passes=%d elapsed=%dms minRes=%.3f maxTHM=%.1f dose=%.2fkg/d",
		res.Report.Status, res.Report.Evals, res.Report.Passes, res.Report.ElapsedMS,
		res.Sim.Metrics.MinTerminalResidual, res.Sim.Metrics.MaxTHMUGL, res.Sim.Metrics.TotalDoseKgDay)
}

func TestDiagnoseConflictPriority(t *testing.T) {
	in := model.SmallNetwork()
	// 余氯带满足，但 THM 远超限值 -> 必须判 dbp_vs_residual，且策略文案保余氯。
	sim := &wq.Result{Metrics: wq.Metrics{
		MinTerminalResidual: 0.25,
		MaxTerminalResidual: 0.35,
		MaxTHMUGL:           120,
		WorstTHM:            wq.Worst{NodeID: "N7", NodeName: "东末梢", Hour: 5, Value: 120},
	}}
	status, conflicts := diagnose(in, sim)
	if status != "conflict" {
		t.Fatalf("status = %s, want conflict", status)
	}
	if len(conflicts) != 1 || conflicts[0].Type != "dbp_vs_residual" {
		t.Fatalf("unexpected conflicts: %+v", conflicts)
	}
	if len(conflicts[0].Suggest) == 0 {
		t.Error("冲突应给出运营建议")
	}

	// 余氯硬下限被破 -> infeasible/critical。
	sim2 := &wq.Result{Metrics: wq.Metrics{
		MinTerminalResidual: 0.04,
		MaxTerminalResidual: 0.3,
		MaxTHMUGL:           20,
		WorstLowResidual:    wq.Worst{NodeID: "N6", NodeName: "南末梢", Hour: 3, Value: 0.04},
	}}
	status2, conflicts2 := diagnose(in, sim2)
	if status2 != "infeasible" {
		t.Fatalf("status = %s, want infeasible", status2)
	}
	found := false
	for _, c := range conflicts2 {
		if c.Type == "residual_infeasible" && c.Severity == "critical" {
			found = true
		}
	}
	if !found {
		t.Errorf("应包含 critical residual_infeasible: %+v", conflicts2)
	}

	// 全部满足 -> ok 无冲突。
	sim3 := &wq.Result{Metrics: wq.Metrics{
		MinTerminalResidual: 0.2,
		MaxTerminalResidual: 0.4,
		MaxTHMUGL:           40,
	}}
	if status3, cs := diagnose(in, sim3); status3 != "ok" || len(cs) != 0 {
		t.Errorf("expected ok/no conflicts, got %s %+v", status3, cs)
	}
}

func TestSmoothnessAndClone(t *testing.T) {
	c := cloneDoses([][]float64{{0.5, 0.5, 0.5}})
	c[0][0] = 9
	if c[0][1] != 0.5 {
		t.Fatal("clone should preserve values")
	}
	s := Smoothness([][]float64{
		{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	})
	// h0=0/h1=1 与 h1=1/h2=0 两处跳变，闭环 h23=0/h0=0 无跳变 => 2。
	if mathAbs(s-2) > 1e-12 {
		t.Errorf("smoothness = %.3f, want 2", s)
	}
}

func mathAbs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
