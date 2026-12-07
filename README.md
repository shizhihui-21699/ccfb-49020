# chlorinecalc — 管网投氯量计算服务（Go）

自来水厂运行班凭经验定加氯量，常常出现**管网末梢余氯不足**（微生物风险）或**氯味过重**（口感投诉）；
而水从水厂流到末梢要走数小时，氯一路上随**水温和管材**衰减，夜间用水少、水龄变长更难控制，
加得多又会推高**消毒副产物（THM）**。本服务把这件事做成一个可调用的计算服务：

> 输入管网拓扑（20–30 节点）、各泵站流量与水温、若干补氯点位置与水质限值，
> 服务输出**每个投氯点逐小时（24h）的投加浓度（mg/L）与质量流量（kg/h）**，
> 并给出全管网逐小时余氯 / THM / 水龄预测、约束满足情况与冲突告警。

纯 Go 标准库实现，**零第三方依赖**，单二进制，内置可视化控制台。

---

## 1. 取舍策略（副产物 vs 余氯，保哪头？）

本服务明确采用 **`residual_safety_first`（余氯安全优先）** 策略，并把它写进每次响应的 `policy` 字段：

1. **末梢游离余氯带是硬约束**：逐小时满足 `residual_min_mg_l ≤ C末梢 ≤ taste_max_mg_l`
   （示例运营下限 0.20 mg/L，高于 GB 5749 末梢游离氯 ≥0.05 mg/L 的国标底线；防味上限 0.60 mg/L）。
   优化时还在硬约束内侧设 0.03 / 0.08 mg/L 的**运营裕度目标带**，避免解贴边界、对模型误差敏感。
2. 在余氯带可行的前提下，最小化 **THM 越限惩罚 + 全天投氯量 + 逐小时调节平滑**。
3. 若把余氯压到下限附近 THM 仍超标，服务**不会**牺牲余氯，而是输出满足余氯安全的方案，
   并返回 `dbp_vs_residual` 冲突告警（含最不利节点/时刻/数值与工艺建议）。
   若连余氯带本身都无法满足，则返回 `residual_infeasible`（critical）并给出布局/调度建议。

`examples/network_conflict.json` 就是一个可复现的冲突情景（高 TOC 夏季水源 + 30 μg/L 严控 THM 目标），
其结果 `examples/result_conflict.json` 中 `status="conflict"`，末梢余氯全部达标而 THM 峰值 48.3 > 30。

---

## 2. 快速开始

```bash
# 运行全部测试
go test ./...

# 生成 26 节点示例输入
go run ./cmd/chlorinecalc example -out examples/network.json

# 命令行计算（结果写文件，中文摘要打印到 stderr）
go run ./cmd/chlorinecalc calc -in examples/network.json -out result.json

# 启动 HTTP 服务（含网页控制台）
go run ./cmd/chlorinecalc serve -addr :8080
# 浏览器打开 http://localhost:8080/
```

或用 Makefile：`make test` / `make build` / `make example` / `make run` / `make demo`。

构建产物 `bin/chlorinecalc` 为单文件二进制，`go build -o chlorinecalc ./cmd/chlorinecalc`。

### Docker

```bash
docker build -t chlorinecalc .
docker run --rm -p 8080:8080 chlorinecalc
# http://localhost:8080/
```

---

## 3. HTTP API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/healthz` | 健康检查 |
| GET | `/api/v1/example?variant=standard\|stress\|conflict` | 内置示例输入（三种情景） |
| POST | `/api/v1/calculate` | 提交输入 JSON，返回完整计算报告（优化模式） |
| GET | `/` | 内置可视化控制台（单文件、原生 JS、无外部 CDN） |

`POST /api/v1/calculate` 请求体即第 4 节的输入结构。若请求中带 `doses` 字段
（`{投氯点ID: [24h浓度]}`），则跳过优化，直接评估给定方案（仿真模式，`status="simulated"`）。

```bash
# 计算标准示例（优化约 6–7 秒，120 个决策变量、约 4000 次确定性仿真）
curl -s -X POST http://localhost:8080/api/v1/calculate \
  -H 'Content-Type: application/json' \
  --data @examples/network.json | jq '.summary, .dosing_plan'

# 只看示例输入
curl -s http://localhost:8080/api/v1/example | jq '.nodes | length'
```

响应要点：

- `status`：`ok` / `conflict`（余氯达标但 THM 冲突）/ `infeasible`（余氯带不可行）/ `simulated`
- `dosing_plan[]`：每个投氯点的 `dose_mg_l_24h`、`mass_kg_h_24h`、`total_kg_day`
- `node_series{nodeId:[24]}`：每节点每小时 `residual_min/avg/max_mg_l`、`thm_max_ug_l`、`age_avg_h`
- `terminals[]`：末梢考核明细与双向裕度；`constraints[]`：四项约束状态
- `hydraulics.pipes[]`：每管 24h 有符号流量、平均停留时间、反向流小时数
- `network`：节点坐标/类型与管段几何（供地图渲染）；`conflicts[]`：冲突与建议；`optimizer`：搜索统计

