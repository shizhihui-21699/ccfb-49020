// Package calc 是服务编排层：输入校验 -> 水力求解 -> 优化/评估 -> 报告 DTO。
// HTTP API 与命令行共用同一套逻辑。
package calc

import (
	"fmt"
	"math"
	"sort"

	"chlorinecalc/internal/hydraulics"
	"chlorinecalc/internal/model"
	"chlorinecalc/internal/optim"
	"chlorinecalc/internal/wq"
)

// Policy 说明冲突取舍策略（本服务的明确决策）。
type Policy struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Statement string `json:"statement"`
	Tradeoff  string `json:"tradeoff"`
}

// DosingPlan 单个投氯点的 24h 计划。
type DosingPlan struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	NodeID     string    `json:"node_id"`
	Kind       string    `json:"kind"`
	MaxMgL     float64   `json:"max_mg_l"`
	DoseMgL    []float64 `json:"dose_mg_l_24h"`
	MassKgH    []float64 `json:"mass_kg_h_24h"`
	TotalKgDay float64   `json:"total_kg_day"`
}

// PipeReport 管段水力结果。
type PipeReport struct {
	ID           string    `json:"id"`
	From         string    `json:"from"`
	To           string    `json:"to"`
	Material     string    `json:"material"`
	DiameterMM   float64   `json:"diameter_mm"`
	LengthM      float64   `json:"length_m"`
	FlowM3H      []float64 `json:"flow_m3h_24h"` // 沿标称方向有符号
	AvgFlowM3H   float64   `json:"avg_abs_flow_m3h"`
	TravelAvgH   float64   `json:"travel_avg_h"`
	ReverseHours int       `json:"reverse_hours"`
}

// HydraulicsReport 水力汇总。
type HydraulicsReport struct {
	Pipes             []PipeReport `json:"pipes"`
	MaxBalanceErrM3H  float64      `json:"max_balance_error_m3h"`
	ReversePipes      []string     `json:"reverse_pipes"`
	AvgTravelMaxPathH float64      `json:"note"`
}

// TerminalReport 末梢节点考核明细。
type TerminalReport struct {
	NodeID      string  `json:"node_id"`
	NodeName    string  `json:"node_name"`
	MinResidual float64 `json:"min_residual_mg_l"`
	MinAtHour   int     `json:"min_at_hour"`
	MaxResidual float64 `json:"max_residual_mg_l"`
	MaxAtHour   int     `json:"max_at_hour"`
	MaxTHMUGL   float64 `json:"max_thm_ug_l"`
	THMAtHour   int     `json:"thm_at_hour"`
	MaxAgeH     float64 `json:"max_age_h"`
	FloorMargin float64 `json:"floor_margin_mg_l"` // 最低余氯 - 强制下限
	TasteMargin float64 `json:"taste_margin_mg_l"` // 味觉上限 - 最高余氯
}

// ConstraintStatus 约束满足状态。
type ConstraintStatus struct {
	Key    string  `json:"key"`
	Name   string  `json:"name"`
	Actual float64 `json:"actual"`
	Limit  float64 `json:"limit"`
	Met    bool    `json:"met"`
	Unit   string  `json:"unit"`
	Detail string  `json:"detail,omitempty"`
}

// Summary 关键指标摘要。
type Summary struct {
	Status              string  `json:"status"`
	TotalDoseKgDay      float64 `json:"total_dose_kg_day"`
	MinTerminalResidual float64 `json:"min_terminal_residual_mg_l"`
	MinResidualNode     string  `json:"min_residual_node"`
	MinResidualHour     int     `json:"min_residual_hour"`
	MaxTerminalResidual float64 `json:"max_terminal_residual_mg_l"`
	MaxTHMUGL           float64 `json:"max_thm_ug_l"`
	MaxTHMNode          string  `json:"max_thm_node"`
	MaxTHMHour          int     `json:"max_thm_hour"`
	MaxAgeH             float64 `json:"max_age_h"`
	NodeCount           int     `json:"node_count"`
	PipeCount           int     `json:"pipe_count"`
	DosePointCount      int     `json:"dose_point_count"`
	TerminalCount       int     `json:"terminal_count"`
}

// NodeGeo 节点几何/分类信息（供可视化）。
type NodeGeo struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Terminal bool    `json:"terminal"`
	Dose     bool    `json:"dose_point"`
}

// PipeGeo 管段几何信息。
type PipeGeo struct {
	ID         string  `json:"id"`
	From       string  `json:"from"`
	To         string  `json:"to"`
	Material   string  `json:"material"`
	DiameterMM float64 `json:"diameter_mm"`
	LengthM    float64 `json:"length_m"`
}

