// Package model 定义投氯量计算服务的输入/输出领域模型、默认参数与校验。
package model

import (
	"fmt"
	"math"
	"strings"
)

// Input 是一次投氯量计算的完整输入（JSON）。
//
// 时间约定：所有 24 长度的调度数组下标 0..23 对应本地 0:00..23:00 开始的小时；
// 浓度单位 mg/L（1 mg/L = 1 g/m³），流量 m³/h，长度 m，管径 mm，温度 °C。
type Input struct {
	Name string `json:"name"`

	// Simulation 仿真分辨率与预热时长。
	WarmupHours  float64 `json:"warmup_hours,omitempty"`  // 周期稳态预热，默认 48
	SubstepHours float64 `json:"substep_hours,omitempty"` // 水质子步长，默认 0.25（15 分钟）

	// 全局 24h 水温 schedule（°C）。缺省取 20°C 常数。
	WaterTemp24 []float64 `json:"water_temp_24h"`

	// 全局用水时变化系数（均值不必为 1，内部按 base_demand 直接相乘）。
	DemandPattern24 []float64 `json:"demand_pattern_24h"`

	// TOC 总有机碳 mg/L，副产物模型用，默认 2.2。
	TOC float64 `json:"toc_mg_l,omitempty"`

	// 水厂（主水源）。
	Plant *Plant `json:"plant,omitempty"`

	Nodes        []Node         `json:"nodes"`
	Pipes        []Pipe         `json:"pipes"`
	PumpStations []PumpStation  `json:"pump_stations,omitempty"`
	DosePoints   []DosePoint    `json:"dose_points"`
	Quality      QualityConfig  `json:"quality,omitempty"`
	Decay        DecayConfig    `json:"decay,omitempty"`
	DBP          DBPConfig      `json:"dbp,omitempty"`
	Optimize     OptimizeConfig `json:"optimize,omitempty"`

	// FixedDoses 非空时跳过优化，直接评估给定投加方案：key 为 DosePoint.ID，value 为 24h mg/L。
	FixedDoses map[string][]float64 `json:"doses,omitempty"`
}

// Plant 水厂节点（主水源），其 Flow24 为出厂流量（= 全厂供水曲线）。
type Plant struct {
	NodeID    string    `json:"node_id"`
	Name      string    `json:"name,omitempty"`
	Flow24    []float64 `json:"flow_24h"`
	Temp24    []float64 `json:"temp_24h,omitempty"`
	SourceCL2 float64   `json:"source_cl2_mg_l,omitempty"` // 原水/进厂本底余氯，默认 0
}

// Node 管网节点。
type Node struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Type: plant | pump | junction | demand | terminal（仅用于展示与统计）。
	Type string `json:"type,omitempty"`

	// BaseDemand 平均/基准用水量 m³/h；该节点每小时需求 = BaseDemand * DemandPattern24[h]，
	// 若给出 Demand24 则优先使用显式曲线。
	BaseDemand float64   `json:"base_demand_m3h,omitempty"`
	Demand24   []float64 `json:"demand_24h,omitempty"`

	// Terminal 强制标记为末梢考核点；缺省时以拓扑中无流出管的叶子节点为准。
	Terminal bool `json:"terminal,omitempty"`

	X float64 `json:"x,omitempty"` // 示意坐标（米），用于可视化
	Y float64 `json:"y,omitempty"`
}

// Pipe 管段。方向 from->to 是拓扑/标称方向；水力求解后实际流向可能反向，
// 水质传输按求解后的有向流量进行。
type Pipe struct {
	ID         string  `json:"id"`
	From       string  `json:"from"`
	To         string  `json:"to"`
	LengthM    float64 `json:"length_m"`
	DiameterMM float64 `json:"diameter_mm"`
	// Material: PVC | PE | HDPE | DI(球墨铸铁) | CI(铸铁) | STEEL | CONCRETE
	Material string `json:"material"`
	// CHW Hazen-Williams 糙率系数，缺省按管材取默认值。
	CHW float64 `json:"chw,omitempty"`
	// SplitWeight 预留：自由管段在节点的分流偏好（水力求解以水头损失为准，此值不参与）。
	SplitWeight *float64 `json:"split_weight,omitempty"`
}

