package hydraulics

import (
	"math"
	"testing"

	"chlorinecalc/internal/model"
)

func TestSolveConservationAndFixedPump(t *testing.T) {
	in := model.SmallNetwork()
	if _, err := in.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	fl, net, hwWarn, err := Solve(in)
	if err != nil {
		t.Fatalf("solve: %v", err)
	}
	t.Logf("hydraulic warnings: %v", hwWarn)

	// 常数曲线下节点平衡残差应接近机器精度（< 1e-6 m³/h）。
	for h, e := range fl.BalanceErr {
		if e > 1e-6 {
			t.Errorf("hour %d balance error %.2e m3/h too large", h, e)
		}
	}
	// 固定泵管 T4 流量必须严格等于泵站曲线 45 m³/h（沿标称方向）。
	ei := net.PipeIndex["T4"]
	for h := 0; h < 24; h++ {
		if math.Abs(fl.Q[ei][h]-45) > 1e-9 {
			t.Errorf("T4 hour %d flow = %.6f, want 45", h, fl.Q[ei][h])
		}
	}
	// 所有管段停留时间为正且有限。
	for pi := range in.Pipes {
		for h := 0; h < 24; h++ {
			tau := fl.TravelHours[pi][h]
			if tau <= 0 || tau > 100 {
				t.Errorf("pipe %s hour %d travel=%.2f out of range", in.Pipes[pi].ID, h, tau)
			}
		}
	}
	// 水厂节点 N1 出厂流量应等于 110。
	n1 := net.NodeIndex["N1"]
	if math.Abs(fl.NodeOut[n1][8]-110) > 1e-6 {
		t.Errorf("N1 out at h8 = %.2f, want 110", fl.NodeOut[n1][8])
	}
}

func TestGaussianSolve(t *testing.T) {
	A := [][]float64{{2, 1}, {1, -3}}
	b := []float64{1, 2}
	x, err := gaussianSolve(A, b)
	if err != nil {
		t.Fatal(err)
	}
	// 2x + y = 1; x - 3y = 2 -> 由第二式 x=2+3y；代入 4+6y+y=1 -> y=-3/7, x=5/7。
	if math.Abs(x[0]-5.0/7) > 1e-12 || math.Abs(x[1]+3.0/7) > 1e-12 {
		t.Errorf("unexpected solution %v", x)
	}
	if _, err := gaussianSolve([][]float64{{1, 1}, {1, 1}}, []float64{1, 2}); err == nil {
		t.Error("singular matrix should error")
	}
}
