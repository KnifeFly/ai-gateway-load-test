// Package report 实现压测结果的统计分析和报告输出。
// 支持终端彩色报告、CSV 导出和 Markdown 文件输出。
//
// 统计指标:
// - 基础: 成功率、QPS、总耗时
// - 端到端延迟: Min / Avg / P50 / P90 / P95 / P99 / Max
// - 首 Token 延迟 (TTFT): Min / Avg / P50 / P90 / P95 / P99 / Max (仅 chat stream)
// - Token 吞吐率: tokens/s 统计
// - 请求/响应体大小: 平均值统计
package report

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ai-benchtest/internal/runner"

	"github.com/fatih/color"
	"github.com/montanaflynn/stats"
)

// PercentileStats 百分位延迟统计
type PercentileStats struct {
	Min time.Duration
	Max time.Duration
	Avg time.Duration
	P50 time.Duration
	P90 time.Duration
	P95 time.Duration
	P99 time.Duration
}

// Stats 单个场景的统计数据
type Stats struct {
	Name         string
	TotalReqs    int
	SuccessCount int
	FailCount    int
	SuccessRate  float64
	TotalTime    time.Duration

	// 端到端延迟统计 (仅成功请求)
	Latency PercentileStats

	// 首 Token 延迟统计 (仅 chat stream 模式, TTFT > 0 的请求)
	HasTTFT bool
	TTFT    PercentileStats

	// 吞吐量
	QPS float64

	// Token 吞吐率统计 (tokens/s，仅 chat 场景)
	HasTokenStats   bool
	AvgTokensPerSec float64
	P50TokensPerSec float64
	P90TokensPerSec float64
	TotalTokens     int
	TotalPromptTok  int
	TotalCompTok    int

	// 请求/响应体大小 (字节)
	AvgRequestSize  float64
	AvgResponseSize float64
	TotalReqBytes   int64
	TotalRespBytes  int64

	// 错误分布
	ErrorCounts map[string]int
	// 错误原始样本 (去重后最多保留 10 条，用于排查)
	ErrorSamples []string
}

// Generate 生成并打印所有场景的压测报告
func Generate(scenarios []*runner.ScenarioResult, outputDir string, exportCSV bool) {
	fmt.Println()
	color.New(color.FgHiWhite, color.Bold).Println("╔═══════════════════════════════════════════════════════════════════╗")
	color.New(color.FgHiYellow, color.Bold).Println("║                    📊 压测报告 (Benchmark Report)                 ║")
	color.New(color.FgHiWhite, color.Bold).Println("╚═══════════════════════════════════════════════════════════════════╝")
	fmt.Println()

	var allStats []*Stats

	for _, scenario := range scenarios {
		s := calcStats(scenario)
		allStats = append(allStats, s)
		printScenarioStats(s)
	}

	// 汇总
	printSummary(allStats)

	// 输出到文件
	if outputDir != "" {
		if err := os.MkdirAll(outputDir, 0o755); err != nil {
			color.Red("创建输出目录失败: %v", err)
			return
		}

		timestamp := time.Now().Format("20060102_150405")

		// Markdown 报告
		mdPath := filepath.Join(outputDir, fmt.Sprintf("report_%s.md", timestamp))
		if err := writeMarkdownReport(mdPath, allStats, scenarios); err != nil {
			color.Red("写入 Markdown 报告失败: %v", err)
		} else {
			color.Green("  📄 Markdown 报告已保存: %s", mdPath)
		}

		// CSV 导出
		if exportCSV {
			for _, scenario := range scenarios {
				csvPath := filepath.Join(outputDir, fmt.Sprintf("%s_%s.csv", scenario.Name, timestamp))
				if err := writeCSV(csvPath, scenario); err != nil {
					color.Red("写入 CSV 失败: %v", err)
				} else {
					color.Green("  📊 CSV 详细结果已保存: %s", csvPath)
				}
			}
		}
	}
}

// ============================================================
// 统计计算
// ============================================================

