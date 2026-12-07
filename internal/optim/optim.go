// Package optim 实现投加量优化。
//
// 决策优先级（本服务的明确取舍）：
//  1. 末梢游离余氯带 [residual_min, taste_max] 是安全/口感硬约束，最高优先；
//     优化时在硬约束内侧再设一个“运营目标带”（下限+裕度 / 上限-裕度），避免解贴边界、
//     对模型误差与工况波动过于敏感；
//  2. 在余氯带可行的前提下，最小化 THM 越限惩罚与全天投药量，并平滑逐小时调节；
//  3. 若把余氯压到下限附近 THM 仍超标，则判定“副产物与余氯冲突”，
//     输出满足余氯安全的方案并给出冲突告警与运营建议——即两头顾不上时保余氯。
//
// 算法：确定性的坐标下降 + 逐坐标多步长候选线搜索（每个坐标在当前值两侧取
// 一组步长与上下界候选，选罚函数最优），随后用细步长模式搜索打磨。
// 全部评估为确定性仿真，无随机数、无外部依赖。搜索阶段用较粗子步控制成本，
// 最终方案用输入指定子步精确复核。
package optim

import (
	"fmt"
	"math"
	"time"

	"chlorinecalc/internal/hydraulics"
	"chlorinecalc/internal/model"
	"chlorinecalc/internal/wq"
)

// Conflict 约束冲突报告。
type Conflict struct {
	Type     string   `json:"type"`     // residual_infeasible | dbp_vs_residual
	Severity string   `json:"severity"` // critical | warning
	Message  string   `json:"message"`
	NodeID   string   `json:"node_id,omitempty"`
	Hour     int      `json:"hour,omitempty"`
	Value    float64  `json:"value,omitempty"`
	Limit    float64  `json:"limit,omitempty"`
	Suggest  []string `json:"suggestions,omitempty"`
}

// Report 优化过程报告。
type Report struct {
	Evals          int     `json:"sim_evaluations"`
	Passes         int     `json:"search_passes"`
	ElapsedMS      int64   `json:"elapsed_ms"`
	FinalBandMax   float64 `json:"final_band_max_mg_l"`
	FinalObjective float64 `json:"final_objective"`
	Status         string  `json:"status"` // ok | conflict | infeasible
}

// Result 优化结果。
type Result struct {
	Doses     [][]float64 `json:"doses_mg_l"` // [dosePoint][24]
	Sim       *wq.Result  `json:"-"`
	Report    Report      `json:"report"`
	Conflicts []Conflict  `json:"conflicts"`
}

// 罚函数权重（浓度越界统一换算到 (mg/L)^2 量纲后分级）。
const (
	wHardFloor = 1.0e8 // 硬下限真实越界（兜底）
	wHardTaste = 3.0e7 // 硬味觉上限真实越界（兜底）
	wFloorTgt  = 1.0e7 // 运营目标下限（floor+裕度）
	wTasteTgt  = 3.0e6 // 运营目标上限（taste-裕度）
	wDBP       = 1.0e6 // THM 越限（mg/L^2 口径）
	wCost      = 0.5   // 全天投氯 kg/day
	wSmooth    = 0.05  // 逐小时跳变平方和
)

// Smoothness 逐小时（含日界闭环）投加量跳变平方和。
func Smoothness(doses [][]float64) float64 {
	s := 0.0
	for p := range doses {
		for h := 0; h < 24; h++ {
			d := doses[p][h] - doses[p][(h+1)%24]
			s += d * d
		}
	}
	return s
}

func cloneDoses(d [][]float64) [][]float64 {
	out := make([][]float64, len(d))
	for p := range d {
		out[p] = append([]float64(nil), d[p]...)
	}
	return out
}

// SeedDoses 构造温和的初始方案：水厂 0.30 恒投，补氯点按重要性给 0.10~0.18。
// 坐标线搜索会从该种子出发全局优化每个变量，种子只影响收敛路径与速度。
func SeedDoses(in *model.Input) [][]float64 {
	d := make([][]float64, len(in.DosePoints))
	boosterSeed := []float64{0.18, 0.18, 0.12, 0.12} // 与示例补氯点顺序 SE,E,N,C 对应；通用时按序循环
	bi := 0
	for p, dp := range in.DosePoints {
		d[p] = make([]float64, 24)
		v := 0.30
		if dp.Kind != "plant" && dp.ID != "DP-PLANT" {
			if bi < len(boosterSeed) {
				v = boosterSeed[bi]
			} else {
				v = 0.15
			}
			bi++
		}
		for h := 0; h < 24; h++ {
			d[p][h] = v
		}
	}
	return d
}

