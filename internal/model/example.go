package model

// Example 返回一个 26 节点 / 31 管段 / 5 个投氯点的典型城镇管网示例。
//
// 布局：水厂在西侧，三条干管分别向北、中、南展开，含 6 条联络管形成环网；
// 两座加压泵站分别固定东南/东环主干管流量；4 个补氯点 + 水厂出厂共 5 个投加点；
// 10 个叶子末梢节点，最远水龄约 10~15 小时。用水曲线含明显夜间低谷，
// 水温取夏季日变化 22.5~26.7°C，使衰减与 THM 压力都足够明显。
func Example() *Input {
	// 原始时变化系数（夜间 0.47~0.55，早高峰 7-9 点、晚高峰 18-20 点）。
	raw := []float64{
		0.55, 0.50, 0.48, 0.47, 0.50, 0.62, // 0-5
		0.85, 1.15, 1.35, 1.30, 1.22, 1.15, // 6-11
		1.05, 0.98, 0.95, 0.98, 1.08, 1.25, // 12-17
		1.40, 1.38, 1.25, 1.05, 0.85, 0.68, // 18-23
	}
	mean := 0.0
	for _, v := range raw {
		mean += v
	}
	mean /= 24
	pat := make([]float64, 24)
	for i, v := range raw {
		pat[i] = round2(v / mean)
	}

	temp := []float64{
		23.0, 22.8, 22.6, 22.5, 22.5, 22.8,
		23.2, 23.8, 24.5, 25.2, 25.8, 26.3,
		26.6, 26.7, 26.6, 26.3, 25.9, 25.4,
		24.9, 24.5, 24.1, 23.8, 23.5, 23.2,
	}

	nodes := []Node{
		{ID: "N01", Name: "水厂出厂", Type: "plant", X: 100, Y: 800},
		{ID: "N02", Name: "西干枢纽", Type: "junction", BaseDemand: 45, X: 450, Y: 800},
		{ID: "N03", Name: "南环枢纽", Type: "junction", BaseDemand: 55, X: 800, Y: 800},
		{ID: "N04", Name: "南城节点", Type: "demand", BaseDemand: 60, X: 800, Y: 1150},
		{ID: "N05", Name: "南城末梢", Type: "terminal", BaseDemand: 40, Terminal: true, X: 800, Y: 1450},
		{ID: "N06", Name: "东南加压站", Type: "pump", BaseDemand: 25, X: 1150, Y: 1150},
		{ID: "N07", Name: "东南枢纽", Type: "junction", BaseDemand: 50, X: 1500, Y: 1150},
		{ID: "N08", Name: "东南末梢一", Type: "terminal", BaseDemand: 35, Terminal: true, X: 1800, Y: 1150},
		{ID: "N09", Name: "东南末梢二", Type: "terminal", BaseDemand: 28, Terminal: true, X: 1500, Y: 1450},
		{ID: "N10", Name: "中环枢纽(补氯)", Type: "junction", BaseDemand: 70, X: 1150, Y: 800},
		{ID: "N11", Name: "东环加压站", Type: "pump", BaseDemand: 35, X: 1500, Y: 800},
		{ID: "N12", Name: "东城节点", Type: "demand", BaseDemand: 55, X: 1850, Y: 800},
		{ID: "N13", Name: "东北末梢", Type: "terminal", BaseDemand: 30, Terminal: true, X: 1850, Y: 500},
		{ID: "N14", Name: "东南节点", Type: "demand", BaseDemand: 35, X: 1850, Y: 1050},
		{ID: "N15", Name: "东末梢", Type: "terminal", BaseDemand: 22, Terminal: true, X: 2100, Y: 1050},
		{ID: "N16", Name: "北片枢纽", Type: "junction", BaseDemand: 55, X: 450, Y: 450},
		{ID: "N17", Name: "北环补氯点", Type: "junction", BaseDemand: 45, X: 800, Y: 450},
		{ID: "N18", Name: "北末梢一", Type: "terminal", BaseDemand: 35, Terminal: true, X: 800, Y: 150},
		{ID: "N19", Name: "东北枢纽", Type: "junction", BaseDemand: 45, X: 1150, Y: 450},
		{ID: "N20", Name: "北末梢二", Type: "terminal", BaseDemand: 28, Terminal: true, X: 1150, Y: 150},
		{ID: "N21", Name: "东北节点", Type: "demand", BaseDemand: 40, X: 1500, Y: 450},
		{ID: "N22", Name: "东北末梢三", Type: "demand", BaseDemand: 32, X: 1500, Y: 150},
		{ID: "N23", Name: "西南节点", Type: "demand", BaseDemand: 30, X: 450, Y: 1150},
		{ID: "N24", Name: "西南末梢", Type: "terminal", BaseDemand: 22, Terminal: true, X: 450, Y: 1450},
		{ID: "N25", Name: "西北末梢", Type: "terminal", BaseDemand: 30, Terminal: true, X: 100, Y: 450},
		{ID: "N26", Name: "最东末梢", Type: "terminal", BaseDemand: 20, Terminal: true, X: 1900, Y: 150},
	}

	// 基准用水总量 967 m³/h；出厂曲线严格等于各节点用水曲线之和，保证全局水量守恒。
	const sumBase = 967.0
	plantFlow := make([]float64, 24)
	for h := 0; h < 24; h++ {
		plantFlow[h] = round1(sumBase * pat[h])
	}
	pumpSE := make([]float64, 24) // 东南加压站 P06，均值约 215 m³/h
	pumpE := make([]float64, 24)  // 东环加压站 P11，均值约 255 m³/h
	for h := 0; h < 24; h++ {
		pumpSE[h] = round1(215 * pat[h])
		pumpE[h] = round1(255 * pat[h])
	}

	pipes := []Pipe{
		{ID: "P01", From: "N01", To: "N02", LengthM: 350, DiameterMM: 700, Material: "DI"},
		{ID: "P02", From: "N02", To: "N03", LengthM: 350, DiameterMM: 600, Material: "DI"},
		{ID: "P03", From: "N03", To: "N04", LengthM: 350, DiameterMM: 400, Material: "CI"},
		{ID: "P04", From: "N04", To: "N05", LengthM: 300, DiameterMM: 250, Material: "CI"},
		{ID: "P05", From: "N04", To: "N06", LengthM: 350, DiameterMM: 350, Material: "DI"},
		{ID: "P06", From: "N06", To: "N07", LengthM: 350, DiameterMM: 400, Material: "DI"},
		{ID: "P07", From: "N07", To: "N08", LengthM: 300, DiameterMM: 300, Material: "CI"},
		{ID: "P08", From: "N07", To: "N09", LengthM: 300, DiameterMM: 250, Material: "PE"},
		{ID: "P09", From: "N03", To: "N10", LengthM: 350, DiameterMM: 600, Material: "DI"},
		{ID: "P10", From: "N10", To: "N11", LengthM: 350, DiameterMM: 500, Material: "DI"},
		{ID: "P11", From: "N11", To: "N12", LengthM: 350, DiameterMM: 450, Material: "DI"},
		{ID: "P12", From: "N12", To: "N13", LengthM: 300, DiameterMM: 250, Material: "CI"},
		{ID: "P13", From: "N12", To: "N14", LengthM: 250, DiameterMM: 250, Material: "PE"},
		{ID: "P14", From: "N14", To: "N15", LengthM: 250, DiameterMM: 200, Material: "PVC"},
		{ID: "P15", From: "N02", To: "N16", LengthM: 350, DiameterMM: 500, Material: "DI"},
		{ID: "P16", From: "N16", To: "N17", LengthM: 350, DiameterMM: 400, Material: "DI"},
		{ID: "P17", From: "N17", To: "N18", LengthM: 300, DiameterMM: 300, Material: "CI"},
		{ID: "P18", From: "N17", To: "N19", LengthM: 350, DiameterMM: 400, Material: "DI"},
		{ID: "P19", From: "N19", To: "N20", LengthM: 300, DiameterMM: 200, Material: "CI"},
		{ID: "P20", From: "N19", To: "N21", LengthM: 350, DiameterMM: 350, Material: "DI"},
		{ID: "P21", From: "N21", To: "N22", LengthM: 300, DiameterMM: 250, Material: "PE"},
		{ID: "P22", From: "N10", To: "N06", LengthM: 350, DiameterMM: 400, Material: "DI"},
		{ID: "P23", From: "N03", To: "N17", LengthM: 350, DiameterMM: 350, Material: "DI"},
		{ID: "P24", From: "N11", To: "N07", LengthM: 350, DiameterMM: 350, Material: "DI"},
		{ID: "P25", From: "N11", To: "N21", LengthM: 350, DiameterMM: 400, Material: "DI"},
		{ID: "P26", From: "N21", To: "N13", LengthM: 360, DiameterMM: 250, Material: "PE"},
		{ID: "P27", From: "N07", To: "N14", LengthM: 364, DiameterMM: 250, Material: "PE"},
		{ID: "P28", From: "N02", To: "N23", LengthM: 350, DiameterMM: 250, Material: "CI"},
		{ID: "P29", From: "N23", To: "N24", LengthM: 300, DiameterMM: 150, Material: "CI"},
		{ID: "P30", From: "N16", To: "N25", LengthM: 350, DiameterMM: 250, Material: "CI"},
		{ID: "P31", From: "N22", To: "N26", LengthM: 400, DiameterMM: 150, Material: "PE"},
	}

	in := &Input{
		Name:            "示例城镇管网（26节点）",
		WarmupHours:     48,
		SubstepHours:    0.25,
		WaterTemp24:     temp,
		DemandPattern24: pat,
		TOC:             2.6,
		Plant: &Plant{
			NodeID: "N01",
			Name:   "第一水厂",
			Flow24: plantFlow,
		},
		Nodes: nodes,
		Pipes: pipes,
		PumpStations: []PumpStation{
			{ID: "PS-SE", Name: "东南加压泵站", NodeID: "N06", PipeID: "P06", Flow24: pumpSE},
			{ID: "PS-E", Name: "东环加压泵站", NodeID: "N11", PipeID: "P11", Flow24: pumpE},
		},
		DosePoints: []DosePoint{
			{ID: "DP-PLANT", NodeID: "N01", Name: "水厂出厂投氯", Kind: "plant", MaxMgL: 3.0},
			{ID: "DP-SE", NodeID: "N06", Name: "东南加压站补氯", Kind: "booster", MaxMgL: 2.0},
			{ID: "DP-E", NodeID: "N11", Name: "东环加压站补氯", Kind: "booster", MaxMgL: 2.0},
			{ID: "DP-N", NodeID: "N17", Name: "北环枢纽补氯", Kind: "booster", MaxMgL: 1.5},
			{ID: "DP-C", NodeID: "N10", Name: "中环枢纽补氯", Kind: "booster", MaxMgL: 1.5},
		},
		Quality: QualityConfig{
			ResidualMinMgL:   0.20,
			RegulatoryMinMgL: 0.05,
			TasteMaxMgL:      0.60,
			PlantMaxMgL:      4.0,
			THMLimitUgL:      80,
		},
	}
	_ = in.Normalize()
	return in
}