// calcPercentileStats 从毫秒级 float64 切片计算百分位
func calcPercentileStats(durations []float64) PercentileStats {
	if len(durations) == 0 {
		return PercentileStats{}
	}
	sort.Float64s(durations)
	minVal, _ := stats.Min(durations)
	maxVal, _ := stats.Max(durations)
	avgVal, _ := stats.Mean(durations)
	p50, _ := stats.Percentile(durations, 50)
	p90, _ := stats.Percentile(durations, 90)
	p95, _ := stats.Percentile(durations, 95)
	p99, _ := stats.Percentile(durations, 99)

	return PercentileStats{
		Min: time.Duration(minVal) * time.Millisecond,
		Max: time.Duration(maxVal) * time.Millisecond,
		Avg: time.Duration(avgVal) * time.Millisecond,
		P50: time.Duration(p50) * time.Millisecond,
		P90: time.Duration(p90) * time.Millisecond,
		P95: time.Duration(p95) * time.Millisecond,
		P99: time.Duration(p99) * time.Millisecond,
	}
}

// calcStats 计算单个场景的统计数据
func calcStats(scenario *runner.ScenarioResult) *Stats {
	s := &Stats{
		Name:        scenario.Name,
		TotalReqs:   len(scenario.Results),
		TotalTime:   scenario.EndTime.Sub(scenario.StartTime),
		ErrorCounts: make(map[string]int),
	}

	var (
		successDurations []float64
		ttftDurations    []float64
		tpsValues        []float64
		errorSeen        = make(map[string]bool) // 用于错误样本去重
	)

	for _, r := range scenario.Results {
		if r == nil {
			s.FailCount++
			continue
		}

		// 累计请求/响应大小
		s.TotalReqBytes += int64(r.RequestSize)
		s.TotalRespBytes += int64(r.ResponseSize)

		if r.Success {
			s.SuccessCount++
			successDurations = append(successDurations, float64(r.Duration.Milliseconds()))

			// TTFT (仅 chat stream)
			if r.TTFT > 0 {
				ttftDurations = append(ttftDurations, float64(r.TTFT.Milliseconds()))
			}

			// Token 吞吐率
			if r.TokensPerSecond > 0 {
				tpsValues = append(tpsValues, r.TokensPerSecond)
			}

			// Token 使用量累计
			if v, ok := r.Extra["prompt_tokens"]; ok {
				s.TotalPromptTok += toInt(v)
			}
			if v, ok := r.Extra["completion_tokens"]; ok {
				s.TotalCompTok += toInt(v)
			}
			if v, ok := r.Extra["total_tokens"]; ok {
				s.TotalTokens += toInt(v)
			}
		} else {
			s.FailCount++
			errKey := categorizeError(r.Error)
			s.ErrorCounts[errKey]++
			// 收集原始错误样本 (去重，最多 10 条)
			if r.Error != "" && !errorSeen[r.Error] && len(s.ErrorSamples) < 10 {
				errorSeen[r.Error] = true
				sample := r.Error
				if len(sample) > 300 {
					sample = sample[:300] + "..."
				}
				s.ErrorSamples = append(s.ErrorSamples, fmt.Sprintf("#%d: %s", r.Index, sample))
			}
		}
	}

	if s.TotalReqs > 0 {
		s.SuccessRate = float64(s.SuccessCount) / float64(s.TotalReqs) * 100
	}

	if s.TotalTime > 0 {
		s.QPS = float64(s.TotalReqs) / s.TotalTime.Seconds()
	}

	// 请求/响应大小均值
	if s.TotalReqs > 0 {
		s.AvgRequestSize = float64(s.TotalReqBytes) / float64(s.TotalReqs)
		s.AvgResponseSize = float64(s.TotalRespBytes) / float64(s.TotalReqs)
	}

	// 延迟百分位
	s.Latency = calcPercentileStats(successDurations)

	// TTFT 百分位
	if len(ttftDurations) > 0 {
		s.HasTTFT = true
		s.TTFT = calcPercentileStats(ttftDurations)
	}

	// Token 吞吐率统计
	if len(tpsValues) > 0 {
		s.HasTokenStats = true
		sort.Float64s(tpsValues)
		avgTPS, _ := stats.Mean(tpsValues)
		p50TPS, _ := stats.Percentile(tpsValues, 50)
		p90TPS, _ := stats.Percentile(tpsValues, 90)
		s.AvgTokensPerSec = avgTPS
		s.P50TokensPerSec = p50TPS
		s.P90TokensPerSec = p90TPS
	}

	return s
}

