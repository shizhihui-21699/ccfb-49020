// Package wq 实现管网水质传输：亚小时级拉格朗日水团（slug）追踪、
// 温度/管材/管径相关的一阶氯衰减、水龄累计，以及 THM 分段生成代理模型。
//
// 时间推进：把每个小时切成若干子步（默认 0.25h）。每条管段维护一个水团 FIFO 队列，
// 水团带“绝对退出时刻”，到期时按入管浓度做指数衰减并累计 THM；
// 节点处按体积加权完全混合，投氯点在混合后以 mg/L 浓度增量加入。
// 先跑 WarmupHours（默认 48h，投加曲线按 24h 周期重复）达到周期稳态，再统计 24h 考核窗口。
package wq

import (
	"math"
	"strings"

	"chlorinecalc/internal/hydraulics"
	"chlorinecalc/internal/model"
)

// NodeHour 一个节点在一个考核小时内的水质统计。
type NodeHour struct {
	ResidualAvg float64 `json:"residual_avg_mg_l"`
	ResidualMin float64 `json:"residual_min_mg_l"`
	ResidualMax float64 `json:"residual_max_mg_l"`
	THMAvgUgL   float64 `json:"thm_avg_ug_l"`
	THMMaxUgL   float64 `json:"thm_max_ug_l"`
	AgeAvgH     float64 `json:"age_avg_h"`
}

// Worst 定位某个极值出现的位置。
type Worst struct {
	NodeID   string  `json:"node_id"`
	NodeName string  `json:"node_name,omitempty"`
	Hour     int     `json:"hour"`
	Value    float64 `json:"value"`
}

// Metrics 优化器使用的标量指标与惩罚项。
type Metrics struct {
	MinTerminalResidual float64 `json:"min_terminal_residual_mg_l"`
	MaxTerminalResidual float64 `json:"max_terminal_residual_mg_l"`
	MaxTHMUGL           float64 `json:"max_thm_ug_l"`
	MaxAgeH             float64 `json:"max_age_h"`
	TotalDoseKgDay      float64 `json:"total_dose_kg_day"`

	// SafeViolation = Σ 末梢小时 max(0, floor - 小时最低余氯)^2，(mg/L)^2
	SafeViolation float64
	// TasteViolation = Σ 末梢小时 max(0, 小时最高余氯 - 味觉上限)^2
	TasteViolation float64
	// DBPViolationUG2 = Σ 全部节点小时 max(0, THM小时最高 - 限值)^2，(μg/L)^2
	DBPViolationUG2 float64
	// BandMax 末梢余氯带的最大越界量（mg/L，双向）。
	BandMax float64

	WorstLowResidual Worst
	WorstTaste       Worst
	WorstTHM         Worst
}

// Result 一次完整仿真的结果。
type Result struct {
	NodeHour    [][]NodeHour `json:"node_hour"`      // [node][24]
	DoseMassKgH [][]float64  `json:"dose_mass_kg_h"` // [dosePoint][24]
	TerminalIdx []int        `json:"terminal_idx"`
	Metrics     Metrics      `json:"metrics"`
	Substeps    int          `json:"substeps"`
	SimHours    float64      `json:"sim_hours"`
}

type slug struct {
	vol     float64 // m³
	cl      float64 // 游离氯 mg/L
	age     float64 // 水龄 h
	dcum    float64 // 累计接触投加量 mg/L
	thm     float64 // 已累计 THM μg/L
	exitAt  float64 // 仿真绝对时刻 h
	transit float64 // 本管段停留 h
	k       float64 // 本管段衰减系数 1/h
	temp    float64 // 入管水温 °C
	dest    int     // 退出后到达节点
}

type acc struct {
	n      int
	sumCl  float64
	minCl  float64
	maxCl  float64
	sumTHM float64
	maxTHM float64
	sumAge float64
}