// PumpStation 泵站。
//   - 给出 PipeID：该管段流量被泵站曲线固定（加压泵站/二级泵房出水管），泵站可提供任意扬程；
//   - 不给出 PipeID：泵站流量作为节点边界入流（如取水泵站/水源泵站）。
type PumpStation struct {
	ID     string    `json:"id"`
	Name   string    `json:"name,omitempty"`
	NodeID string    `json:"node_id"`
	PipeID string    `json:"pipe_id,omitempty"`
	Flow24 []float64 `json:"flow_24h"`
	Temp24 []float64 `json:"temp_24h,omitempty"`
}

// DosePoint 投氯点（水厂出厂 + 管网补氯点）。
type DosePoint struct {
	ID     string  `json:"id"`
	NodeID string  `json:"node_id"`
	Name   string  `json:"name,omitempty"`
	Kind   string  `json:"kind,omitempty"` // plant | booster
	MaxMgL float64 `json:"max_mg_l"`       // 单小时投加上限，默认 3.0
	MinMgL float64 `json:"min_mg_l,omitempty"`
}

// QualityConfig 水质约束（全部可在输入中覆盖默认值）。
type QualityConfig struct {
	// ResidualMinMgL 优化器强制保证的末梢余氯下限（运营目标，默认 0.10）。
	ResidualMinMgL float64 `json:"residual_min_mg_l"`
	// RegulatoryMinMgL 国标/限值口径（GB5749 末梢游离氯 ≥0.05），仅用于报告。
	RegulatoryMinMgL float64 `json:"regulatory_min_mg_l,omitempty"`
	// TasteMaxMgL 防氯味的末梢余氯上限（运营目标，默认 0.60）。
	TasteMaxMgL float64 `json:"taste_max_mg_l"`
	// PlantMaxMgL 出厂余氯上限（默认 4.0，GB5749 出厂游离氯上限）。
	PlantMaxMgL float64 `json:"plant_max_mg_l,omitempty"`
	// THMLimitUgL 三卤甲烷预测上限 μg/L（默认 80，对应 TTHM 0.08 mg/L 控制口径）。
	THMLimitUgL float64 `json:"thm_limit_ug_l"`
}

// DecayConfig 氯衰减动力学参数（20°C 参考温度）。
type DecayConfig struct {
	// BulkK20 主体水一阶衰减系数 1/h，默认 0.045（半衰约 15h）。
	BulkK20 float64 `json:"bulk_k20_1h"`
	// Q10 温度每升高 10°C 衰减速率乘子，默认 1.7。
	Q10 float64 `json:"q10_decay"`
	// TRef 参考温度 °C，默认 20。
	TRef float64 `json:"t_ref_c"`
	// WallKw 管材管壁耗氯速度表（m/h，20°C）；key 为归一化管材名。
	WallKw map[string]float64 `json:"wall_kw_m_h,omitempty"`
}

// DBPConfig THM（三卤甲烷）生成代理模型参数。
//
// 每个水团沿管段增量累积：
//
//	ΔTHM[μg/L] = K * TOC^TOCExp * D^DoseExp * τ^TimeExp * Q10db^((T-TRef)/10)
//
// D 为该水团已累计接触的投加量 mg/L，τ 为该管段停留小时数；
// 分段求和使“越早投加、接触越久”的氯贡献更多副产物，符合补氯点后移的优化直觉。
type DBPConfig struct {
	K       float64 `json:"k"`
	TOCExp  float64 `json:"toc_exp"`
	DoseExp float64 `json:"dose_exp"`
	TimeExp float64 `json:"time_exp"`
	Q10     float64 `json:"q10"`
	TRef    float64 `json:"t_ref_c"`
}