---

## 4. 输入 JSON 结构

完整字段见 `internal/model/model.go` 与 `examples/network.json`。核心字段：

```jsonc
{
  "name": "示例城镇管网（26节点）",
  "warmup_hours": 48,            // 周期稳态预热时长
  "substep_hours": 0.25,         // 水质传输子步（15 分钟）
  "water_temp_24h": [23.0, ...], // 24h 水温 °C（下标=小时）
  "demand_pattern_24h": [...],   // 用水时变化系数（与 base_demand 相乘）
  "toc_mg_l": 2.6,               // 总有机碳，THM 模型用
  "plant": { "node_id": "N01", "flow_24h": [967, ...] },      // 水厂出厂流量曲线
  "nodes": [
    { "id": "N05", "name": "南城末梢", "type": "terminal",
      "base_demand_m3h": 40, "terminal": true, "x": 800, "y": 1450 }
  ],
  "pipes": [
    { "id": "P04", "from": "N04", "to": "N05", "length_m": 300,
      "diameter_mm": 250, "material": "CI" }   // PVC/PE/DI/CI/STEEL/CONCRETE...
  ],
  "pump_stations": [
    // 给 pipe_id：该管段流量被泵站曲线固定（加压泵/二级泵房出水管）
    { "id": "PS-SE", "node_id": "N06", "pipe_id": "P06", "flow_24h": [122.5, ...] },
    // 不给 pipe_id：作为节点边界入流（取水泵站/水源泵站）
  ],
  "dose_points": [
    { "id": "DP-PLANT", "node_id": "N01", "kind": "plant", "max_mg_l": 3.0 },
    { "id": "DP-SE", "node_id": "N06", "kind": "booster", "max_mg_l": 2.0 }
  ],
  "quality": {
    "residual_min_mg_l": 0.20,   // 优化强制的末梢余氯下限（运营目标）
    "regulatory_min_mg_l": 0.05, // 国标口径，仅报告
    "taste_max_mg_l": 0.60,      // 防味上限
    "thm_limit_ug_l": 80        // THM 控制限值（μg/L）
  },
  "decay": { "bulk_k20_1h": 0.06, "q10_decay": 1.8, "t_ref_c": 20,
             "wall_kw_m_h": { "CI": 0.010, "PVC": 0.001, ... } },
  "dbp": { "k": 3.4, "toc_exp": 1.1, "dose_exp": 1.0, "time_exp": 0.45, "q10": 1.7 },
  "optimize": { "fast": false, "max_evals": 8000,
                "floor_margin_mg_l": 0.03, "taste_margin_mg_l": 0.08 }
  // "doses": { "DP-SE": [0.1,...] }  // 提供则进入仿真评估模式
}
```

调度数组长度可为 `24`（逐小时）、`1`（常数）或省略（用默认常数）。
校验会检查节点/管段/投加点引用完整性、连通性、同节点多点冲突、水源-用水粗平衡并给出告警。

---

## 5. 模型与算法

### 5.1 水力（`internal/hydraulics`）

- 节点用水 = `base_demand × demand_pattern_24h[h]`（或显式 `demand_24h`）。
- 水厂流量与“固定管段型”泵站流量为已知边界；固定泵管不参与水头方程（泵可提供任意扬程），只作为已知流量项进入节点平衡。
- 自由管段采用 Hazen–Williams 水头损失 `hL = r·sign(q)·|q|^1.852`（SI 形式，`r = 10.67·L/(C^1.852·D^4.8704)`，C 按管材取 100–150）。
- 用导数线性化 `R = dhL/dq` 构造加权 Laplacian，接地参考节点（水厂 HGL=0）后**稠密高斯消元**解节点水头，
  反复更新电阻（线性理论迭代 + 松弛），收敛到非线性解。26 节点网络单小时求解约 0.2 ms，24h 约 5 ms。
- 输出每管每小时有向流量（环网联络管可能反向，水质传输按**实际流向**进行）与停留时间 `τ = V/Q`。

### 5.2 水质传输（`internal/wq`）

- 时间离散：每小时切为 `1/substep_hours` 个子步（默认 0.25 h = 15 min；一次完整 72h 仿真约 3 ms）。
- **拉格朗日水团（slug）队列**：每条管维护水团 FIFO，水团带绝对退出时刻；到期按入管浓度做一阶衰减
  `C_out = C_in·exp(-k·τ)`，节点处按体积加权完全混合，投氯点在混合后以 mg/L 浓度增量加入。
- 先跑 48h 预热（24h 投加曲线周期重复）达到周期稳态，再统计 24h 考核窗口；逐小时记录
  余氯 min/avg/max、THM max/avg、平均水龄。
