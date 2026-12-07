// Package hydraulics 按小时求解管网流量分配。
//
// 模型口径（规划级水力，非 EPANET 级）：
//   - 水厂出厂流量与“固定管段型”泵站流量是已知边界；
//   - 节点用水 = base_demand * 时变化系数（或显式 24h 曲线）；
//   - 自由管段采用 Hazen-Williams 水头损失 hL = r·sign(q)·|q|^1.852，
//     用导数线性化 R=d hL/dq 构造加权 Laplacian，解节点水头线性方程组，
//     反复更新 R（线性理论迭代），收敛到非线性解；
//   - 固定泵管不参与水头方程（泵站可提供任意扬程），只作为已知流量项进入节点平衡；
//   - 参考节点（水厂）水头取 0 为基准（仅水头差有意义）。
//
// 输出每管每小时的有向流量（沿输入 from->to 为正）、节点进出流量与管内停留时间。
package hydraulics

import (
	"fmt"
	"math"

	"chlorinecalc/internal/model"
)

// Network 是规整后的网络索引。
type Network struct {
	NodeIndex map[string]int
	PipeIndex map[string]int
	From      []int
	To        []int
	LengthM   []float64
	DiamM     []float64
	VolumeM3  []float64
	RHW       []float64 // Hazen-Williams 系数 r：hL = r·sign(q)·|q|^n（q 为 m³/s）
	Fixed     []bool
	FixedQ    [][]float64 // [pipe][24]，m³/h，沿标称 from->to 为正
	Injection [][]float64 // [node][24] 边界入流 m³/h（水厂/入流型泵站）
	Demand    [][]float64 // [node][24] 节点用水 m³/h
}

// Flows 是 24 小时水力结果。
type Flows struct {
	Q            [][]float64 // [pipe][24] 有向流量 m³/h（标称方向为正，负=反向）
	NodeOut      [][]float64 // [node][24] 实际流出总量 m³/h
	NodeIn       [][]float64 // [node][24] 实际流入总量 m³/h
	TravelHours  [][]float64 // [pipe][24] 管内停留时间 = 管容积 / |Q|
	HeadM        [][]float64 // [node][24] 节点 HGL（水厂基准 0）
	Injection    [][]float64 // [node][24] 边界入流 m³/h（水厂/入流型泵站）
	BalanceErr   []float64   // 每小时全网络最大节点平衡残差 m³/h
	ReversePipes []string    // 求解中出现反向流的管段
	MaxIter      int
}

const hwN = 1.852