// Run 执行仿真。doses[p][h] 为第 p 个投氯点 24h 投加浓度 mg/L。
func Run(in *model.Input, fl *hydraulics.Flows, doses [][]float64) *Result {
	n := len(in.Nodes)
	e := len(in.Pipes)
	p := len(in.DosePoints)
	dt := in.SubstepHours
	warmup := in.WarmupHours
	total := warmup + 24

	nodeDose := make(map[int]int, p) // 节点下标 -> 投氯点下标
	for pi, dp := range in.DosePoints {
		nodeDose[nodeIndex(in, dp.NodeID)] = pi
	}
	termIdx := in.TerminalIndices()

	// 每管每小时衰减系数缓存。
	kCache := make([][]float64, e)
	for ei, pipe := range in.Pipes {
		kCache[ei] = make([]float64, 24)
		for h := 0; h < 24; h++ {
			kCache[ei][h] = decayK(in, pipe, h)
		}
	}

	queues := make([][]*slug, e)
	lastCl := make([]float64, n)
	lastAge := make([]float64, n)
	lastDC := make([]float64, n)
	lastTHM := make([]float64, n)

	accs := make([][]acc, n)
	for nn := range accs {
		accs[nn] = make([]acc, 24)
		for h := range accs[nn] {
			a := &accs[nn][h]
			a.minCl = math.Inf(1)
			a.maxCl = math.Inf(-1)
		}
	}

	steps := int(math.Round(total / dt))
	for k := 0; k < steps; k++ {
		t := math.Round(float64(k)*dt*1e6) / 1e6
		h := int(math.Floor(t+1e-9)) % 24
		if h < 0 {
			h += 24
		}
		inEval := t >= warmup-1e-9

		// 1) 到期水团离开管段，沿程衰减/生成 THM，汇入目标节点。
		vSum := make([]float64, n)
		clSum := make([]float64, n)
		ageSum := make([]float64, n)
		dcSum := make([]float64, n)
		thmSum := make([]float64, n)
		for ei := 0; ei < e; ei++ {
			q := queues[ei]
			if len(q) == 0 {
				continue
			}
			kept := make([]*slug, 0, len(q))
			for _, s := range q {
				if s.exitAt <= t+1e-9 {
					s.cl *= math.Exp(-s.k * s.transit)
					s.age += s.transit
					s.thm += dbpDelta(in.DBP, in.TOC, s.dcum, s.transit, s.temp)
					d := s.dest
					vSum[d] += s.vol
					clSum[d] += s.vol * s.cl
					ageSum[d] += s.vol * s.age
					dcSum[d] += s.vol * s.dcum
					thmSum[d] += s.vol * s.thm
				} else {
					kept = append(kept, s)
				}
			}
			queues[ei] = kept
		}

		// 2) 边界水源水团（水厂/入流型泵站）。
		for nn := 0; nn < n; nn++ {
			sq := fl.Injection[nn][h]
			if sq <= 0 {
				continue
			}
			vol := sq * dt
			cl0 := 0.0
			if in.Plant != nil && in.Plant.NodeID == in.Nodes[nn].ID {
				cl0 = in.Plant.SourceCL2
			}
			vSum[nn] += vol
			clSum[nn] += vol * cl0
			dcSum[nn] += vol * cl0
			// 水源水年龄 0、THM 0。
		}

		// 3) 节点完全混合 + 投氯。
		curCl := make([]float64, n)
		curAge := make([]float64, n)
		curDC := make([]float64, n)
		curTHM := make([]float64, n)
		for nn := 0; nn < n; nn++ {
			if vSum[nn] > 1e-12 {
				curCl[nn] = clSum[nn] / vSum[nn]
				curAge[nn] = ageSum[nn] / vSum[nn]
				curDC[nn] = dcSum[nn] / vSum[nn]
				curTHM[nn] = thmSum[nn] / vSum[nn]
				lastCl[nn] = curCl[nn]
				lastAge[nn] = curAge[nn]
				lastDC[nn] = curDC[nn]
				lastTHM[nn] = curTHM[nn]
			} else {
				curCl[nn] = lastCl[nn]
				curAge[nn] = lastAge[nn]
				curDC[nn] = lastDC[nn]
				curTHM[nn] = lastTHM[nn]
			}
			if pi, ok := nodeDose[nn]; ok {
				d := doses[pi][h]
				curCl[nn] += d
				curDC[nn] += d
				lastCl[nn] = curCl[nn]
				lastDC[nn] = curDC[nn]
			}
			if inEval {
				a := &accs[nn][h]
				a.n++
				a.sumCl += curCl[nn]
				a.sumTHM += curTHM[nn]
				a.sumAge += curAge[nn]
				if curCl[nn] < a.minCl {
					a.minCl = curCl[nn]
				}
				if curCl[nn] > a.maxCl {
					a.maxCl = curCl[nn]
				}
				if curTHM[nn] > a.maxTHM {
					a.maxTHM = curTHM[nn]
				}
			}
		}

		// 4) 按本小时实际流向向各管段注入新水团。
		for ei, pipe := range in.Pipes {
			qSigned := fl.Q[ei][h] // m³/h，标称方向为正
			qabs := math.Abs(qSigned)
			if qabs < 1e-3 {
				continue
			}
			u, v := pipeNodeIdx(in, pipe.From), pipeNodeIdx(in, pipe.To)
			up, down := u, v
			if qSigned < 0 {
				up, down = v, u
			}
			tau := fl.TravelHours[ei][h]
			if tau > 200 {
				tau = 200
			}
			vol := qabs * dt
			s := &slug{
				vol:     vol,
				cl:      curCl[up],
				age:     curAge[up],
				dcum:    curDC[up],
				thm:     curTHM[up],
				exitAt:  t + tau,
				transit: tau,
				k:       kCache[ei][h],
				temp:    in.WaterTemp24[h],
				dest:    down,
			}
			queues[ei] = append(queues[ei], s)
		}
	}

	res := &Result{
		NodeHour:    make([][]NodeHour, n),
		DoseMassKgH: make([][]float64, p),
		TerminalIdx: termIdx,
		Substeps:    steps,
		SimHours:    total,
	}
	for nn := 0; nn < n; nn++ {
		res.NodeHour[nn] = make([]NodeHour, 24)
		for h := 0; h < 24; h++ {
			a := accs[nn][h]
			if a.n == 0 {
				res.NodeHour[nn][h] = NodeHour{}
				continue
			}
			res.NodeHour[nn][h] = NodeHour{
				ResidualAvg: a.sumCl / float64(a.n),
				ResidualMin: a.minCl,
				ResidualMax: a.maxCl,
				THMAvgUgL:   a.sumTHM / float64(a.n),
				THMMaxUgL:   a.maxTHM,
				AgeAvgH:     a.sumAge / float64(a.n),
			}
		}
	}
	for pi, dp := range in.DosePoints {
		res.DoseMassKgH[pi] = make([]float64, 24)
		ni := nodeIndex(in, dp.NodeID)
		for h := 0; h < 24; h++ {
			qOut := fl.NodeOut[ni][h] // 该节点实际流出总量 m³/h
			res.DoseMassKgH[pi][h] = doses[pi][h] * qOut / 1000.0
		}
	}
	res.Metrics = computeMetrics(in, res)
	return res
}

