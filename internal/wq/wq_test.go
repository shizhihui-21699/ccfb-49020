package wq

import (
	"math"
	"testing"

	"chlorinecalc/internal/hydraulics"
	"chlorinecalc/internal/model"
)

func const24(v float64) []float64 {
	out := make([]float64, 24)
	for i := range out {
		out[i] = v
	}
	return out
}

// twoNodeInput 构造单管长距离网络：水厂 N1 -> 1km? 这里用 5km 老铸铁管到末梢 N2。
func twoNodeInput(tempC, dose float64) *model.Input {
	in := &model.Input{
		Name:            "两节点测试网",
		WarmupHours:     24,
		SubstepHours:    0.25,
		WaterTemp24:     const24(tempC),
		DemandPattern24: const24(1),
		TOC:             2.0,
		Plant:           &model.Plant{NodeID: "N1", Flow24: const24(100)},
		Nodes: []model.Node{
			{ID: "N1", Name: "水厂", Type: "plant"},
			{ID: "N2", Name: "末梢", Type: "terminal", BaseDemand: 100, Terminal: true},
		},
		Pipes: []model.Pipe{
			{ID: "P1", From: "N1", To: "N2", LengthM: 5000, DiameterMM: 200, Material: "CI"},
		},
		DosePoints: []model.DosePoint{
			{ID: "D1", NodeID: "N1", Kind: "plant", MaxMgL: 3},
		},
		Quality: model.QualityConfig{
			ResidualMinMgL: 0.05,
			TasteMaxMgL:    2.0,
			THMLimitUgL:    500,
		},
	}
	_ = in.Normalize()
	return in
}

func runTwoNode(t *testing.T, tempC, dose float64) *Result {
	t.Helper()
	in := twoNodeInput(tempC, dose)
	fl, _, _, err := hydraulics.Solve(in)
	if err != nil {
		t.Fatalf("hydraulics: %v", err)
	}
	doses := [][]float64{const24(dose)}
	return Run(in, fl, doses)
}

func TestDecayMonotonic(t *testing.T) {
	pvc := model.Pipe{ID: "X", From: "N01", To: "N02", LengthM: 100, DiameterMM: 200, Material: "PVC"}
	in2 := twoNodeInput(10, 0.5)
	pipe := in2.Pipes[0]
	k10 := decayK(in2, pipe, 0)
	in3 := twoNodeInput(30, 0.5)
	k30 := decayK(in3, pipe, 0)
	if !(k30 > k10*1.5) {
		t.Errorf("温度升高衰减应显著增强: k10=%.4f k30=%.4f", k10, k30)
	}
	// 同管径下老铸铁管壁耗氯强于 PVC。
	kCI := decayK(in2, pipe, 0)
	kPVC := decayK(in2, pvc, 0)
	if !(kCI > kPVC*2) {
		t.Errorf("CI 衰减应强于 PVC: kCI=%.4f kPVC=%.4f", kCI, kPVC)
	}
	// 管径越小，管壁项 4Kw/D 越大。
	small := pipe
	small.DiameterMM = 100
	if decayK(in2, small, 0) <= kCI {
		t.Error("小管径衰减系数应更大")
	}
}

func TestTemperatureAndDoseEffects(t *testing.T) {
	cold := runTwoNode(t, 5, 0.8)
	hot := runTwoNode(t, 30, 0.8)
	coldMin := cold.NodeHour[1][12].ResidualMin
	hotMin := hot.NodeHour[1][12].ResidualMin
	t.Logf("dose=0.8: cold(5C) tip min=%.3f, hot(30C) tip min=%.3f", coldMin, hotMin)
	if hotMin >= coldMin {
		t.Errorf("高温下末梢余氯应更低: hot=%.3f cold=%.3f", hotMin, coldMin)
	}

	low := runTwoNode(t, 20, 0.3)
	high := runTwoNode(t, 20, 1.0)
	lowMin := low.NodeHour[1][12].ResidualMin
	highMin := high.NodeHour[1][12].ResidualMin
	t.Logf("20C: dose0.3 tip=%.3f, dose1.0 tip=%.3f", lowMin, highMin)
	if highMin <= lowMin {
		t.Errorf("投加量越高末梢余氯应越高: high=%.3f low=%.3f", highMin, lowMin)
	}
	// 余氯只能沿程衰减，任何时刻末梢浓度不应超过投加浓度。
	for h := 0; h < 24; h++ {
		if high.NodeHour[1][h].ResidualMax > 1.0+1e-6 {
			t.Errorf("h%d 末梢余氯峰值 %.3f 超过投加量 1.0", h, high.NodeHour[1][h].ResidualMax)
		}
	}
	// 投药质量换算：d=1.0 mg/L、Q=100 m³/h -> 0.1 kg/h。
	if got := high.DoseMassKgH[0][12]; math.Abs(got-0.1) > 1e-9 {
		t.Errorf("dose mass = %.4f kg/h, want 0.1", got)
	}
}

func TestDBPDelta(t *testing.T) {
	cfg := model.DBPConfig{K: 3.4, TOCExp: 1.1, DoseExp: 1, TimeExp: 0.45, Q10: 1.7, TRef: 20}
	a := dbpDelta(cfg, 2.6, 0.3, 2, 20)
	b := dbpDelta(cfg, 2.6, 0.6, 2, 20)
	c := dbpDelta(cfg, 2.6, 0.3, 6, 20)
	d := dbpDelta(cfg, 2.6, 0.3, 2, 30)
	if a <= 0 || b <= a || c <= a || d <= a {
		t.Errorf("THM 增量应随剂量/时间/温度单调增加: a=%.3f b=%.3f c=%.3f d=%.3f", a, b, c, d)
	}
	if dbpDelta(cfg, 2.6, 0, 2, 20) != 0 {
		t.Error("零累计剂量不应产生 THM")
	}
}

func TestMetricsFlagsViolations(t *testing.T) {
	in := model.SmallNetwork()
	fl, _, _, err := hydraulics.Solve(in)
	if err != nil {
		t.Fatal(err)
	}
	// 零投加：末梢余氯应为 0，安全违例与 BandMax 必须为正。
	zero := [][]float64{{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}}
	r := Run(in, fl, zero)
	if r.Metrics.SafeViolation <= 0 || r.Metrics.BandMax <= 0 {
		t.Errorf("零投加应产生下限违例: safeV=%.4f bandMax=%.3f", r.Metrics.SafeViolation, r.Metrics.BandMax)
	}
}