// ============================================================
// 终端输出
// ============================================================

// printScenarioStats 打印单个场景的统计
func printScenarioStats(s *Stats) {
	nameMap := map[string]string{
		"chat":  "💬 文本对话 (Chat Completions)",
		"image": "🖼️  图像生成 (Image Generations)",
		"video": "🎬 视频生成 (Video Generations)",
	}

	name := nameMap[s.Name]
	if name == "" {
		name = s.Name
	}

	color.New(color.FgHiCyan, color.Bold).Printf("  ┌─ %s\n", name)

	// 基础指标
	fmt.Printf("  │  总请求数:   %d\n", s.TotalReqs)
	color.Green("  │  成功:       %d", s.SuccessCount)
	if s.FailCount > 0 {
		color.Red("  │  失败:       %d", s.FailCount)
	} else {
		fmt.Printf("  │  失败:       %d\n", s.FailCount)
	}

	// 成功率
	rateColor := color.New(color.FgGreen)
	if s.SuccessRate < 90 {
		rateColor = color.New(color.FgRed)
	} else if s.SuccessRate < 99 {
		rateColor = color.New(color.FgYellow)
	}
	fmt.Print("  │  成功率:     ")
	rateColor.Printf("%.2f%%\n", s.SuccessRate)

	// QPS
	fmt.Printf("  │  QPS:        %.2f req/s\n", s.QPS)
	fmt.Printf("  │  总耗时:     %v\n", s.TotalTime.Round(time.Millisecond))

	// 请求/响应大小
	fmt.Println("  │")
	color.New(color.FgHiWhite).Println("  │  📦 请求/响应大小:")
	fmt.Printf("  │    请求体 (总计): %s\n", humanBytes(s.TotalReqBytes))
	fmt.Printf("  │    响应体 (总计): %s\n", humanBytes(s.TotalRespBytes))
	fmt.Printf("  │    请求体 (平均): %s\n", humanBytesF(s.AvgRequestSize))
	fmt.Printf("  │    响应体 (平均): %s\n", humanBytesF(s.AvgResponseSize))

	// 端到端延迟
	if s.SuccessCount > 0 {
		fmt.Println("  │")
		color.New(color.FgHiWhite).Println("  │  ⏱️  端到端延迟 (E2E Latency):")
		printPercentile("  │", s.Latency)
	}

	// TTFT
	if s.HasTTFT {
		fmt.Println("  │")
		color.New(color.FgHiMagenta).Println("  │  ⚡ 首 Token 延迟 (TTFT):")
		printPercentile("  │", s.TTFT)
	}

	// Token 统计
	if s.HasTokenStats || s.TotalTokens > 0 {
		fmt.Println("  │")
		color.New(color.FgHiWhite).Println("  │  🔤 Token 统计:")
		fmt.Printf("  │    Prompt Tokens (总):     %d\n", s.TotalPromptTok)
		fmt.Printf("  │    Completion Tokens (总):  %d\n", s.TotalCompTok)
		fmt.Printf("  │    Total Tokens (总):       %d\n", s.TotalTokens)
		if s.HasTokenStats {
			fmt.Printf("  │    生成速度 (Avg):          %.1f tokens/s\n", s.AvgTokensPerSec)
			fmt.Printf("  │    生成速度 (P50):          %.1f tokens/s\n", s.P50TokensPerSec)
			fmt.Printf("  │    生成速度 (P90):          %.1f tokens/s\n", s.P90TokensPerSec)
		}
	}

	// 错误分布
	if len(s.ErrorCounts) > 0 {
		fmt.Println("  │")
		color.New(color.FgHiRed).Println("  │  ❌ 错误分布:")
		for errType, count := range s.ErrorCounts {
			fmt.Printf("  │    %s: %d\n", errType, count)
		}
	}

	// 错误样本 (原始错误信息)
	if len(s.ErrorSamples) > 0 {
		fmt.Println("  │")
		color.New(color.FgHiRed).Println("  │  🔍 错误详情 (去重样本):")
		for _, sample := range s.ErrorSamples {
			color.Red("  │    %s", sample)
		}
	}

	fmt.Println("  └──────────────────────────────────────────────")
	fmt.Println()
}