// Weights 第二阶段（DBP/成本/平滑）标量目标权重。
type Weights struct {
	DBP    float64 `json:"dbp"`    // 对 Σ max(0,THM-limit)^2 (μg/L)^2 的权重
	Cost   float64 `json:"cost"`   // 对全天投氯量 kg/day 的权重
	Smooth float64 `json:"smooth"` // 对逐小时跳变平方和的权重
}

// OptimizeConfig 优化器配置。
type OptimizeConfig struct {
	MaxEvals  int     `json:"max_evals,omitempty"`
	StepStart float64 `json:"step_start_mg_l,omitempty"`
	StepMin   float64 `json:"step_min_mg_l,omitempty"`
	MaxPasses int     `json:"max_passes,omitempty"`
	Fast      bool    `json:"fast,omitempty"`
	// FloorMarginMgL 优化目标下限 = quality.residual_min_mg_l + 该裕度（默认 0.03）。
	FloorMarginMgL float64 `json:"floor_margin_mg_l,omitempty"`
	// TasteMarginMgL 优化目标上限 = quality.taste_max_mg_l - 该裕度（默认 0.08）。
	TasteMarginMgL float64 `json:"taste_margin_mg_l,omitempty"`
	Weights        Weights `json:"weights,omitempty"`
}

// Schedule24 把调度数组规整为长度 24：空 -> 默认常数；长度 1 -> 常数；长度 24 -> 原样。
func Schedule24(v []float64, def float64) ([]float64, error) {
	if len(v) == 0 {
		out := make([]float64, 24)
		for i := range out {
			out[i] = def
		}
		return out, nil
	}
	if len(v) == 1 {
		out := make([]float64, 24)
		for i := range out {
			out[i] = v[0]
		}
		return out, nil
	}
	if len(v) == 24 {
		out := make([]float64, 24)
		copy(out, v)
		return out, nil
	}
	return nil, fmt.Errorf("24小时调度数组长度必须为 0/1/24，实际为 %d", len(v))
}

