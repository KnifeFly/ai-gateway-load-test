// Package runner 实现压测任务的并发调度引擎。
// 使用 goroutine 池 + channel 模式控制并发度，收集所有请求结果用于后续统计分析。
package runner

import (
	"context"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"ai-benchtest/internal/client"
	"ai-benchtest/internal/config"

	"github.com/fatih/color"
)

// Runner 压测执行器
type Runner struct {
	cfg    *config.Config
	client *client.Client
}

// New 创建压测执行器
func New(cfg *config.Config) *Runner {
	return &Runner{
		cfg:    cfg,
		client: client.New(cfg.Server.BaseURL, cfg.Server.APIKey),
	}
}

// ScenarioResult 单个场景的压测结果集
type ScenarioResult struct {
	Name      string
	StartTime time.Time
	EndTime   time.Time
	Results   []*client.RequestResult
}

// RunAll 按顺序执行所有启用的压测场景
func (r *Runner) RunAll() []*ScenarioResult {
	var allResults []*ScenarioResult

	if r.cfg.Chat.Enabled {
		printHeader("文本对话压测 (Chat Completions)")
		result := r.runChat()
		allResults = append(allResults, result)
		fmt.Println()
	}

	if r.cfg.Image.Enabled {
		printHeader("图像生成压测 (Image Generations)")
		result := r.runImage()
		allResults = append(allResults, result)
		fmt.Println()
	}

	if r.cfg.Video.Enabled {
		printHeader("视频生成压测 (Video Generations)")
		result := r.runVideo()
		allResults = append(allResults, result)
		fmt.Println()
	}

	return allResults
}

// ============================================================
// Chat 压测
// ============================================================

func (r *Runner) runChat() *ScenarioResult {
	cfg := r.cfg.Chat
	scenario := &ScenarioResult{
		Name:      "chat",
		StartTime: time.Now(),
		Results:   make([]*client.RequestResult, cfg.TotalRequests),
	}

	var (
		wg        sync.WaitGroup
		completed int64
		semaphore = make(chan struct{}, cfg.Concurrency)
	)

	color.Cyan("  ► 并发数: %d | 总请求: %d | 模型: %s | 流式: %v",
		cfg.Concurrency, cfg.TotalRequests, cfg.Model, cfg.Stream)

	for i := 0; i < cfg.TotalRequests; i++ {
		wg.Add(1)
		semaphore <- struct{}{}

		go func(idx int) {
			defer wg.Done()
			defer func() { <-semaphore }()

			prompt := cfg.Prompts[rand.Intn(len(cfg.Prompts))]
			req := &client.ChatRequest{
				Model: cfg.Model,
				Messages: []client.ChatMessage{
					{Role: "user", Content: prompt},
				},
				Stream:      cfg.Stream,
				MaxTokens:   cfg.MaxTokens,
				Temperature: cfg.Temperature,
			}

			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.TimeoutSeconds)*time.Second)
			defer cancel()

			result, _ := r.client.ChatCompletion(ctx, req)
			result.Index = idx
			scenario.Results[idx] = result

			n := atomic.AddInt64(&completed, 1)
			printProgress("chat", int(n), cfg.TotalRequests, result)
		}(i)
	}

	wg.Wait()
	scenario.EndTime = time.Now()
	return scenario
}

// ============================================================
// Image 压测
// ============================================================

func (r *Runner) runImage() *ScenarioResult {
	cfg := r.cfg.Image
	scenario := &ScenarioResult{
		Name:      "image",
		StartTime: time.Now(),
		Results:   make([]*client.RequestResult, cfg.TotalRequests),
	}

	var (
		wg        sync.WaitGroup
		completed int64
		semaphore = make(chan struct{}, cfg.Concurrency)
	)

	color.Cyan("  ► 并发数: %d | 总请求: %d | 模型: %s",
		cfg.Concurrency, cfg.TotalRequests, cfg.Model)

	for i := 0; i < cfg.TotalRequests; i++ {
		wg.Add(1)
		semaphore <- struct{}{}

		go func(idx int) {
			defer wg.Done()
			defer func() { <-semaphore }()

			prompt := cfg.Prompts[rand.Intn(len(cfg.Prompts))]
			req := &client.ImageRequest{
				Model:   cfg.Model,
				Prompt:  prompt,
				N:       cfg.N,
				Size:    cfg.Size,
				Quality: cfg.Quality,
			}

			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.TimeoutSeconds)*time.Second)
			defer cancel()

			result, _ := r.client.ImageGeneration(ctx, req)
			result.Index = idx
			scenario.Results[idx] = result

			n := atomic.AddInt64(&completed, 1)
			printProgress("image", int(n), cfg.TotalRequests, result)
		}(i)
	}

	wg.Wait()
	scenario.EndTime = time.Now()
	return scenario
}

// ============================================================
// Video 压测 (提交 + 轮询)
// ============================================================

