// Package client 封装了对 AI 网关的 HTTP 请求能力。
// 提供统一的 HTTP 客户端，支持 Bearer Token 认证、超时控制和流式 SSE 读取。
//
// 关键指标采集:
// - TTFT (Time to First Token): 通过流式模式逐行读取 SSE 实现
// - 请求体大小 / 响应体大小: 每次请求精确记录字节数
// - Token 使用量: 从响应中提取 prompt/completion/total tokens
// - Token 吞吐率: completion_tokens / duration
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client 封装对 AI 网关的 HTTP 请求
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

// New 创建一个新的 API 客户端
func New(baseURL, apiKey string) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     apiKey,
		httpClient: &http.Client{
			// 不设全局超时，由各自 context 控制；
			// 需要注意：流式模式下不能使用 http.Client.Timeout，否则长响应会被截断
		},
	}
}

// RequestResult 记录单次请求的完整度量结果
type RequestResult struct {
	// 请求编号
	Index int
	// 场景类型: chat / image / video
	Type string
	// 是否成功
	Success bool
	// 端到端总耗时 (从发送请求到完整接收响应体)
	Duration time.Duration
	// 首 Token 延迟 (TTFT): 从发送请求到收到第一个有效 SSE data chunk
	// 仅在 stream=true 的 chat 场景下有值
	TTFT time.Duration
	// HTTP 状态码
	StatusCode int
	// 错误信息 (如果有)
	Error string
	// 请求体大小 (字节)
	RequestSize int
	// 响应体大小 (字节)
	ResponseSize int
	// Token 吞吐率: completion_tokens / duration (tokens/s)
	TokensPerSecond float64
	// 额外指标 (如 token 使用量、视频任务状态等)
	Extra map[string]interface{}
}

// ============================================================
// 内部 HTTP 辅助
// ============================================================

// jsonRequestMeta 用于传递 JSON 请求的底层结果
type jsonRequestMeta struct {
	resp        *http.Response
	body        []byte
	elapsed     time.Duration
	requestSize int
}

// doJSONRequest 发送 JSON POST 请求并返回原始响应
// 返回值新增 requestSize 以便调用方写入 RequestResult
func (c *Client) doJSONRequest(ctx context.Context, path string, body interface{}) (*jsonRequestMeta, error) {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("序列化请求体失败: %w", err)
	}

	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	elapsed := time.Since(start)

	if err != nil {
		return &jsonRequestMeta{elapsed: elapsed, requestSize: len(jsonBody)}, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return &jsonRequestMeta{resp: resp, elapsed: elapsed, requestSize: len(jsonBody)},
			fmt.Errorf("读取响应体失败: %w", err)
	}

	return &jsonRequestMeta{
		resp:        resp,
		body:        respBody,
		elapsed:     elapsed,
		requestSize: len(jsonBody),
	}, nil
}

// doStreamRequest 发送 JSON POST 请求，但不读取 body，返回打开的 response 供流式读取
// 调用方负责关闭 resp.Body
func (c *Client) doStreamRequest(ctx context.Context, path string, body interface{}) (*http.Response, int, time.Time, error) {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, 0, time.Time{}, fmt.Errorf("序列化请求体失败: %w", err)
	}

	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, 0, time.Time{}, fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "text/event-stream")

	sendTime := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, len(jsonBody), sendTime, fmt.Errorf("请求失败: %w", err)
	}

	return resp, len(jsonBody), sendTime, nil
}

// doGETRequest 发送 GET 请求
func (c *Client) doGETRequest(ctx context.Context, path string) (*http.Response, []byte, time.Duration, error) {
	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	elapsed := time.Since(start)

	if err != nil {
		return nil, nil, elapsed, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp, nil, elapsed, fmt.Errorf("读取响应体失败: %w", err)
	}

	return resp, respBody, elapsed, nil
}

// ============================================================
// Chat Completions
// ============================================================

// ChatRequest 对话请求体
type ChatRequest struct {
	Model               string         `json:"model"`
	Messages            []ChatMessage  `json:"messages"`
	Stream              bool           `json:"stream"`
	StreamOptions       *StreamOptions `json:"stream_options,omitempty"`
	MaxTokens           int            `json:"max_tokens,omitempty"`
	MaxCompletionTokens int            `json:"max_completion_tokens,omitempty"`
	Temperature         float64        `json:"temperature,omitempty"`
}