- **氯衰减**（温度 + 管材 + 管径）：

  ```
  k(T) = [ k_bulk(20°C) + 4·K_w(material)/D(m) ] · Q10^((T-20)/10)
  ```

  `K_w` 为管材管壁耗氯速度表（新 PVC/PE ≈ 0.001 m/h，普通铸铁 ≈ 0.010，老旧结垢铸铁 ≈ 0.016），
  管壁项 `4K_w/D` 来自圆柱 `A/V = 4/D`。

- **THM 生成代理模型**：每个水团沿每个管段增量累积（分段求和，使“越早投加、接触越久”贡献越多）：

  ```
  ΔTHM[μg/L] = K · TOC^a · D_cum^p · τ^q · Q10_db^((T-Tref)/10)
  ```

  `D_cum` 为该水团累计接触投加量。这是规划级经验代理，系数应使用现场 THM/余氯数据标定
  （输入 JSON 的 `dbp` / `decay` 字段可覆盖全部默认参数）。

### 5.3 优化（`internal/optim`）

- 决策变量：5 个投氯点 × 24 小时 = 120 个 `[min,max]` 有界变量。
- 分层加权罚函数（浓度越界统一到 `(mg/L)^2` 量纲并分级权重）：
  硬下限 `1e8` ≫ 硬味觉上限 `3e7` ≫ 运营目标下限 `1e7` ≫ 目标味觉上限 `3e6` ≫
  THM 越限 `1e6` ≫ 投药成本 `0.5/(kg/d)` ≫ 平滑 `0.05·ΣΔd²`。
- 算法：确定性**坐标下降 + 逐坐标多步长候选线搜索**（当前值两侧 `{0.5,0.22,0.09,0.035}` 与上下界端点选最优），
  3 轮扫描后用 `{0.02,0.006}` 细步长打磨；搜索与最终复核使用同一 0.25h 子步（`fast:true` 时搜索用 0.5h）。
  示例场景约 4000 次仿真、6–7 秒。
- 结束后用原始精度复核并 `diagnose` 出 `ok / conflict / infeasible` 与中文冲突报告。

---

## 6. 内置示例与实测结果

`examples/` 目录提供三个输入/结果对（均由本服务生成）：

| 情景 | 输入 | 结果 | 说明 |
|---|---|---|---|
| 标准（26 节点） | `network.json` | `result_example.json` | 余氯 0.230–0.481 mg/L 全部在带内，THM 峰 31.5 < 80，总投氯 7.75 kg/d，`ok` |
| 夏季高压 | `network_stress.json` | `result_stress.json` | 水温 +4°C、TOC 3.2、THM 限值 60；优化后 THM 峰 52.7，`ok` 但贴近边界 |
| 冲突压力 | `network_conflict.json` | `result_conflict.json` | TOC 3.4、THM 限值 30；余氯达标（最低 0.209）而 THM 峰 48.3，`conflict` + 保余氯策略建议 |

标准示例的优化行为符合工程直觉：水厂曲线夜间提量（凌晨 ~0.38 mg/L）以应对低流量长水龄；
中环补氯点在晚高峰前补投（h19 ≈ 0.32 mg/L）保护东环长回路；北环补氯点夜间小剂量保护北侧老旧铸铁支管；
南/西南老铸铁末梢（N05/N24/N25）因附近无补氯点，主要由水厂剂量兜底。

---

## 7. 测试与工程结构

```bash
go test ./...          # 水力守恒/高斯消元、衰减单调性、温度剂量效应、优化器边界与冲突诊断、HTTP 端到端
go vet ./...
```

```
cmd/chlorinecalc/main.go        # CLI: example / calc / serve
internal/model/                 # 输入输出模型、默认参数、校验、26 节点示例与情景变体、7 节点测试网
internal/hydraulics/            # Hazen-Williams 线性化迭代 + 高斯消元流量分配
internal/wq/                    # 水团传输、衰减、水龄、THM 代理、指标
internal/optim/                 # 分层罚函数坐标搜索与冲突诊断
internal/calc/                  # 编排层：校验→水力→优化/评估→报告 DTO
internal/api/                   # HTTP 路由 + 内嵌可视化页面 (static/index.html)
examples/                       # 三个情景的输入与计算结果 JSON
```

## 8. 适用边界与后续可增强

- 本服务是**规划/调度辅助**模型：水力为稳态小时级分配（非 EPANET 过渡/压力驱动），
  水质为拉格朗日一阶动力学 + THM 经验代理；上线前应用 SCADA 余氯/流量/水温与实验室 THM 数据标定 `decay`/`dbp` 参数。
- 可增强：EPANET 兼容 `.inp` 导入与压力驱动水力、泵站能耗/电价目标、补氯点选址优化、
  氯胺/二次消毒、蒙特卡洛参数不确定性、与 SCADA/调度系统的定时批处理对接。