// Build 从输入构建索引网络并展开 24h 需求/入流/固定流量。
func Build(in *model.Input) (*Network, error) {
	n := len(in.Nodes)
	e := len(in.Pipes)
	net := &Network{
		NodeIndex: make(map[string]int, n),
		PipeIndex: make(map[string]int, e),
		From:      make([]int, e),
		To:        make([]int, e),
		LengthM:   make([]float64, e),
		DiamM:     make([]float64, e),
		VolumeM3:  make([]float64, e),
		RHW:       make([]float64, e),
		Fixed:     make([]bool, e),
		FixedQ:    make([][]float64, e),
		Injection: make([][]float64, n),
		Demand:    make([][]float64, n),
	}
	for i, nd := range in.Nodes {
		net.NodeIndex[nd.ID] = i
		net.Injection[i] = make([]float64, 24)
		net.Demand[i] = make([]float64, 24)
		for h := 0; h < 24; h++ {
			if len(nd.Demand24) == 24 {
				net.Demand[i][h] = nd.Demand24[h]
			} else {
				net.Demand[i][h] = nd.BaseDemand * in.DemandPattern24[h]
			}
		}
	}
	for i, p := range in.Pipes {
		net.PipeIndex[p.ID] = i
		u := net.NodeIndex[p.From]
		v := net.NodeIndex[p.To]
		net.From[i] = u
		net.To[i] = v
		net.LengthM[i] = p.LengthM
		dm := p.DiameterMM / 1000.0
		net.DiamM[i] = dm
		net.VolumeM3[i] = math.Pi * (dm / 2) * (dm / 2) * p.LengthM
		c := p.CHW
		if c <= 0 {
			c = model.DefaultCHW(p.Material)
		}
		// SI 形式 Hazen-Williams：hL = 10.67 L Q^1.852 / (C^1.852 D^4.8704)
		net.RHW[i] = 10.67 * p.LengthM / (math.Pow(c, hwN) * math.Pow(dm, 4.8704))
		net.FixedQ[i] = make([]float64, 24)
	}
	// 水厂边界入流。
	if in.Plant != nil {
		pi, ok := net.NodeIndex[in.Plant.NodeID]
		if !ok {
			return nil, fmt.Errorf("水厂节点 %s 不存在", in.Plant.NodeID)
		}
		for h := 0; h < 24; h++ {
			net.Injection[pi][h] += in.Plant.Flow24[h]
		}
	}
	// 泵站：固定管段或边界入流。
	for _, ps := range in.PumpStations {
		ni, ok := net.NodeIndex[ps.NodeID]
		if !ok {
			return nil, fmt.Errorf("泵站 %s 节点不存在", ps.ID)
		}
		if ps.PipeID == "" {
			for h := 0; h < 24; h++ {
				net.Injection[ni][h] += ps.Flow24[h]
			}
			continue
		}
		ei, ok := net.PipeIndex[ps.PipeID]
		if !ok {
			return nil, fmt.Errorf("泵站 %s 固定管段 %s 不存在", ps.ID, ps.PipeID)
		}
		if ps.NodeID != in.Pipes[ei].From && ps.NodeID != in.Pipes[ei].To {
			return nil, fmt.Errorf("泵站 %s 所在节点 %s 不是管段 %s 端点", ps.ID, ps.NodeID, ps.PipeID)
		}
		net.Fixed[ei] = true
		// 泵在标称 from 端：流量沿标称方向为正；在 to 端则反向。
		sign := 1.0
		if ps.NodeID == in.Pipes[ei].To {
			sign = -1
		}
		for h := 0; h < 24; h++ {
			net.FixedQ[ei][h] = sign * ps.Flow24[h]
		}
	}
	return net, nil
}