// ExampleVariant 返回示例管网的压力情景变体：
//   - "standard"（默认）：标准夏季工况，优化结果可同时满足余氯带与 THM 限值；
//   - "stress"：高温 + 高 TOC + 较严 THM 限值（60 μg/L），优化后贴近边界；
//   - "conflict"：高 TOC 夏季水源 + 严格 THM 目标（30 μg/L），用于演示
//     “余氯安全 vs 副产物”冲突时服务按既定策略保余氯并告警。
func ExampleVariant(variant string) *Input {
	in := Example()
	switch variant {
	case "stress":
		in.Name = "夏季高负荷压力情景（高温、高TOC、THM限值60μg/L）"
		for h := range in.WaterTemp24 {
			in.WaterTemp24[h] = round1(mathMin(in.WaterTemp24[h]+4, 32))
		}
		in.TOC = 3.2
		in.Quality.THMLimitUgL = 60
		in.Optimize.FloorMarginMgL = 0.02
		in.Optimize.TasteMarginMgL = 0.06
	case "conflict":
		in.Name = "冲突情景：高TOC夏季水源与严格THM目标（检验取舍策略）"
		for h := range in.WaterTemp24 {
			in.WaterTemp24[h] = round1(in.WaterTemp24[h] + 3)
		}
		in.TOC = 3.4
		in.Quality.THMLimitUgL = 30
		in.Optimize.FloorMarginMgL = 0.01
		in.Optimize.TasteMarginMgL = 0.05
		in.Optimize.MaxEvals = 5000
	default:
		return in
	}
	// 变体直接在已 Normalize 的结构上改参数，需重新规整派生默认（权重等保持）。
	_ = in.Normalize()
	return in
}

func mathMin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func round1(v float64) float64 { return mathRound(v, 1) }
func round2(v float64) float64 { return mathRound(v, 2) }

func mathRound(v float64, digits int) float64 {
	p := 1.0
	for i := 0; i < digits; i++ {
		p *= 10
	}
	return float64(int64(v*p+0.5)) / p
}