// NetworkInfo 网络几何快照。
type NetworkInfo struct {
	Nodes []NodeGeo `json:"nodes"`
	Pipes []PipeGeo `json:"pipes"`
}

// Report 完整计算报告（API/CLI 输出）。
type Report struct {
	Name        string                   `json:"name"`
	Policy      Policy                   `json:"policy"`
	Status      string                   `json:"status"` // ok | conflict | infeasible | simulated
	Mode        string                   `json:"mode"`   // optimized | simulate
	Warnings    []string                 `json:"warnings"`
	Summary     Summary                  `json:"summary"`
	Constraints []ConstraintStatus       `json:"constraints"`
	Plans       []DosingPlan             `json:"dosing_plan"`
	NodeSeries  map[string][]wq.NodeHour `json:"node_series"`
	Terminals   []TerminalReport         `json:"terminals"`
	Network     NetworkInfo              `json:"network"`
	Hydraulics  HydraulicsReport         `json:"hydraulics"`
	Conflicts   []optim.Conflict         `json:"conflicts"`
	Optimizer   *optim.Report            `json:"optimizer,omitempty"`
}

// DefaultPolicy 本服务采用的冲突取舍策略。
func DefaultPolicy() Policy {
	return Policy{
		ID:       "residual_safety_first",
		Title:    "余氯安全优先，消毒副产物次之",
		Tradeoff: "副产物与余氯两头顾不上时，保末梢余氯安全，压 THM 并告警",
		Statement: "末梢游离余氯是抑制管网中致病菌再繁殖的最后屏障，属于不可妥协的安全约束；" +
			"三卤甲烷等消毒副产物是长期健康风险，其限值在本服务中作为优化目标与冲突告警。" +
			"计算先保证所有末梢逐小时余氯落在[强制下限, 味觉上限]区间，再在该约束下最小化 THM 越限与全天投药量；" +
			"若压到余氯下限附近 THM 仍超标，方案仍输出满足余氯安全的投加计划，并给出 dbp_vs_residual 冲突告警与工艺建议，" +
			"绝不以末梢余氯低于安全限值为代价换取副产物达标。",
	}
}

// Run 执行完整计算。
func Run(in *model.Input) (*Report, error) {
	if err := in.Normalize(); err != nil {
		return nil, fmt.Errorf("参数规整失败: %w", err)
	}
	warnings, err := in.Validate()
	if err != nil {
		return nil, err
	}
	fl, net, hwWarn, err := hydraulics.Solve(in)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, hwWarn...)

	var doses [][]float64
	var sim *wq.Result
	var optRep *optim.Report
	var conflicts []optim.Conflict
	mode := "optimized"
	status := "ok"

	if len(in.FixedDoses) > 0 {
		mode = "simulate"
		status = "simulated"
		doses = fixedDoseMatrix(in)
		sim = optim.Evaluate(in, fl, doses)
	} else {
		optRes, err := optim.Optimize(in, fl)
		if err != nil {
			return nil, err
		}
		doses = optRes.Doses
		sim = optRes.Sim
		optRep = &optRes.Report
		conflicts = optRes.Conflicts
		status = optRes.Report.Status
	}

	rep := buildReport(in, fl, net, doses, sim, mode, status, warnings, conflicts, optRep)
	return rep, nil
}

func fixedDoseMatrix(in *model.Input) [][]float64 {
	d := make([][]float64, len(in.DosePoints))
	for p, dp := range in.DosePoints {
		d[p] = make([]float64, 24)
		if v, ok := in.FixedDoses[dp.ID]; ok {
			s24, err := model.Schedule24(v, dp.MinMgL)
			if err == nil {
				copy(d[p], s24)
			}
		}
	}
	return d
}