// Solve 求解 24 小时流量。
func Solve(in *model.Input) (*Flows, *Network, []string, error) {
	net, err := Build(in)
	if err != nil {
		return nil, nil, nil, err
	}
	n := len(in.Nodes)
	e := len(in.Pipes)
	fl := &Flows{
		Q:           make([][]float64, e),
		NodeOut:     make([][]float64, n),
		NodeIn:      make([][]float64, n),
		TravelHours: make([][]float64, e),
		HeadM:       make([][]float64, n),
		BalanceErr:  make([]float64, 24),
	}
	for i := range fl.Q {
		fl.Q[i] = make([]float64, 24)
		fl.TravelHours[i] = make([]float64, 24)
	}
	for i := range fl.NodeOut {
		fl.NodeOut[i] = make([]float64, 24)
		fl.NodeIn[i] = make([]float64, 24)
		fl.HeadM[i] = make([]float64, 24)
	}
	fl.Injection = net.Injection
	ref := 0
	if in.Plant != nil {
		ref = net.NodeIndex[in.Plant.NodeID]
	}
	warnings := []string{}
	reverseSeen := map[string]bool{}

	for h := 0; h < 24; h++ {
		qHour, headHour, err := solveHour(net, h, ref)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("第 %d 小时水力求解失败: %w", h, err)
		}
		for i := 0; i < e; i++ {
			fl.Q[i][h] = qHour[i] * 3600 // m³/s -> m³/h
			qabs := math.Abs(fl.Q[i][h]) // m³/h
			if qabs > 1e-6 {
				fl.TravelHours[i][h] = net.VolumeM3[i] / qabs // 管容积(m³)/流量(m³/h)=h
			} else {
				fl.TravelHours[i][h] = 1e6
			}
			if !net.Fixed[i] && fl.Q[i][h] < -0.5 {
				reverseSeen[in.Pipes[i].ID] = true
			}
		}
		for nn := 0; nn < n; nn++ {
			fl.HeadM[nn][h] = headHour[nn]
		}
		// 节点进出流量与平衡残差（m³/h）。
		residual := nodeBalances(net, qHour, h)
		maxRes := 0.0
		for nn := 0; nn < n; nn++ {
			maxRes = math.Max(maxRes, math.Abs(residual[nn])*3600)
			qout, qin := 0.0, 0.0
			for ei := 0; ei < e; ei++ {
				q := qHour[ei]
				if net.Fixed[ei] {
					q = net.FixedQ[ei][h] / 3600
				}
				if q >= 0 {
					if net.From[ei] == nn {
						qout += q * 3600
					}
					if net.To[ei] == nn {
						qin += q * 3600
					}
				} else {
					if net.To[ei] == nn {
						qout += -q * 3600
					}
					if net.From[ei] == nn {
						qin += -q * 3600
					}
				}
			}
			fl.NodeOut[nn][h] = qout
			fl.NodeIn[nn][h] = qin
		}
		fl.BalanceErr[h] = maxRes
	}
	for id := range reverseSeen {
		fl.ReversePipes = append(fl.ReversePipes, id)
	}
	if len(fl.ReversePipes) > 0 {
		warnings = append(warnings, fmt.Sprintf("以下管段在部分小时出现与标称方向相反的流: %v（水质传输已按实际流向计算）", fl.ReversePipes))
	}
	worst := 0.0
	for _, v := range fl.BalanceErr {
		worst = math.Max(worst, v)
	}
	if worst > 1.0 {
		warnings = append(warnings, fmt.Sprintf("水力节点平衡最大残差 %.2f m³/h，输入的水源/用水曲线可能不闭合", worst))
	}
	return fl, net, warnings, nil
}