// printPercentile 打印百分位统计
func printPercentile(indent string, p PercentileStats) {
	fmt.Printf("%s    Min:  %v\n", indent, p.Min)
	fmt.Printf("%s    Avg:  %v\n", indent, p.Avg)
	fmt.Printf("%s    P50:  %v\n", indent, p.P50)
	fmt.Printf("%s    P90:  %v\n", indent, p.P90)
	fmt.Printf("%s    P95:  %v\n", indent, p.P95)
	fmt.Printf("%s    P99:  %v\n", indent, p.P99)
	fmt.Printf("%s    Max:  %v\n", indent, p.Max)
}

// printSummary 打印汇总信息
func printSummary(allStats []*Stats) {
	color.New(color.FgHiWhite, color.Bold).Println("  ┌─ 📈 汇总 (Summary)")

	var totalReqs, totalSuccess, totalFail int
	var totalReqBytes, totalRespBytes int64
	for _, s := range allStats {
		totalReqs += s.TotalReqs
		totalSuccess += s.SuccessCount
		totalFail += s.FailCount
		totalReqBytes += s.TotalReqBytes
		totalRespBytes += s.TotalRespBytes
	}

	fmt.Printf("  │  场景总数:       %d\n", len(allStats))
	fmt.Printf("  │  请求总数:       %d\n", totalReqs)
	color.Green("  │  成功总数:       %d", totalSuccess)
	if totalFail > 0 {
		color.Red("  │  失败总数:       %d", totalFail)
	} else {
		fmt.Printf("  │  失败总数:       %d\n", totalFail)
	}
	if totalReqs > 0 {
		rate := float64(totalSuccess) / float64(totalReqs) * 100
		fmt.Printf("  │  总成功率:       %.2f%%\n", rate)
	}
	fmt.Printf("  │  总数据发送:     %s\n", humanBytes(totalReqBytes))
	fmt.Printf("  │  总数据接收:     %s\n", humanBytes(totalRespBytes))

	fmt.Println("  └──────────────────────────────────────────────")
}

// ============================================================
// 文件输出
// ============================================================