func computeMetrics(in *model.Input, res *Result) Metrics {
	m := Metrics{
		MinTerminalResidual: math.Inf(1),
		MaxTerminalResidual: math.Inf(-1),
	}
	floor := in.Quality.ResidualMinMgL
	taste := in.Quality.TasteMaxMgL
	thmLim := in.Quality.THMLimitUgL
	for _, tn := range res.TerminalIdx {
		for h := 0; h < 24; h++ {
			nh := res.NodeHour[tn][h]
			if nh.ResidualMin < m.MinTerminalResidual {
				m.MinTerminalResidual = nh.ResidualMin
				m.WorstLowResidual = Worst{NodeID: in.Nodes[tn].ID, NodeName: in.Nodes[tn].Name, Hour: h, Value: nh.ResidualMin}
			}
			if nh.ResidualMax > m.MaxTerminalResidual {
				m.MaxTerminalResidual = nh.ResidualMax
				m.WorstTaste = Worst{NodeID: in.Nodes[tn].ID, NodeName: in.Nodes[tn].Name, Hour: h, Value: nh.ResidualMax}
			}
			if v := floor - nh.ResidualMin; v > 0 {
				m.SafeViolation += v * v
				if v > m.BandMax {
					m.BandMax = v
				}
			}
			if v := nh.ResidualMax - taste; v > 0 {
				m.TasteViolation += v * v
				if v > m.BandMax {
					m.BandMax = v
				}
			}
		}
	}
	m.MaxTHMUGL = math.Inf(-1)
	for nn := 0; nn < len(in.Nodes); nn++ {
		for h := 0; h < 24; h++ {
			nh := res.NodeHour[nn][h]
			if nh.THMMaxUgL > m.MaxTHMUGL {
				m.MaxTHMUGL = nh.THMMaxUgL
				m.WorstTHM = Worst{NodeID: in.Nodes[nn].ID, NodeName: in.Nodes[nn].Name, Hour: h, Value: nh.THMMaxUgL}
			}
			if nh.AgeAvgH > m.MaxAgeH {
				m.MaxAgeH = nh.AgeAvgH
			}
			if v := nh.THMMaxUgL - thmLim; v > 0 {
				m.DBPViolationUG2 += v * v
			}
		}
	}
	if math.IsInf(m.MinTerminalResidual, 1) {
		m.MinTerminalResidual = 0
	}
	if math.IsInf(m.MaxTerminalResidual, -1) {
		m.MaxTerminalResidual = 0
	}
	if math.IsInf(m.MaxTHMUGL, -1) {
		m.MaxTHMUGL = 0
	}
	for pi := range in.DosePoints {
		for h := 0; h < 24; h++ {
			m.TotalDoseKgDay += res.DoseMassKgH[pi][h]
		}
	}
	return m
}

// decayK 计算管段在给定小时水温下的氯一阶衰减系数（1/h）。
func decayK(in *model.Input, pipe model.Pipe, h int) float64 {
	mat := strings.ToUpper(strings.TrimSpace(pipe.Material))
	kw := in.Decay.WallKw[mat]
	if kw <= 0 {
		kw = model.DefaultWallKw()[mat]
	}
	dM := pipe.DiameterMM / 1000.0
	k20 := in.Decay.BulkK20 + 4.0*kw/dM
	t := in.WaterTemp24[h]
	return k20 * math.Pow(in.Decay.Q10, (t-in.Decay.TRef)/10.0)
}

// dbpDelta 单个管段停留内的 THM 增量（μg/L）。
func dbpDelta(cfg model.DBPConfig, toc, dose, tau, tempC float64) float64 {
	if dose <= 0 || tau <= 0 {
		return 0
	}
	tf := math.Pow(cfg.Q10, (tempC-cfg.TRef)/10.0)
	return cfg.K *
		math.Pow(toc, cfg.TOCExp) *
		math.Pow(dose, cfg.DoseExp) *
		math.Pow(tau, cfg.TimeExp) *
		tf
}

func nodeIndex(in *model.Input, id string) int {
	for i := range in.Nodes {
		if in.Nodes[i].ID == id {
			return i
		}
	}
	return -1
}

func pipeNodeIdx(in *model.Input, id string) int {
	return nodeIndex(in, id)
}