// solveHour 求解单个小时的自由管流量（m³/s，沿标称方向）与节点水头（m，ref=0）。
func solveHour(net *Network, h, ref int) ([]float64, []float64, error) {
	n := len(net.NodeIndex)
	e := len(net.From)
	free := make([]int, 0, e)
	for i := 0; i < e; i++ {
		if !net.Fixed[i] {
			free = append(free, i)
		}
	}
	// 右端项 b_n = S_n - D_n - 固定管净流出（m³/s）。
	b := make([]float64, n)
	for nn := 0; nn < n; nn++ {
		b[nn] = net.Injection[nn][h]/3600 - net.Demand[nn][h]/3600
	}
	for ei := 0; ei < e; ei++ {
		if !net.Fixed[ei] {
			continue
		}
		qf := net.FixedQ[ei][h] / 3600
		b[net.From[ei]] -= qf
		b[net.To[ei]] += qf // 固定管在 to 节点是流入，净流出为 -qf
	}

	// 初始流量：按 0.5 m/s 设计流速给初值（仅用于线性化电阻）。
	q := make([]float64, e)
	for _, ei := range free {
		a := math.Pi * net.DiamM[ei] * net.DiamM[ei] / 4
		q[ei] = 0.5 * a
	}
	head := make([]float64, n)
	var qNew []float64
	for iter := 0; iter < 15; iter++ {
		// 构造加权 Laplacian（电导 g = 1/Rlin，Rlin = dhL/dq）。
		A := make([][]float64, n)
		for i := range A {
			A[i] = make([]float64, n)
		}
		for _, ei := range free {
			quse := math.Max(math.Abs(q[ei]), 1e-4) // 地板，避免 q=0 处导数奇异
			rLin := hwN * net.RHW[ei] * math.Pow(quse, hwN-1)
			g := 1 / rLin
			u, v := net.From[ei], net.To[ei]
			A[u][u] += g
			A[v][v] += g
			A[u][v] -= g
			A[v][u] -= g
		}
		// 接地参考节点：删去 ref 行/列（H_ref=0）。
		idx := make([]int, 0, n-1)
		for nn := 0; nn < n; nn++ {
			if nn != ref {
				idx = append(idx, nn)
			}
		}
		m := len(idx)
		As := make([][]float64, m)
		bs := make([]float64, m)
		for i, ni := range idx {
			As[i] = make([]float64, m)
			bs[i] = b[ni]
			for j, nj := range idx {
				As[i][j] = A[ni][nj]
			}
		}
		Hs, err := gaussianSolve(As, bs)
		if err != nil {
			return nil, nil, fmt.Errorf("线性方程组求解失败(iter=%d): %w", iter, err)
		}
		for i, ni := range idx {
			head[ni] = Hs[i]
		}
		head[ref] = 0
		qNew = make([]float64, e)
		for _, ei := range free {
			g := 1 / (hwN * net.RHW[ei] * math.Pow(math.Max(math.Abs(q[ei]), 1e-4), hwN-1))
			qNew[ei] = g * (head[net.From[ei]] - head[net.To[ei]])
		}
		// 松弛更新，抑制幂律线性化的小幅振荡。
		change := 0.0
		for _, ei := range free {
			d := math.Abs(qNew[ei] - q[ei])
			change = math.Max(change, d)
			q[ei] = 0.5*q[ei] + 0.5*qNew[ei]
		}
		if change < 1e-7 { // m³/s ≈ 0.00036 m³/h
			break
		}
	}
	// 用最后一次水头对应的流量作为结果（与最终电阻一致）。
	qFinal := make([]float64, e)
	for _, ei := range free {
		qFinal[ei] = qNew[ei]
	}
	for ei := 0; ei < e; ei++ {
		if net.Fixed[ei] {
			qFinal[ei] = net.FixedQ[ei][h] / 3600
		}
	}
	return qFinal, head, nil
}

// nodeBalances 返回每个节点的平衡残差（m³/s）：自由+固定净流出 - (S-D)。
func nodeBalances(net *Network, q []float64, h int) []float64 {
	n := len(net.NodeIndex)
	res := make([]float64, n)
	for nn := 0; nn < n; nn++ {
		res[nn] = -(net.Injection[nn][h] - net.Demand[nn][h]) / 3600
	}
	for ei := 0; ei < len(net.From); ei++ {
		qv := q[ei]
		res[net.From[ei]] += qv
		res[net.To[ei]] -= qv
	}
	return res
}

// gaussianSolve 解稠密线性方程组 A x = b（部分主元高斯消元）。
func gaussianSolve(A [][]float64, b []float64) ([]float64, error) {
	m := len(b)
	M := make([][]float64, m)
	for i := 0; i < m; i++ {
		M[i] = make([]float64, m+1)
		copy(M[i][:m], A[i])
		M[i][m] = b[i]
	}
	for col := 0; col < m; col++ {
		piv := col
		best := math.Abs(M[col][col])
		for r := col + 1; r < m; r++ {
			if v := math.Abs(M[r][col]); v > best {
				best = v
				piv = r
			}
		}
		if best < 1e-14 {
			return nil, fmt.Errorf("矩阵奇异（列 %d）", col)
		}
		if piv != col {
			M[col], M[piv] = M[piv], M[col]
		}
		pv := M[col][col]
		for r := col + 1; r < m; r++ {
			factor := M[r][col] / pv
			if factor == 0 {
				continue
			}
			for c := col; c <= m; c++ {
				M[r][c] -= factor * M[col][c]
			}
		}
	}
	x := make([]float64, m)
	for i := m - 1; i >= 0; i-- {
		sum := M[i][m]
		for j := i + 1; j < m; j++ {
			sum -= M[i][j] * x[j]
		}
		x[i] = sum / M[i][i]
	}
	return x, nil
}