// StreamOptions 流式选项
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// ChatMessage 对话消息
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatResponse 对话响应体 (非流式)
type ChatResponse struct {
	ID      string       `json:"id"`
	Model   string       `json:"model"`
	Object  string       `json:"object"`
	Created int64        `json:"created"`
	Choices []ChatChoice `json:"choices"`
	Usage   ChatUsage    `json:"usage"`
}

// ChatStreamChunk 流式 SSE 响应中的单个 chunk
type ChatStreamChunk struct {
	ID      string             `json:"id"`
	Model   string             `json:"model"`
	Object  string             `json:"object"`
	Created int64              `json:"created"`
	Choices []ChatStreamChoice `json:"choices"`
	Usage   *ChatUsage         `json:"usage,omitempty"`
}

// ChatStreamChoice 流式响应中的 choice
type ChatStreamChoice struct {
	Index        int             `json:"index"`
	Delta        ChatStreamDelta `json:"delta"`
	FinishReason *string         `json:"finish_reason"`
}

// ChatStreamDelta 流式增量内容
type ChatStreamDelta struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
}

// ChatChoice 对话选择
type ChatChoice struct {
	Index        int         `json:"index"`
	Message      ChatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"`
}

// ChatUsage Token 使用量
type ChatUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ChatCompletion 发送对话请求 (自动根据 Stream 字段选择流式/非流式)
func (c *Client) ChatCompletion(ctx context.Context, req *ChatRequest) (*RequestResult, error) {
	if req.Stream {
		return c.chatCompletionStream(ctx, req)
	}
	return c.chatCompletionNonStream(ctx, req)
}

// chatCompletionNonStream 非流式对话请求
func (c *Client) chatCompletionNonStream(ctx context.Context, req *ChatRequest) (*RequestResult, error) {
	meta, err := c.doJSONRequest(ctx, "/v1/chat/completions", req)

	result := &RequestResult{
		Type:  "chat",
		Extra: make(map[string]interface{}),
	}

	if meta != nil {
		result.Duration = meta.elapsed
		result.RequestSize = meta.requestSize
	}

	if err != nil {
		result.Success = false
		result.Error = err.Error()
		return result, err
	}

	result.StatusCode = meta.resp.StatusCode
	result.ResponseSize = len(meta.body)

	if meta.resp.StatusCode != http.StatusOK {
		result.Success = false
		result.Error = fmt.Sprintf("HTTP %d: %s", meta.resp.StatusCode, truncate(string(meta.body), 500))
		return result, fmt.Errorf(result.Error)
	}

	var chatResp ChatResponse
	if err := json.Unmarshal(meta.body, &chatResp); err != nil {
		result.Success = false
		result.Error = fmt.Sprintf("解析响应失败: %v", err)
		return result, err
	}

	result.Success = true
	result.Extra["prompt_tokens"] = chatResp.Usage.PromptTokens
	result.Extra["completion_tokens"] = chatResp.Usage.CompletionTokens
	result.Extra["total_tokens"] = chatResp.Usage.TotalTokens
	result.Extra["model"] = chatResp.Model
	result.Extra["stream"] = false
	if len(chatResp.Choices) > 0 {
		result.Extra["finish_reason"] = chatResp.Choices[0].FinishReason
	}

	// 计算 Token 吞吐率
	if chatResp.Usage.CompletionTokens > 0 && result.Duration > 0 {
		result.TokensPerSecond = float64(chatResp.Usage.CompletionTokens) / result.Duration.Seconds()
	}

	return result, nil
}

// chatCompletionStream 流式对话请求 - 逐行读取 SSE 以精确测量 TTFT
func (c *Client) chatCompletionStream(ctx context.Context, req *ChatRequest) (*RequestResult, error) {
	// 确保请求中携带 stream_options.include_usage，以便在最后一个 chunk 获取 token 使用量
	req.StreamOptions = &StreamOptions{IncludeUsage: true}

	result, err := c.doStreamChat(ctx, req)

	// 自动降级: 如果返回 400，可能是 stream_options 不被支持，去掉后重试一次
	if result != nil && result.StatusCode == http.StatusBadRequest && req.StreamOptions != nil {
		req.StreamOptions = nil
		result, err = c.doStreamChat(ctx, req)
		if result != nil {
			result.Extra["stream_options_fallback"] = true
		}
	}

	return result, err
}