func (r *Runner) runVideo() *ScenarioResult {
	cfg := r.cfg.Video
	scenario := &ScenarioResult{
		Name:      "video",
		StartTime: time.Now(),
		Results:   make([]*client.RequestResult, cfg.TotalRequests),
	}

	var (
		wg        sync.WaitGroup
		completed int64
		semaphore = make(chan struct{}, cfg.Concurrency)
	)

	color.Cyan("  ► 并发数: %d | 总请求: %d | 模型: %s | 时长: %ds",
		cfg.Concurrency, cfg.TotalRequests, cfg.Model, cfg.Duration)

	for i := 0; i < cfg.TotalRequests; i++ {
		wg.Add(1)
		semaphore <- struct{}{}

		go func(idx int) {
			defer wg.Done()
			defer func() { <-semaphore }()

			totalStart := time.Now()
			prompt := cfg.Prompts[rand.Intn(len(cfg.Prompts))]
			req := &client.VideoRequest{
				Model:    cfg.Model,
				Prompt:   prompt,
				Duration: cfg.Duration,
				Width:    cfg.Width,
				Height:   cfg.Height,
			}

			// 步骤一、提交视频生成任务
			submitCtx, submitCancel := context.WithTimeout(context.Background(), time.Duration(cfg.SubmitTimeoutSeconds)*time.Second)
			submitResp, result, err := r.client.VideoSubmit(submitCtx, req)
			submitCancel()

			if err != nil || submitResp == nil {
				result.Index = idx
				result.Duration = time.Since(totalStart)
				scenario.Results[idx] = result
				n := atomic.AddInt64(&completed, 1)
				printProgress("video", int(n), cfg.TotalRequests, result)
				return
			}

			// 步骤二、轮询任务状态直到完成或超时
			pollDeadline := time.Now().Add(time.Duration(cfg.PollTimeoutSeconds) * time.Second)
			taskID := submitResp.TaskID
			var finalStatus string

			for {
				if time.Now().After(pollDeadline) {
					result.Success = false
					result.Error = fmt.Sprintf("轮询超时 (%ds), 最后状态: %s", cfg.PollTimeoutSeconds, finalStatus)
					break
				}

				time.Sleep(time.Duration(cfg.PollIntervalSeconds) * time.Second)

				pollCtx, pollCancel := context.WithTimeout(context.Background(), 10*time.Second)
				taskResp, pollErr := r.client.VideoPollStatus(pollCtx, taskID)
				pollCancel()

				if pollErr != nil {
					result.Success = false
					result.Error = fmt.Sprintf("轮询失败: %v", pollErr)
					break
				}

				finalStatus = taskResp.Status

				if taskResp.Status == "completed" {
					result.Success = true
					result.Extra["video_url"] = taskResp.URL
					result.Extra["video_format"] = taskResp.Format
					result.Extra["final_status"] = "completed"
					break
				}

				if taskResp.Status == "failed" {
					result.Success = false
					msg := "未知错误"
					if taskResp.Error != nil {
						msg = taskResp.Error.Message
					}
					result.Error = fmt.Sprintf("视频生成失败: %s", msg)
					result.Extra["final_status"] = "failed"
					break
				}

				// queued 或 in_progress，继续轮询
			}

			result.Index = idx
			result.Duration = time.Since(totalStart)
			scenario.Results[idx] = result

			n := atomic.AddInt64(&completed, 1)
			printProgress("video", int(n), cfg.TotalRequests, result)
		}(i)
	}

	wg.Wait()
	scenario.EndTime = time.Now()
	return scenario
}

// ============================================================
// 辅助函数
// ============================================================

func printHeader(title string) {
	color.New(color.FgHiWhite, color.Bold).Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")
	color.New(color.FgHiCyan, color.Bold).Printf("  📊 %s\n", title)
	color.New(color.FgHiWhite, color.Bold).Printf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━\n")
}

func printProgress(scenario string, current, total int, result *client.RequestResult) {
	icon := color.GreenString("✓")
	if !result.Success {
		icon = color.RedString("✗")
	}
	pct := float64(current) / float64(total) * 100

	extra := ""
	if result.TTFT > 0 {
		extra += fmt.Sprintf(" | TTFT: %v", result.TTFT.Round(time.Millisecond))
	}
	if result.TokensPerSecond > 0 {
		extra += fmt.Sprintf(" | %.0f tok/s", result.TokensPerSecond)
	}
	if result.RequestSize > 0 || result.ResponseSize > 0 {
		extra += fmt.Sprintf(" | req: %dB resp: %dB", result.RequestSize, result.ResponseSize)
	}

	// 失败时打印错误原因，方便实时排查
	if !result.Success && result.Error != "" {
		errMsg := result.Error
		if len(errMsg) > 120 {
			errMsg = errMsg[:120] + "..."
		}
		extra += fmt.Sprintf("\n       ↳ %s", color.RedString(errMsg))
	}

	fmt.Printf("  %s [%s] %d/%d (%.0f%%) - %v%s\n",
		icon, scenario, current, total, pct, result.Duration.Round(time.Millisecond), extra)
}