func clampDose(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// objective 计算分层加权罚函数（越小越好）。所有浓度越界项使用平方和。
func objective(in *model.Input, r *wq.Result, d [][]float64) float64 {
	q := in.Quality
	m := r.Metrics
	floorTgt := q.ResidualMinMgL + in.Optimize.FloorMarginMgL
	tasteTgt := q.TasteMaxMgL - in.Optimize.TasteMarginMgL

	var floorTgtV, tasteTgtV float64
	for _, tn := range r.TerminalIdx {
		for h := 0; h < 24; h++ {
			nh := r.NodeHour[tn][h]
			if v := floorTgt - nh.ResidualMin; v > 0 {
				floorTgtV += v * v
			}
			if v := nh.ResidualMax - tasteTgt; v > 0 {
				tasteTgtV += v * v
			}
		}
	}
	dbpMG2 := m.DBPViolationUG2 / 1.0e6 // (μg/L)^2 -> (mg/L)^2

	j := wHardFloor*m.SafeViolation +
		wHardTaste*m.TasteViolation +
		wFloorTgt*floorTgtV +
		wTasteTgt*tasteTgtV +
		wDBP*dbpMG2 +
		wCost*m.TotalDoseKgDay +
		wSmooth*Smoothness(d)
	return j
}

// Optimize 运行坐标下降 + 线搜索 + 细步打磨。
func Optimize(in *model.Input, fl *hydraulics.Flows) (*Result, error) {
	start := time.Now()
	cfg := in.Optimize
	doseN := len(in.DosePoints)

	// 搜索默认使用与最终复核一致的子步，避免粗/细模型偏差导致剂量欠配；
	// Fast 模式（或显式配置）才用较粗子步换取速度。
	searchIn := in
	if cfg.Fast && in.SubstepHours < 0.5 {
		cp := *in
		cp.SubstepHours = 0.5
		searchIn = &cp
	}

	x := SeedDoses(in)
	evals := 0
	eval := func(d [][]float64) *wq.Result {
		evals++
		return wq.Run(searchIn, fl, d)
	}
	curRes := eval(x)
	curJ := objective(in, curRes, x)

	// 候选步长（在当前值两侧尝试的增量），配合上下界端点。
	coarseSteps := []float64{0.5, 0.22, 0.09, 0.035}
	fineSteps := []float64{0.02, 0.006}

	// 第一阶段：多步长坐标线搜索，若干轮扫描直到无改进或预算耗尽。
	passes := 0
	for sweep := 0; sweep < 3; sweep++ {
		passes++
		sweepImproved := false
		for p := 0; p < doseN; p++ {
			lo := in.DosePoints[p].MinMgL
			hi := in.DosePoints[p].MaxMgL
			for h := 0; h < 24; h++ {
				if evals >= cfg.MaxEvals {
					break
				}
				cur := x[p][h]
				cands := candidateValues(cur, lo, hi, coarseSteps)
				bestV, bestJ, bestRes := cur, curJ, curRes
				for _, v := range cands {
					if evals >= cfg.MaxEvals {
						break
					}
					if math.Abs(v-cur) < 1e-12 {
						continue
					}
					cand := cloneDoses(x)
					cand[p][h] = v
					r := eval(cand)
					j := objective(in, r, cand)
					if j < bestJ-1e-8 {
						bestJ, bestV, bestRes = j, v, r
					}
				}
				if bestV != cur {
					x[p][h] = bestV
					curJ, curRes = bestJ, bestRes
					sweepImproved = true
				}
			}
			if evals >= cfg.MaxEvals {
				break
			}
		}
		if !sweepImproved || evals >= cfg.MaxEvals {
			break
		}
	}

	// 第二阶段：细步长模式打磨（每个坐标试 ±fine 步，取最优）。
	for polish := 0; polish < 4; polish++ {
		passes++
		polishImproved := false
		for p := 0; p < doseN; p++ {
			lo := in.DosePoints[p].MinMgL
			hi := in.DosePoints[p].MaxMgL
			for h := 0; h < 24; h++ {
				if evals >= cfg.MaxEvals {
					break
				}
				cur := x[p][h]
				bestV, bestJ, bestRes := cur, curJ, curRes
				for _, st := range fineSteps {
					for _, dir := range []float64{1, -1} {
						if evals >= cfg.MaxEvals {
							break
						}
						v := clampDose(cur+dir*st, lo, hi)
						if math.Abs(v-cur) < 1e-12 {
							continue
						}
						cand := cloneDoses(x)
						cand[p][h] = v
						r := eval(cand)
						j := objective(in, r, cand)
						if j < bestJ-1e-9 {
							bestJ, bestV, bestRes = j, v, r
						}
					}
				}
				if bestV != cur {
					x[p][h] = bestV
					curJ, curRes = bestJ, bestRes
					polishImproved = true
				}
			}
			if evals >= cfg.MaxEvals {
				break
			}
		}
		if !polishImproved || evals >= cfg.MaxEvals {
			break
		}
	}

	// 用原始子步精度做最终复核仿真。
	final := wq.Run(in, fl, x)
	finalJ := objective(in, final, x)
	elapsed := time.Since(start).Milliseconds()

	res := &Result{
		Doses: x,
		Sim:   final,
		Report: Report{
			Evals:          evals,
			Passes:         passes,
			ElapsedMS:      elapsed,
			FinalBandMax:   final.Metrics.BandMax,
			FinalObjective: finalJ,
		},
	}
	res.Report.Status, res.Conflicts = diagnose(in, final)
	return res, nil
}

// candidateValues 生成一个坐标的候选取值：上下界 + 当前值±各步长（去重、裁剪）。
func candidateValues(cur, lo, hi float64, steps []float64) []float64 {
	seen := map[float64]bool{}
	var out []float64
	add := func(v float64) {
		v = clampDose(v, lo, hi)
		key := math.Round(v*1e6) / 1e6
		if !seen[key] {
			seen[key] = true
			out = append(out, v)
		}
	}
	add(lo)
	add(hi)
	for _, st := range steps {
		add(cur + st)
		add(cur - st)
	}
	return out
}

// diagnose 依据最终精确仿真判定状态并生成冲突说明。
func diagnose(in *model.Input, sim *wq.Result) (string, []Conflict) {
	q := in.Quality
	m := sim.Metrics
	var conflicts []Conflict

	hardFloorBreak := m.MinTerminalResidual < q.ResidualMinMgL-0.005
	hardTasteBreak := m.MaxTerminalResidual > q.TasteMaxMgL+0.005
	if hardFloorBreak || hardTasteBreak {
		w := m.WorstLowResidual
		if hardFloorBreak {
			conflicts = append(conflicts, Conflict{
				Type: "residual_infeasible", Severity: "critical",
				Message: fmt.Sprintf("优化后 %s 在 %02d:00 预测余氯仅 %.3f mg/L，低于强制下限 %.2f mg/L（国标末梢限值 %.2f）；当前补氯点布局/上限可能不足。",
					w.NodeName, w.Hour, w.Value, q.ResidualMinMgL, q.RegulatoryMinMgL),
				NodeID: w.NodeID, Hour: w.Hour, Value: w.Value, Limit: q.ResidualMinMgL,
				Suggest: []string{
					"在该末梢上游增设补氯点或提高最近补氯点上限",
					"检查夜间低流量时段泵站调度与老旧铸铁管淤积/腐蚀",
					"适当提高夜间泵站流量、缩短水龄",
				},
			})
		}
		if hardTasteBreak {
			wt := m.WorstTaste
			conflicts = append(conflicts, Conflict{
				Type: "residual_infeasible", Severity: "warning",
				Message: fmt.Sprintf("优化后 %s 在 %02d:00 预测余氯达 %.3f mg/L，超过防味上限 %.2f mg/L。",
					wt.NodeName, wt.Hour, wt.Value, q.TasteMaxMgL),
				NodeID: wt.NodeID, Hour: wt.Hour, Value: wt.Value, Limit: q.TasteMaxMgL,
				Suggest: []string{"降低对应补氯点该时段投加量", "将投氯点后移、减少近端过量投加"},
			})
		}
		return "infeasible", conflicts
	}

	if m.MaxTHMUGL > q.THMLimitUgL*1.02 {
		w := m.WorstTHM
		conflicts = append(conflicts, Conflict{
			Type: "dbp_vs_residual", Severity: "warning",
			Message: fmt.Sprintf("余氯安全带已满足，但 %s 在 %02d:00 预测 THM 达 %.1f μg/L，超过控制限值 %.0f μg/L。按既定策略优先保末梢余氯安全，未通过压低余氯换取副产物达标。",
				w.NodeName, w.Hour, w.Value, q.THMLimitUgL),
			NodeID: w.NodeID, Hour: w.Hour, Value: w.Value, Limit: q.THMLimitUgL,
			Suggest: []string{
				"强化水厂混凝/活性炭处理，降低原水 TOC 与 THM 前体物（最根本）",
				"夜间低用水时段对远端管线定时冲洗/排污，缩短水龄",
				"将更多投氯量后移至靠近末梢的补氯点，减少水厂预投氯的接触时间",
				"评估改用氯胺等缓释消毒剂（需重新标定衰减与副产物模型）",
				"对老旧铸铁管内衬修复，降低管壁耗氯从而减少总投加量",
			},
		})
		return "conflict", conflicts
	}
	return "ok", nil
}

// Evaluate 直接评估给定方案（不优化）。
func Evaluate(in *model.Input, fl *hydraulics.Flows, doses [][]float64) *wq.Result {
	return wq.Run(in, fl, doses)
}
