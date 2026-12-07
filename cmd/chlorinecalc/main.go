// Command chlorinecalc 是投氯量计算服务的命令行入口：
//
//	chlorinecalc example [-out network.json]   生成 26 节点示例输入
//	chlorinecalc calc -in network.json [-out result.json]  计算投加计划
//	chlorinecalc serve [-addr :8080]          启动 HTTP 服务（含演示页面）
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"text/tabwriter"
	"time"

	"chlorinecalc/internal/api"
	"chlorinecalc/internal/calc"
	"chlorinecalc/internal/model"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "example":
		err = runExample(os.Args[2:])
	case "calc":
		err = runCalc(os.Args[2:])
	case "serve":
		err = runServe(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `chlorinecalc — 管网投氯量计算服务 (Go)

用法:
  chlorinecalc example [-out <file>]          生成 26 节点示例输入 JSON（默认输出到 stdout）
  chlorinecalc calc -in <file> [-out <file>]  计算各投氯点 24h 投加量（-in - 表示 stdin）
  chlorinecalc serve [-addr <addr>]          启动 HTTP 服务，默认 :8080

HTTP:
  GET  /healthz           健康检查
  GET  /api/v1/example    示例输入
  POST /api/v1/calculate  提交输入 JSON，返回计算报告
  GET  /                   内置演示页面
`)
}

func runExample(args []string) error {
	fs := flag.NewFlagSet("example", flag.ContinueOnError)
	out := fs.String("out", "", "输出文件路径（默认 stdout）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	data, err := json.MarshalIndent(model.Example(), "", "  ")
	if err != nil {
		return err
	}
	if *out == "" {
		_, err = os.Stdout.Write(append(data, '\n'))
		return err
	}
	return os.WriteFile(*out, append(data, '\n'), 0o644)
}

func runCalc(args []string) error {
	fs := flag.NewFlagSet("calc", flag.ContinueOnError)
	inPath := fs.String("in", "", "输入 JSON 文件路径（必填，- 为 stdin）")
	outPath := fs.String("out", "", "结果输出文件（默认 stdout）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *inPath == "" {
		return fmt.Errorf("缺少 -in 参数")
	}
	var raw []byte
	var err error
	if *inPath == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(*inPath)
	}
	if err != nil {
		return err
	}
	var in model.Input
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("输入 JSON 解析失败: %w", err)
	}
	t0 := time.Now()
	rep, err := calc.Run(&in)
	if err != nil {
		return err
	}
	elapsed := time.Since(t0)

	out, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if *outPath != "" {
		if err := os.WriteFile(*outPath, append(out, '\n'), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "结果已写入 %s（耗时 %s）\n", *outPath, elapsed.Round(time.Millisecond))
	} else {
		fmt.Println(string(out))
	}
	printSummary(rep, elapsed)
	return nil
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", ":8080", "监听地址")
	if err := fs.Parse(args); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "chlorinecalc 服务启动: http://localhost%s （演示页面 /，API /api/v1/calculate）\n", *addr)
	return http.ListenAndServe(*addr, api.New().Handler())
}

func printSummary(r *calc.Report, elapsed time.Duration) {
	w := tabwriter.NewWriter(os.Stderr, 0, 2, 2, ' ', 0)
	fmt.Fprintf(w, "\n===== 投氯计算结果：%s =====\n", r.Name)
	fmt.Fprintf(w, "状态\t%s\t模式\t%s\t耗时\t%s\n", r.Status, r.Mode, elapsed.Round(time.Millisecond))
	fmt.Fprintf(w, "节点/管段/投加点/末梢\t%d / %d / %d / %d\n",
		r.Summary.NodeCount, r.Summary.PipeCount, r.Summary.DosePointCount, r.Summary.TerminalCount)
	fmt.Fprintf(w, "全天投氯总量\t%.2f kg/day\n", r.Summary.TotalDoseKgDay)
	fmt.Fprintf(w, "末梢最低余氯\t%.3f mg/L（%s %02d:00，下限 %.2f）\n",
		r.Summary.MinTerminalResidual, r.Summary.MinResidualNode, r.Summary.MinResidualHour,
		mustLimit(r, "residual_floor"))
	worstTasteNode, worstTasteHour := "", 0
	worstTaste := -1.0
	for _, t := range r.Terminals {
		if t.MaxResidual > worstTaste {
			worstTaste = t.MaxResidual
			worstTasteNode = t.NodeID
			worstTasteHour = t.MaxAtHour
		}
	}
	fmt.Fprintf(w, "末梢最高余氯\t%.3f mg/L（%s %02d:00，味觉上限 %.2f）\n",
		r.Summary.MaxTerminalResidual, worstTasteNode, worstTasteHour, mustLimit(r, "taste_ceiling"))
	fmt.Fprintf(w, "THM 峰值\t%.1f μg/L（%s %02d:00，限值 %.0f）\n",
		r.Summary.MaxTHMUGL, r.Summary.MaxTHMNode, r.Summary.MaxTHMHour, mustLimit(r, "thm_limit"))
	fmt.Fprintf(w, "最大水龄\t%.1f h\n", r.Summary.MaxAgeH)
	fmt.Fprintln(w, "\n各投加点全天投加量 (mg/L, 00..23时):")
	for _, p := range r.Plans {
		fmt.Fprintf(w, "  %-12s %-10s 合计 %6.2f kg/day\n", p.ID, p.Name, p.TotalKgDay)
		fmt.Fprintf(w, "    %v\n", p.DoseMgL)
	}
	if len(r.Conflicts) > 0 {
		fmt.Fprintln(w, "\n[冲突/告警]")
		for _, c := range r.Conflicts {
			fmt.Fprintf(w, "  - [%s] %s\n", c.Severity, c.Message)
		}
	}
	if len(r.Warnings) > 0 {
		fmt.Fprintln(w, "\n[输入/水力告警]")
		for _, msg := range r.Warnings {
			fmt.Fprintf(w, "  - %s\n", msg)
		}
	}
	_ = w.Flush()
	fmt.Fprintf(os.Stderr, "\n策略: %s — %s\n", r.Policy.Title, r.Policy.Tradeoff)
}

func mustLimit(r *calc.Report, key string) float64 {
	for _, c := range r.Constraints {
		if c.Key == key {
			return c.Limit
		}
	}
	return 0
}