// Normalize 填充默认值并做基本规整（不做跨字段校验，校验见 Validate）。
func (in *Input) Normalize() error {
	if in.WarmupHours <= 0 {
		in.WarmupHours = 48
	}
	if in.SubstepHours <= 0 || in.SubstepHours > 1 {
		in.SubstepHours = 0.25
	}
	if in.TOC <= 0 {
		in.TOC = 2.2
	}
	var err error
	if in.WaterTemp24, err = Schedule24(in.WaterTemp24, 20); err != nil {
		return fmt.Errorf("water_temp_24h: %w", err)
	}
	if in.DemandPattern24, err = Schedule24(in.DemandPattern24, 1); err != nil {
		return fmt.Errorf("demand_pattern_24h: %w", err)
	}
	q := &in.Quality
	if q.ResidualMinMgL <= 0 {
		q.ResidualMinMgL = 0.10
	}
	if q.RegulatoryMinMgL <= 0 {
		q.RegulatoryMinMgL = 0.05
	}
	if q.TasteMaxMgL <= 0 {
		q.TasteMaxMgL = 0.60
	}
	if q.PlantMaxMgL <= 0 {
		q.PlantMaxMgL = 4.0
	}
	if q.THMLimitUgL <= 0 {
		q.THMLimitUgL = 80
	}
	d := &in.Decay
	if d.BulkK20 <= 0 {
		d.BulkK20 = 0.06 // 主体水半衰约 11.5h（含 TOC 耗氯的运营常见量级）
	}
	if d.Q10 <= 0 {
		d.Q10 = 1.8
	}
	if d.TRef == 0 {
		d.TRef = 20
	}
	if len(d.WallKw) == 0 {
		d.WallKw = DefaultWallKw()
	}
	b := &in.DBP
	if b.K <= 0 {
		b.K = 3.4
	}
	if b.TOCExp <= 0 {
		b.TOCExp = 1.1
	}
	if b.DoseExp <= 0 {
		b.DoseExp = 1.0
	}
	if b.TimeExp <= 0 {
		b.TimeExp = 0.45
	}
	if b.Q10 <= 0 {
		b.Q10 = 1.7
	}
	if b.TRef == 0 {
		b.TRef = 20
	}
	o := &in.Optimize
	if o.MaxEvals <= 0 {
		o.MaxEvals = 8000
	}
	if o.StepStart <= 0 {
		o.StepStart = 0.35
	}
	if o.StepMin <= 0 {
		o.StepMin = 0.005
	}
	if o.MaxPasses <= 0 {
		o.MaxPasses = 60
	}
	if o.FloorMarginMgL <= 0 {
		o.FloorMarginMgL = 0.03
	}
	if o.TasteMarginMgL <= 0 {
		o.TasteMarginMgL = 0.08
	}
	if o.Weights.DBP <= 0 {
		o.Weights.DBP = 1.0
	}
	if o.Weights.Cost <= 0 {
		o.Weights.Cost = 2.0
	}
	if o.Weights.Smooth <= 0 {
		o.Weights.Smooth = 1.0
	}
	if in.Plant != nil {
		if in.Plant.Flow24, err = Schedule24(in.Plant.Flow24, 0); err != nil {
			return fmt.Errorf("plant.flow_24h: %w", err)
		}
		if in.Plant.Temp24, err = Schedule24(in.Plant.Temp24, 0); err != nil {
			return fmt.Errorf("plant.temp_24h: %w", err)
		}
	}
	for i := range in.PumpStations {
		ps := &in.PumpStations[i]
		if ps.Flow24, err = Schedule24(ps.Flow24, 0); err != nil {
			return fmt.Errorf("pump_stations[%d].flow_24h: %w", i, err)
		}
		if ps.Temp24, err = Schedule24(ps.Temp24, 0); err != nil {
			return fmt.Errorf("pump_stations[%d].temp_24h: %w", i, err)
		}
	}
	for i := range in.Nodes {
		n := &in.Nodes[i]
		if len(n.Demand24) > 0 {
			if n.Demand24, err = Schedule24(n.Demand24, n.BaseDemand); err != nil {
				return fmt.Errorf("nodes[%s].demand_24h: %w", n.ID, err)
			}
		}
	}
	for i := range in.DosePoints {
		dp := &in.DosePoints[i]
		if dp.MaxMgL <= 0 {
			dp.MaxMgL = 3.0
		}
		if dp.MinMgL < 0 {
			dp.MinMgL = 0
		}
	}
	return nil
}

// DefaultWallKw 管材在 20°C 的管壁耗氯“速度”系数 Kw（m/h）。
// 管壁一阶衰减项 = 4*Kw/D（D 为管径 m），即 k_wall = Kw * A/V 的倒数形式 4Kw/D。
// 数值为运营建模常用量级（新塑料管几乎不耗氯，老旧铸铁管最显著），可用实测数据标定覆盖。
func DefaultWallKw() map[string]float64 {
	return map[string]float64{
		"PVC":       0.0010,
		"PE":        0.0012,
		"HDPE":      0.0012,
		"PE100":     0.0012,
		"DI":        0.0035, // 球墨铸铁（内衬）
		"DUCTILE":   0.0035,
		"CI":        0.0100, // 普通铸铁（老旧、无内衬）
		"CAST_IRON": 0.0100,
		"OLD_CI":    0.0160, // 超期服役/结垢铸铁
		"STEEL":     0.0045,
		"CONCRETE":  0.0022,
		"RC":        0.0022,
		"ASBESTOS":  0.0060,
	}
}