// doStreamChat 执行一次流式 chat 请求
func (c *Client) doStreamChat(ctx context.Context, req *ChatRequest) (*RequestResult, error) {
	resp, reqSize, sendTime, err := c.doStreamRequest(ctx, "/v1/chat/completions", req)

	result := &RequestResult{
		Type:        "chat",
		RequestSize: reqSize,
		Extra:       make(map[string]interface{}),
	}

	if err != nil {
		result.Duration = time.Since(sendTime)
		result.Success = false
		result.Error = err.Error()
		return result, err
	}
	defer resp.Body.Close()

	result.StatusCode = resp.StatusCode

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		result.Duration = time.Since(sendTime)
		result.ResponseSize = len(body)
		result.Success = false
		result.Error = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, truncate(string(body), 500))
		return result, fmt.Errorf(result.Error)
	}

	// 步骤一、逐行读取 SSE 流
	scanner := bufio.NewScanner(resp.Body)
	// 增大 buffer 以处理大 chunk
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var (
		ttftRecorded bool
		totalBytes   int
		usage        ChatUsage
		model        string
		finishReason string
		contentLen   int // 累计收到的内容字符数
	)

	result.Extra["stream"] = true

	for scanner.Scan() {
		line := scanner.Text()
		totalBytes += len(line) + 1 // +1 for newline

		// SSE 格式: "data: {...}" 或 "data: [DONE]"
		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		data := strings.TrimPrefix(line, "data: ")

		// 流结束标记
		if data == "[DONE]" {
			break
		}

		// 步骤二、记录首 Token 延迟 (TTFT)
		// TTFT 定义: 从请求发出到收到第一个包含实际内容的 chunk
		if !ttftRecorded {
			var chunk ChatStreamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err == nil {
				// 检查是否有实际内容（排除仅携带 role 的初始 chunk）
				for _, choice := range chunk.Choices {
					if choice.Delta.Content != "" {
						result.TTFT = time.Since(sendTime)
						ttftRecorded = true
						contentLen += len(choice.Delta.Content)
						break
					}
				}
				if model == "" && chunk.Model != "" {
					model = chunk.Model
				}
			}
			if ttftRecorded {
				continue
			}
		}

		// 步骤三、继续读取后续 chunk，收集 usage 和 content 长度
		var chunk ChatStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}

		if chunk.Model != "" {
			model = chunk.Model
		}

		for _, choice := range chunk.Choices {
			contentLen += len(choice.Delta.Content)
			if choice.FinishReason != nil {
				finishReason = *choice.FinishReason
			}
		}

		// 最后一个 chunk 可能携带 usage (stream_options.include_usage=true)
		if chunk.Usage != nil {
			usage = *chunk.Usage
		}
	}

	// 步骤四、计算总耗时
	result.Duration = time.Since(sendTime)
	result.ResponseSize = totalBytes
	result.Success = true

	result.Extra["prompt_tokens"] = usage.PromptTokens
	result.Extra["completion_tokens"] = usage.CompletionTokens
	result.Extra["total_tokens"] = usage.TotalTokens
	result.Extra["model"] = model
	result.Extra["finish_reason"] = finishReason
	result.Extra["content_length"] = contentLen

	// 如果没有通过 SSE 拿到 TTFT（比如空响应），则 TTFT 等于总耗时
	if !ttftRecorded && result.Duration > 0 {
		result.TTFT = result.Duration
	}

	// Token 吞吐率 (仅计算生成阶段的吞吐: completion_tokens / (总时间 - TTFT))
	generationTime := result.Duration - result.TTFT
	if usage.CompletionTokens > 0 && generationTime > 0 {
		result.TokensPerSecond = float64(usage.CompletionTokens) / generationTime.Seconds()
	}

	if err := scanner.Err(); err != nil {
		result.Error = fmt.Sprintf("读取 SSE 流失败: %v", err)
		// 如果已经收到了部分数据，仍然标记为成功但带有 warning
		if contentLen > 0 {
			result.Extra["warning"] = result.Error
		} else {
			result.Success = false
			return result, err
		}
	}

	return result, nil
}

// ============================================================
// Image Generations
// ============================================================