// writeMarkdownReport 将报告写入 Markdown 文件
func writeMarkdownReport(path string, allStats []*Stats, scenarios []*runner.ScenarioResult) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	fmt.Fprintf(f, "# AI 网关压测报告\n\n")
	fmt.Fprintf(f, "**生成时间**: %s\n\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(f, "---\n\n")

	for _, s := range allStats {
		nameMap := map[string]string{
			"chat":  "文本对话 (Chat Completions)",
			"image": "图像生成 (Image Generations)",
			"video": "视频生成 (Video Generations)",
		}
		name := nameMap[s.Name]
		if name == "" {
			name = s.Name
		}

		fmt.Fprintf(f, "## %s\n\n", name)

		// 基础指标
		fmt.Fprintf(f, "### 基础指标\n\n")
		fmt.Fprintf(f, "| 指标 | 值 |\n|------|----|\n")
		fmt.Fprintf(f, "| 总请求数 | %d |\n", s.TotalReqs)
		fmt.Fprintf(f, "| 成功 | %d |\n", s.SuccessCount)
		fmt.Fprintf(f, "| 失败 | %d |\n", s.FailCount)
		fmt.Fprintf(f, "| 成功率 | %.2f%% |\n", s.SuccessRate)
		fmt.Fprintf(f, "| QPS | %.2f req/s |\n", s.QPS)
		fmt.Fprintf(f, "| 总耗时 | %v |\n", s.TotalTime.Round(time.Millisecond))
		fmt.Fprintf(f, "\n")

		// 请求/响应大小
		fmt.Fprintf(f, "### 请求/响应大小\n\n")
		fmt.Fprintf(f, "| 指标 | 值 |\n|------|----|\n")
		fmt.Fprintf(f, "| 请求体总计 | %s |\n", humanBytes(s.TotalReqBytes))
		fmt.Fprintf(f, "| 响应体总计 | %s |\n", humanBytes(s.TotalRespBytes))
		fmt.Fprintf(f, "| 请求体均值 | %s |\n", humanBytesF(s.AvgRequestSize))
		fmt.Fprintf(f, "| 响应体均值 | %s |\n", humanBytesF(s.AvgResponseSize))
		fmt.Fprintf(f, "\n")

		// 端到端延迟
		if s.SuccessCount > 0 {
			fmt.Fprintf(f, "### 端到端延迟 (E2E Latency)\n\n")
			writePercentileTable(f, s.Latency)
		}

		// TTFT
		if s.HasTTFT {
			fmt.Fprintf(f, "### 首 Token 延迟 (TTFT)\n\n")
			writePercentileTable(f, s.TTFT)
		}

		// Token 统计
		if s.HasTokenStats || s.TotalTokens > 0 {
			fmt.Fprintf(f, "### Token 统计\n\n")
			fmt.Fprintf(f, "| 指标 | 值 |\n|------|----|\n")
			fmt.Fprintf(f, "| Prompt Tokens (总) | %d |\n", s.TotalPromptTok)
			fmt.Fprintf(f, "| Completion Tokens (总) | %d |\n", s.TotalCompTok)
			fmt.Fprintf(f, "| Total Tokens (总) | %d |\n", s.TotalTokens)
			if s.HasTokenStats {
				fmt.Fprintf(f, "| 生成速度 (Avg) | %.1f tokens/s |\n", s.AvgTokensPerSec)
				fmt.Fprintf(f, "| 生成速度 (P50) | %.1f tokens/s |\n", s.P50TokensPerSec)
				fmt.Fprintf(f, "| 生成速度 (P90) | %.1f tokens/s |\n", s.P90TokensPerSec)
			}
			fmt.Fprintf(f, "\n")
		}

		// 错误分布
		if len(s.ErrorCounts) > 0 {
			fmt.Fprintf(f, "### 错误分布\n\n")
			fmt.Fprintf(f, "| 错误类型 | 次数 |\n|----------|------|\n")
			for errType, count := range s.ErrorCounts {
				fmt.Fprintf(f, "| %s | %d |\n", errType, count)
			}
			fmt.Fprintf(f, "\n")
		}

		// 错误详情样本
		if len(s.ErrorSamples) > 0 {
			fmt.Fprintf(f, "### 错误详情 (去重样本)\n\n")
			for _, sample := range s.ErrorSamples {
				fmt.Fprintf(f, "- `%s`\n", sample)
			}
			fmt.Fprintf(f, "\n")
		}

		fmt.Fprintf(f, "---\n\n")
	}

	// 汇总
	var totalReqs, totalSuccess, totalFail int
	var totalReqBytes, totalRespBytes int64
	for _, s := range allStats {
		totalReqs += s.TotalReqs
		totalSuccess += s.SuccessCount
		totalFail += s.FailCount
		totalReqBytes += s.TotalReqBytes
		totalRespBytes += s.TotalRespBytes
	}

	fmt.Fprintf(f, "## 汇总\n\n")
	fmt.Fprintf(f, "| 指标 | 值 |\n|------|----|\n")
	fmt.Fprintf(f, "| 场景数 | %d |\n", len(allStats))
	fmt.Fprintf(f, "| 总请求 | %d |\n", totalReqs)
	fmt.Fprintf(f, "| 总成功 | %d |\n", totalSuccess)
	fmt.Fprintf(f, "| 总失败 | %d |\n", totalFail)
	if totalReqs > 0 {
		fmt.Fprintf(f, "| 总成功率 | %.2f%% |\n", float64(totalSuccess)/float64(totalReqs)*100)
	}
	fmt.Fprintf(f, "| 总数据发送 | %s |\n", humanBytes(totalReqBytes))
	fmt.Fprintf(f, "| 总数据接收 | %s |\n", humanBytes(totalRespBytes))

	return nil
}

// writePercentileTable 写百分位表格到 markdown
func writePercentileTable(f *os.File, p PercentileStats) {
	fmt.Fprintf(f, "| 百分位 | 延迟 |\n|--------|------|\n")
	fmt.Fprintf(f, "| Min | %v |\n", p.Min)
	fmt.Fprintf(f, "| Avg | %v |\n", p.Avg)
	fmt.Fprintf(f, "| P50 | %v |\n", p.P50)
	fmt.Fprintf(f, "| P90 | %v |\n", p.P90)
	fmt.Fprintf(f, "| P95 | %v |\n", p.P95)
	fmt.Fprintf(f, "| P99 | %v |\n", p.P99)
	fmt.Fprintf(f, "| Max | %v |\n", p.Max)
	fmt.Fprintf(f, "\n")
}