func buildReport(in *model.Input, fl *hydraulics.Flows, net *hydraulics.Network,
	doses [][]float64, sim *wq.Result, mode, status string,
	warnings []string, conflicts []optim.Conflict, optRep *optim.Report) *Report {

	rep := &Report{
		Name:       in.Name,
		Policy:     DefaultPolicy(),
		Status:     status,
		Mode:       mode,
		Warnings:   warnings,
		Conflicts:  conflicts,
		Optimizer:  optRep,
		NodeSeries: map[string][]wq.NodeHour{},
	}

	// 投加计划。
	for p, dp := range in.DosePoints {
		total := 0.0
		mass := sim.DoseMassKgH[p]
		for h := 0; h < 24; h++ {
			total += mass[h]
		}
		rep.Plans = append(rep.Plans, DosingPlan{
			ID: dp.ID, Name: dp.Name, NodeID: dp.NodeID, Kind: dp.Kind,
			MaxMgL:     dp.MaxMgL,
			DoseMgL:    r3Slice(doses[p]),
			MassKgH:    r3Slice(mass),
			TotalKgDay: round3(total),
		})
	}

	// 节点逐小时序列。
	for nn, nd := range in.Nodes {
		series := make([]wq.NodeHour, 24)
		for h := 0; h < 24; h++ {
			s := sim.NodeHour[nn][h]
			series[h] = wq.NodeHour{
				ResidualAvg: round3(s.ResidualAvg),
				ResidualMin: round3(s.ResidualMin),
				ResidualMax: round3(s.ResidualMax),
				THMAvgUgL:   round2(s.THMAvgUgL),
				THMMaxUgL:   round2(s.THMMaxUgL),
				AgeAvgH:     round2(s.AgeAvgH),
			}
		}
		rep.NodeSeries[nd.ID] = series
	}

	// 末梢明细。
	for _, tn := range sim.TerminalIdx {
		nd := in.Nodes[tn]
		tr := TerminalReport{NodeID: nd.ID, NodeName: nd.Name}
		tr.MinResidual = math.Inf(1)
		tr.MaxResidual = math.Inf(-1)
		tr.MaxTHMUGL = math.Inf(-1)
		for h := 0; h < 24; h++ {
			s := sim.NodeHour[tn][h]
			if s.ResidualMin < tr.MinResidual {
				tr.MinResidual, tr.MinAtHour = s.ResidualMin, h
			}
			if s.ResidualMax > tr.MaxResidual {
				tr.MaxResidual, tr.MaxAtHour = s.ResidualMax, h
			}
			if s.THMMaxUgL > tr.MaxTHMUGL {
				tr.MaxTHMUGL, tr.THMAtHour = s.THMMaxUgL, h
			}
			if s.AgeAvgH > tr.MaxAgeH {
				tr.MaxAgeH = s.AgeAvgH
			}
		}
		tr.FloorMargin = tr.MinResidual - in.Quality.ResidualMinMgL
		tr.TasteMargin = in.Quality.TasteMaxMgL - tr.MaxResidual
		tr.MinResidual = round3(tr.MinResidual)
		tr.MaxResidual = round3(tr.MaxResidual)
		tr.MaxTHMUGL = round2(tr.MaxTHMUGL)
		tr.MaxAgeH = round2(tr.MaxAgeH)
		tr.FloorMargin = round3(tr.FloorMargin)
		tr.TasteMargin = round3(tr.TasteMargin)
		rep.Terminals = append(rep.Terminals, tr)
	}
	sort.Slice(rep.Terminals, func(i, j int) bool {
		return rep.Terminals[i].MinResidual < rep.Terminals[j].MinResidual
	})

	// 约束状态。
	m := sim.Metrics
	rep.Constraints = []ConstraintStatus{
		{
			Key: "residual_floor", Name: "末梢余氯强制下限",
			Actual: round3(m.MinTerminalResidual), Limit: in.Quality.ResidualMinMgL,
			Met: m.MinTerminalResidual >= in.Quality.ResidualMinMgL-1e-6, Unit: "mg/L",
			Detail: fmt.Sprintf("最不利点 %s %02d:00；国标末梢限值 %.2f mg/L", m.WorstLowResidual.NodeID, m.WorstLowResidual.Hour, in.Quality.RegulatoryMinMgL),
		},
		{
			Key: "taste_ceiling", Name: "末梢防味余氯上限",
			Actual: round3(m.MaxTerminalResidual), Limit: in.Quality.TasteMaxMgL,
			Met: m.MaxTerminalResidual <= in.Quality.TasteMaxMgL+1e-6, Unit: "mg/L",
			Detail: fmt.Sprintf("最高时点 %s %02d:00", m.WorstTaste.NodeID, m.WorstTaste.Hour),
		},
		{
			Key: "thm_limit", Name: "THM 预测上限",
			Actual: round2(m.MaxTHMUGL), Limit: in.Quality.THMLimitUgL,
			Met: m.MaxTHMUGL <= in.Quality.THMLimitUgL*1.02, Unit: "μg/L",
			Detail: fmt.Sprintf("最高点 %s %02d:00（规划代理模型，需实测标定）", m.WorstTHM.NodeID, m.WorstTHM.Hour),
		},
		{
			Key: "dose_bounds", Name: "投加点流量上限",
			Actual: maxDose(doses), Limit: maxMaxDose(in),
			Met: doseWithinBounds(in, doses), Unit: "mg/L",
		},
	}

	// 网络几何（供可视化）。
	doseNodeSet := map[string]bool{}
	for _, dp := range in.DosePoints {
		doseNodeSet[dp.NodeID] = true
	}
	rep.Network.Nodes = make([]NodeGeo, 0, len(in.Nodes))
	for _, nd := range in.Nodes {
		rep.Network.Nodes = append(rep.Network.Nodes, NodeGeo{
			ID: nd.ID, Name: nd.Name, Type: nd.Type, X: nd.X, Y: nd.Y,
			Terminal: nd.Terminal || isLeafNode(in, nd.ID),
			Dose:     doseNodeSet[nd.ID],
		})
	}
	rep.Network.Pipes = make([]PipeGeo, 0, len(in.Pipes))
	for _, p := range in.Pipes {
		rep.Network.Pipes = append(rep.Network.Pipes, PipeGeo{
			ID: p.ID, From: p.From, To: p.To, Material: p.Material,
			DiameterMM: p.DiameterMM, LengthM: p.LengthM,
		})
	}

	// 水力报告。
	hr := HydraulicsReport{MaxBalanceErrM3H: round3(maxFloat(fl.BalanceErr)), ReversePipes: fl.ReversePipes}
	for ei, p := range in.Pipes {
		pr := PipeReport{
			ID: p.ID, From: p.From, To: p.To, Material: p.Material,
			DiameterMM: p.DiameterMM, LengthM: p.LengthM,
			FlowM3H: r2Slice(fl.Q[ei]),
		}
		sumAbs, sumTrav := 0.0, 0.0
		rev := 0
		for h := 0; h < 24; h++ {
			sumAbs += math.Abs(fl.Q[ei][h])
			sumTrav += fl.TravelHours[ei][h]
			if fl.Q[ei][h] < -0.5 {
				rev++
			}
		}
		pr.AvgFlowM3H = round1(sumAbs / 24)
		pr.TravelAvgH = round2(sumTrav / 24)
		pr.ReverseHours = rev
		hr.Pipes = append(hr.Pipes, pr)
	}
	rep.Hydraulics = hr

	rep.Summary = Summary{
		Status:              status,
		TotalDoseKgDay:      round2(m.TotalDoseKgDay),
		MinTerminalResidual: round3(m.MinTerminalResidual),
		MinResidualNode:     m.WorstLowResidual.NodeID,
		MinResidualHour:     m.WorstLowResidual.Hour,
		MaxTerminalResidual: round3(m.MaxTerminalResidual),
		MaxTHMUGL:           round2(m.MaxTHMUGL),
		MaxTHMNode:          m.WorstTHM.NodeID,
		MaxTHMHour:          m.WorstTHM.Hour,
		MaxAgeH:             round2(m.MaxAgeH),
		NodeCount:           len(in.Nodes),
		PipeCount:           len(in.Pipes),
		DosePointCount:      len(in.DosePoints),
		TerminalCount:       len(sim.TerminalIdx),
	}
	return rep
}