// ImageRequest 图像生成请求体 (标准 OpenAI 格式)
type ImageRequest struct {
	Model   string `json:"model"`
	Prompt  string `json:"prompt"`
	N       int    `json:"n,omitempty"`
	Size    string `json:"size,omitempty"`
	Quality string `json:"quality,omitempty"`
}

// ImageResponse 图像生成响应体
type ImageResponse struct {
	Created int64       `json:"created"`
	Data    []ImageData `json:"data"`
}

// ImageData 单个图像数据
type ImageData struct {
	URL           string `json:"url"`
	B64JSON       string `json:"b64_json"`
	RevisedPrompt string `json:"revised_prompt"`
}

// ImageGeneration 发送图像生成请求
func (c *Client) ImageGeneration(ctx context.Context, req *ImageRequest) (*RequestResult, error) {
	meta, err := c.doJSONRequest(ctx, "/v1/images/generations", req)

	result := &RequestResult{
		Type:  "image",
		Extra: make(map[string]interface{}),
	}

	if meta != nil {
		result.Duration = meta.elapsed
		result.RequestSize = meta.requestSize
	}

	if err != nil {
		result.Success = false
		result.Error = err.Error()
		return result, err
	}

	result.StatusCode = meta.resp.StatusCode
	result.ResponseSize = len(meta.body)

	if meta.resp.StatusCode != http.StatusOK {
		result.Success = false
		result.Error = fmt.Sprintf("HTTP %d: %s", meta.resp.StatusCode, truncate(string(meta.body), 200))
		return result, fmt.Errorf(result.Error)
	}

	var imgResp ImageResponse
	if err := json.Unmarshal(meta.body, &imgResp); err != nil {
		result.Success = false
		result.Error = fmt.Sprintf("解析响应失败: %v", err)
		return result, err
	}

	result.Success = true
	result.Extra["image_count"] = len(imgResp.Data)
	result.Extra["model"] = req.Model

	return result, nil
}

// ============================================================
// Video Generations
// ============================================================

// VideoRequest 视频生成请求体
type VideoRequest struct {
	Model    string `json:"model"`
	Prompt   string `json:"prompt"`
	Duration int    `json:"duration,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
}

// VideoSubmitResponse 视频任务提交响应
type VideoSubmitResponse struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
}

// VideoTaskResponse 视频任务状态查询响应
type VideoTaskResponse struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
	URL    string `json:"url"`
	Format string `json:"format"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// VideoSubmit 提交视频生成任务
func (c *Client) VideoSubmit(ctx context.Context, req *VideoRequest) (*VideoSubmitResponse, *RequestResult, error) {
	meta, err := c.doJSONRequest(ctx, "/v1/video/generations", req)

	result := &RequestResult{
		Type:  "video",
		Extra: make(map[string]interface{}),
	}

	if meta != nil {
		result.Duration = meta.elapsed
		result.RequestSize = meta.requestSize
	}

	if err != nil {
		result.Success = false
		result.Error = err.Error()
		return nil, result, err
	}

	result.StatusCode = meta.resp.StatusCode
	result.ResponseSize = len(meta.body)

	if meta.resp.StatusCode != http.StatusOK {
		result.Success = false
		result.Error = fmt.Sprintf("HTTP %d: %s", meta.resp.StatusCode, truncate(string(meta.body), 200))
		return nil, result, fmt.Errorf(result.Error)
	}

	var submitResp VideoSubmitResponse
	if err := json.Unmarshal(meta.body, &submitResp); err != nil {
		result.Success = false
		result.Error = fmt.Sprintf("解析响应失败: %v", err)
		return nil, result, err
	}

	result.Extra["task_id"] = submitResp.TaskID
	result.Extra["initial_status"] = submitResp.Status

	return &submitResp, result, nil
}

// VideoPollStatus 查询视频任务状态
func (c *Client) VideoPollStatus(ctx context.Context, taskID string) (*VideoTaskResponse, error) {
	path := fmt.Sprintf("/v1/video/generations/%s", taskID)
	resp, body, _, err := c.doGETRequest(ctx, path)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))
	}

	var taskResp VideoTaskResponse
	if err := json.Unmarshal(body, &taskResp); err != nil {
		return nil, fmt.Errorf("解析响应失败: %v", err)
	}

	return &taskResp, nil
}

// truncate 截断字符串到指定长度
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