// writeCSV 导出单个场景的详细结果到 CSV
func writeCSV(path string, scenario *runner.ScenarioResult) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	// 写入 BOM 以支持 Excel 打开
	f.Write([]byte{0xEF, 0xBB, 0xBF})

	w := csv.NewWriter(f)
	defer w.Flush()

	// 表头
	w.Write([]string{
		"序号", "类型", "成功",
		"端到端耗时(ms)", "首Token延迟TTFT(ms)", "Token速度(tokens/s)",
		"HTTP状态码", "请求大小(字节)", "响应大小(字节)",
		"Prompt Tokens", "Completion Tokens", "Total Tokens",
		"错误信息",
	})

	for _, r := range scenario.Results {
		if r == nil {
			continue
		}

		ttftMs := ""
		if r.TTFT > 0 {
			ttftMs = fmt.Sprintf("%d", r.TTFT.Milliseconds())
		}

		tps := ""
		if r.TokensPerSecond > 0 {
			tps = fmt.Sprintf("%.1f", r.TokensPerSecond)
		}

		promptTok, compTok, totalTok := "", "", ""
		if v, ok := r.Extra["prompt_tokens"]; ok {
			promptTok = fmt.Sprintf("%d", toInt(v))
		}
		if v, ok := r.Extra["completion_tokens"]; ok {
			compTok = fmt.Sprintf("%d", toInt(v))
		}
		if v, ok := r.Extra["total_tokens"]; ok {
			totalTok = fmt.Sprintf("%d", toInt(v))
		}

		w.Write([]string{
			fmt.Sprintf("%d", r.Index),
			r.Type,
			fmt.Sprintf("%v", r.Success),
			fmt.Sprintf("%d", r.Duration.Milliseconds()),
			ttftMs,
			tps,
			fmt.Sprintf("%d", r.StatusCode),
			fmt.Sprintf("%d", r.RequestSize),
			fmt.Sprintf("%d", r.ResponseSize),
			promptTok,
			compTok,
			totalTok,
			r.Error,
		})
	}

	return nil
}

// ============================================================
// 辅助函数
// ============================================================

// categorizeError 对错误信息进行分类归纳
func categorizeError(errMsg string) string {
	switch {
	case strings.Contains(errMsg, "context deadline exceeded"):
		return "超时 (Timeout)"
	case strings.Contains(errMsg, "connection refused"):
		return "连接拒绝 (Connection Refused)"
	case strings.Contains(errMsg, "connection reset"):
		return "连接重置 (Connection Reset)"
	case strings.Contains(errMsg, "HTTP 429"):
		return "限流 (Rate Limited)"
	case strings.Contains(errMsg, "HTTP 500"), strings.Contains(errMsg, "HTTP 502"), strings.Contains(errMsg, "HTTP 503"):
		return "服务端错误 (5xx)"
	case strings.Contains(errMsg, "HTTP 400"):
		return "请求错误 (400)"
	case strings.Contains(errMsg, "HTTP 401"), strings.Contains(errMsg, "HTTP 403"):
		return "认证失败 (Auth Error)"
	case strings.Contains(errMsg, "HTTP 404"):
		return "资源未找到 (404)"
	case strings.Contains(errMsg, "轮询超时"):
		return "视频轮询超时"
	case strings.Contains(errMsg, "视频生成失败"):
		return "视频生成失败"
	case strings.Contains(errMsg, "EOF"):
		return "连接中断 (EOF)"
	default:
		return "其他错误"
	}
}

// humanBytes 将字节数转为人类可读格式
func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

// humanBytesF 将 float64 字节数转为人类可读格式
func humanBytesF(b float64) string {
	return humanBytes(int64(b))
}

// toInt 从 interface{} 安全转换为 int
func toInt(v interface{}) int {
	switch val := v.(type) {
	case int:
		return val
	case int64:
		return int(val)
	case float64:
		return int(val)
	default:
		return 0
	}
}
