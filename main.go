// AI Gateway Benchmark Tool
//
// 设计说明:
// 本程序是针对 AI 网关服务的系统压测工具，覆盖三大核心场景：
// 1. 文本对话 (POST /v1/chat/completions) - OpenAI Chat 格式
// 2. 图像生成 (POST /v1/images/generations) - OpenAI Images 格式
// 3. 视频生成 (POST /v1/video/generations)  - 异步提交 + 轮询模式
//
// 主要特性:
// - 可配置的并发度和请求总量
// - 精确的延迟百分位统计 (P50/P90/P95/P99)
// - 错误分类统计
// - Markdown 报告 + CSV 详细数据导出
// - 彩色终端实时进度输出
//
// 使用方式:
//
//	go run main.go                       # 使用默认配置文件 config.yaml
//	go run main.go -config custom.yaml   # 使用指定配置文件
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"ai-benchtest/internal/config"
	"ai-benchtest/internal/report"
	"ai-benchtest/internal/runner"

	"github.com/fatih/color"
)

var (
	version    = "1.0.0"
	configPath string
)

func main() {
	flag.StringVar(&configPath, "config", "config.yaml", "配置文件路径")
	showVersion := flag.Bool("version", false, "显示版本信息")
	flag.Parse()

	if *showVersion {
		fmt.Printf("ai-benchtest v%s\n", version)
		os.Exit(0)
	}

	// 打印启动信息
	printBanner()

	// 步骤一、加载配置
	color.Cyan("📋 加载配置文件: %s", configPath)
	cfg, err := config.Load(configPath)
	if err != nil {
		color.Red("❌ 配置加载失败: %v", err)
		os.Exit(1)
	}
	color.Green("✅ 配置加载成功")
	fmt.Printf("   ► 服务地址: %s\n", cfg.Server.BaseURL)
	fmt.Printf("   ► 文本对话: %s (启用: %v)\n", cfg.Chat.Model, cfg.Chat.Enabled)
	fmt.Printf("   ► 图像生成: %s (启用: %v)\n", cfg.Image.Model, cfg.Image.Enabled)
	fmt.Printf("   ► 视频生成: %s (启用: %v)\n", cfg.Video.Model, cfg.Video.Enabled)
	fmt.Println()

	// 步骤二、检查是否有启用的场景
	if !cfg.Chat.Enabled && !cfg.Image.Enabled && !cfg.Video.Enabled {
		color.Yellow("⚠️  没有启用任何压测场景，请检查配置文件")
		os.Exit(0)
	}

	// 步骤三、执行压测
	color.New(color.FgHiYellow, color.Bold).Println("🚀 开始压测...")
	fmt.Println()

	startTime := time.Now()
	r := runner.New(cfg)
	results := r.RunAll()
	totalDuration := time.Since(startTime)

	// 步骤四、生成报告
	color.New(color.FgHiYellow, color.Bold).Printf("⏱️  全部场景完成，总耗时: %v\n", totalDuration.Round(time.Millisecond))
	report.Generate(results, cfg.Benchmark.OutputDir, cfg.Benchmark.ExportCSV)

	fmt.Println()
	color.Green("✅ 压测完成!")
}

func printBanner() {
	banner := `
    _    ___   ____                  _     _            _   
   / \  |_ _| | __ )  ___ _ __   ___| |__ | |_ ___  ___| |_ 
  / _ \  | |  |  _ \ / _ \ '_ \ / __| '_ \| __/ _ \/ __| __|
 / ___ \ | |  | |_) |  __/ | | | (__| | | | ||  __/\__ \ |_ 
/_/   \_\___| |____/ \___|_| |_|\___|_| |_|\__\___||___/\__|
`
	color.New(color.FgHiCyan, color.Bold).Println(banner)
	color.New(color.FgHiWhite).Printf("  AI Gateway Benchmark Tool v%s\n", version)
	color.New(color.FgHiWhite).Printf("  %s\n\n", time.Now().Format("2006-01-02 15:04:05"))
}
