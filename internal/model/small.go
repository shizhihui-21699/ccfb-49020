package model

// SmallNetwork 返回一个 7 节点 / 7 管段 / 2 投加点 / 1 固定泵管的紧凑网络，
// 用于单元测试与快速冒烟。水量曲线为常数，全局供需严格相等（110 m³/h）。
func SmallNetwork() *Input {
	in := &Input{
		Name:            "测试小网",
		WarmupHours:     12,
		SubstepHours:    0.25,
		WaterTemp24:     repeat24(20),
		DemandPattern24: repeat24(1),
		TOC:             2.0,
		Plant: &Plant{
			NodeID: "N1",
			Name:   "小水厂",
			Flow24: repeat24(110),
		},
		Nodes: []Node{
			{ID: "N1", Name: "水厂", Type: "plant", X: 100, Y: 100},
			{ID: "N2", Name: "西枢纽", Type: "junction", BaseDemand: 20, X: 300, Y: 100},
			{ID: "N3", Name: "中枢纽", Type: "junction", BaseDemand: 15, X: 500, Y: 100},
			{ID: "N4", Name: "加压泵站", Type: "pump", BaseDemand: 10, X: 700, Y: 100},
			{ID: "N5", Name: "东枢纽", Type: "junction", BaseDemand: 10, X: 900, Y: 100},
			{ID: "N6", Name: "南末梢", Type: "terminal", BaseDemand: 25, Terminal: true, X: 700, Y: 320},
			{ID: "N7", Name: "东末梢", Type: "terminal", BaseDemand: 30, Terminal: true, X: 1120, Y: 100},
		},
		Pipes: []Pipe{
			{ID: "T1", From: "N1", To: "N2", LengthM: 200, DiameterMM: 400, Material: "DI"},
			{ID: "T2", From: "N2", To: "N3", LengthM: 200, DiameterMM: 300, Material: "DI"},
			{ID: "T3", From: "N3", To: "N4", LengthM: 200, DiameterMM: 300, Material: "DI"},
			{ID: "T4", From: "N4", To: "N5", LengthM: 200, DiameterMM: 250, Material: "DI"},
			{ID: "T5", From: "N3", To: "N6", LengthM: 250, DiameterMM: 200, Material: "CI"},
			{ID: "T6", From: "N5", To: "N7", LengthM: 200, DiameterMM: 200, Material: "PE"},
			{ID: "T7", From: "N6", To: "N5", LengthM: 283, DiameterMM: 150, Material: "CI"},
		},
		PumpStations: []PumpStation{
			{ID: "PS1", Name: "加压泵", NodeID: "N4", PipeID: "T4", Flow24: repeat24(45)},
		},
		DosePoints: []DosePoint{
			{ID: "D1", NodeID: "N1", Name: "水厂加氯", Kind: "plant", MaxMgL: 2.0},
			{ID: "D2", NodeID: "N4", Name: "泵站补氯", Kind: "booster", MaxMgL: 1.5},
		},
		Quality: QualityConfig{
			ResidualMinMgL:   0.10,
			RegulatoryMinMgL: 0.05,
			TasteMaxMgL:      0.60,
			PlantMaxMgL:      4.0,
			THMLimitUgL:      80,
		},
		Optimize: OptimizeConfig{Fast: true, MaxEvals: 250},
	}
	_ = in.Normalize()
	return in
}

func repeat24(v float64) []float64 {
	out := make([]float64, 24)
	for i := range out {
		out[i] = v
	}
	return out
}