// DefaultCHW 管材默认 Hazen-Williams 糙率系数。
func DefaultCHW(material string) float64 {
	switch strings.ToUpper(strings.TrimSpace(material)) {
	case "PVC":
		return 150
	case "PE", "HDPE", "PE100":
		return 145
	case "DI", "DUCTILE":
		return 125
	case "CI", "CAST_IRON", "OLD_CI", "ASBESTOS":
		return 100
	case "STEEL":
		return 110
	case "CONCRETE", "RC":
		return 115
	default:
		return 110
	}
}

// Validate 校验输入拓扑与参数，返回问题列表（error 表示无法计算，warning 表示可算但需关注）。
func (in *Input) Validate() (warnings []string, err error) {
	if len(in.Nodes) < 2 {
		return nil, fmt.Errorf("至少需要 2 个节点，实际 %d", len(in.Nodes))
	}
	if len(in.Pipes) < 1 {
		return nil, fmt.Errorf("至少需要 1 条管段")
	}
	if len(in.DosePoints) == 0 {
		return nil, fmt.Errorf("至少需要 1 个投氯点")
	}
	nodeIdx := make(map[string]int, len(in.Nodes))
	for i, n := range in.Nodes {
		if strings.TrimSpace(n.ID) == "" {
			return nil, fmt.Errorf("nodes[%d] 缺少 id", i)
		}
		if _, dup := nodeIdx[n.ID]; dup {
			return nil, fmt.Errorf("节点 id 重复: %s", n.ID)
		}
		nodeIdx[n.ID] = i
		if n.BaseDemand < 0 {
			return nil, fmt.Errorf("节点 %s 用水量不能为负", n.ID)
		}
	}
	pipeIDs := make(map[string]bool, len(in.Pipes))
	adj := make([][]int, len(in.Nodes))
	indeg := make([]int, len(in.Nodes))
	outdeg := make([]int, len(in.Nodes))
	for i, p := range in.Pipes {
		if strings.TrimSpace(p.ID) == "" {
			return nil, fmt.Errorf("pipes[%d] 缺少 id", i)
		}
		if pipeIDs[p.ID] {
			return nil, fmt.Errorf("管段 id 重复: %s", p.ID)
		}
		pipeIDs[p.ID] = true
		u, ok1 := nodeIdx[p.From]
		v, ok2 := nodeIdx[p.To]
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("管段 %s 的端点 %s/%s 不存在", p.ID, p.From, p.To)
		}
		if u == v {
			return nil, fmt.Errorf("管段 %s 不能自环", p.ID)
		}
		if p.LengthM <= 0 {
			return nil, fmt.Errorf("管段 %s 长度必须为正", p.ID)
		}
		if p.DiameterMM <= 0 {
			return nil, fmt.Errorf("管段 %s 管径必须为正", p.ID)
		}
		if _, ok := in.Decay.WallKw[strings.ToUpper(p.Material)]; !ok {
			warnings = append(warnings, fmt.Sprintf("管段 %s 管材 %q 无衰减参数，按默认管壁系数处理", p.ID, p.Material))
		}
		adj[u] = append(adj[u], v)
		outdeg[u]++
		indeg[v]++
	}
	for i, dp := range in.DosePoints {
		if strings.TrimSpace(dp.ID) == "" {
			return nil, fmt.Errorf("dose_points[%d] 缺少 id", i)
		}
		if _, ok := nodeIdx[dp.NodeID]; !ok {
			return nil, fmt.Errorf("投氯点 %s 所在节点 %s 不存在", dp.ID, dp.NodeID)
		}
		if dp.MinMgL > dp.MaxMgL {
			return nil, fmt.Errorf("投氯点 %s 的 min > max", dp.ID)
		}
	}
	// 一个节点至多一个投氯点（浓度增量模型的约束）。
	doseNode := map[string]string{}
	for _, dp := range in.DosePoints {
		if prev, ok := doseNode[dp.NodeID]; ok {
			return nil, fmt.Errorf("节点 %s 同时有投氯点 %s 和 %s，暂不支持同节点多点", dp.NodeID, prev, dp.ID)
		}
		doseNode[dp.NodeID] = dp.ID
	}
	for i, ps := range in.PumpStations {
		if _, ok := nodeIdx[ps.NodeID]; !ok {
			return nil, fmt.Errorf("泵站 %s 的节点 %s 不存在", ps.ID, ps.NodeID)
		}
		if ps.PipeID != "" {
			if !pipeIDs[ps.PipeID] {
				return nil, fmt.Errorf("泵站 %s 固定管段 %s 不存在", ps.ID, ps.PipeID)
			}
		}
		if i == -1 {
			_ = i
		}
	}
	if in.Plant != nil {
		if _, ok := nodeIdx[in.Plant.NodeID]; !ok {
			return nil, fmt.Errorf("水厂节点 %s 不存在", in.Plant.NodeID)
		}
	}
	// 连通性（忽略方向的无向连通）。
	seen := make([]bool, len(in.Nodes))
	stack := []int{0}
	seen[0] = true
	for len(stack) > 0 {
		u := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, p := range in.Pipes {
			v := -1
			if nodeIdx[p.From] == u {
				v = nodeIdx[p.To]
			} else if nodeIdx[p.To] == u {
				v = nodeIdx[p.From]
			}
			if v >= 0 && !seen[v] {
				seen[v] = true
				stack = append(stack, v)
			}
		}
	}
	for i, ok := range seen {
		if !ok {
			return nil, fmt.Errorf("节点 %s 与管网主体不连通", in.Nodes[i].ID)
		}
	}
	terminalCount := 0
	for i, n := range in.Nodes {
		isTerm := n.Terminal || outdeg[i] == 0
		if isTerm {
			terminalCount++
		}
	}
	if terminalCount == 0 {
		warnings = append(warnings, "未识别到末梢考核节点（无流出管且未标记 terminal）")
	}
	if len(in.Nodes) < 20 || len(in.Nodes) > 30 {
		warnings = append(warnings, fmt.Sprintf("示例场景建议 20~30 个节点，当前 %d 个", len(in.Nodes)))
	}
	// 水量平衡粗检：水源平均流量均值 vs 节点平均用水之和。
	var supply, demand float64
	if in.Plant != nil {
		for _, q := range in.Plant.Flow24 {
			supply += q
		}
		supply /= 24
	}
	for _, ps := range in.PumpStations {
		if ps.PipeID == "" { // 边界入流型泵站才计入水源
			avg := 0.0
			for _, q := range ps.Flow24 {
				avg += q
			}
			supply += avg / 24
		}
	}
	for _, n := range in.Nodes {
		nodeAvg := 0.0
		if len(n.Demand24) == 24 {
			for _, q := range n.Demand24 {
				nodeAvg += q
			}
			nodeAvg /= 24
		} else {
			for _, p := range in.DemandPattern24 {
				nodeAvg += n.BaseDemand * p
			}
			nodeAvg /= 24
		}
		demand += nodeAvg
	}
	if supply > 0 && demand > 0 {
		ratio := math.Abs(supply-demand) / demand
		if ratio > 0.05 {
			warnings = append(warnings, fmt.Sprintf("水源平均流量 %.0f m³/h 与节点平均用水 %.0f m³/h 偏差 %.1f%%，水力平衡可能出现钳制", supply, demand, ratio*100))
		}
	}
	return warnings, nil
}

// TerminalIndices 返回末梢考核节点下标（显式标记或无流出管的叶子）。
func (in *Input) TerminalIndices() []int {
	outdeg := make([]int, len(in.Nodes))
	for _, p := range in.Pipes {
		outdeg[indexOf(in.Nodes, p.From)]++
	}
	var out []int
	for i, n := range in.Nodes {
		if n.Terminal || outdeg[i] == 0 {
			out = append(out, i)
		}
	}
	return out
}

func indexOf(ns []Node, id string) int {
	for i := range ns {
		if ns[i].ID == id {
			return i
		}
	}
	return -1
}