func isLeafNode(in *model.Input, id string) bool {
	for _, p := range in.Pipes {
		if p.From == id {
			return false
		}
	}
	return true
}

func maxDose(d [][]float64) float64 {
	mx := 0.0
	for p := range d {
		for _, v := range d[p] {
			mx = math.Max(mx, v)
		}
	}
	return round3(mx)
}

func maxMaxDose(in *model.Input) float64 {
	mx := 0.0
	for _, dp := range in.DosePoints {
		mx = math.Max(mx, dp.MaxMgL)
	}
	return mx
}

func doseWithinBounds(in *model.Input, d [][]float64) bool {
	for p, dp := range in.DosePoints {
		for _, v := range d[p] {
			if v < dp.MinMgL-1e-9 || v > dp.MaxMgL+1e-9 {
				return false
			}
		}
	}
	return true
}

func maxFloat(v []float64) float64 {
	m := 0.0
	for _, x := range v {
		m = math.Max(m, x)
	}
	return m
}

func round1(v float64) float64 { return mathRound(v, 1) }
func round2(v float64) float64 { return mathRound(v, 2) }
func round3(v float64) float64 { return mathRound(v, 3) }

func mathRound(v float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return float64(int64(v*p+0.5)) / p
}

func r2Slice(v []float64) []float64 {
	out := make([]float64, len(v))
	for i := range v {
		out[i] = round2(v[i])
	}
	return out
}

func r3Slice(v []float64) []float64 {
	out := make([]float64, len(v))
	for i := range v {
		out[i] = round3(v[i])
	}
	return out
}
