// Package config 提供压测工具的配置加载与解析功能。
// 通过 YAML 配置文件，用户可以灵活定义压测目标、并发参数、模型选择等。
package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Config 顶层配置结构
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Benchmark BenchmarkConfig `yaml:"benchmark"`
	Chat      ChatConfig      `yaml:"chat"`
	Image     ImageConfig     `yaml:"image"`
	Video     VideoConfig     `yaml:"video"`
}

// ServerConfig 服务端连接配置
type ServerConfig struct {
	BaseURL string `yaml:"base_url"`
	APIKey  string `yaml:"api_key"`
}

// BenchmarkConfig 全局压测参数
type BenchmarkConfig struct {
	LogLevel  string `yaml:"log_level"`
	OutputDir string `yaml:"output_dir"`
	ExportCSV bool   `yaml:"export_csv"`
}

// ChatConfig 文本对话压测配置
type ChatConfig struct {
	Enabled        bool     `yaml:"enabled"`
	Concurrency    int      `yaml:"concurrency"`
	TotalRequests  int      `yaml:"total_requests"`
	TimeoutSeconds int      `yaml:"timeout_seconds"`
	Model          string   `yaml:"model"`
	Stream         bool     `yaml:"stream"`
	MaxTokens      int      `yaml:"max_tokens"`
	Temperature    float64  `yaml:"temperature"`
	Prompts        []string `yaml:"prompts"`
}

// ImageConfig 图像生成压测配置
type ImageConfig struct {
	Enabled        bool     `yaml:"enabled"`
	Concurrency    int      `yaml:"concurrency"`
	TotalRequests  int      `yaml:"total_requests"`
	TimeoutSeconds int      `yaml:"timeout_seconds"`
	Model          string   `yaml:"model"`
	Size           string   `yaml:"size"`
	N              int      `yaml:"n"`
	Quality        string   `yaml:"quality"`
	Prompts        []string `yaml:"prompts"`
}

// VideoConfig 视频生成压测配置
type VideoConfig struct {
	Enabled              bool     `yaml:"enabled"`
	Concurrency          int      `yaml:"concurrency"`
	TotalRequests        int      `yaml:"total_requests"`
	SubmitTimeoutSeconds int      `yaml:"submit_timeout_seconds"`
	PollTimeoutSeconds   int      `yaml:"poll_timeout_seconds"`
	PollIntervalSeconds  int      `yaml:"poll_interval_seconds"`
	Model                string   `yaml:"model"`
	Duration             int      `yaml:"duration"`
	Width                int      `yaml:"width"`
	Height               int      `yaml:"height"`
	Prompts              []string `yaml:"prompts"`
}

// Load 从指定文件路径加载并解析配置文件
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}

	cfg := &Config{}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}

	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("配置校验失败: %w", err)
	}

	return cfg, nil
}

// validate 校验配置的必要字段和合理性
func (c *Config) validate() error {
	if c.Server.BaseURL == "" {
		return fmt.Errorf("server.base_url 不能为空")
	}
	if c.Server.APIKey == "" {
		return fmt.Errorf("server.api_key 不能为空")
	}

	// 校验各子模块
	if c.Chat.Enabled {
		if c.Chat.Concurrency <= 0 {
			c.Chat.Concurrency = 1
		}
		if c.Chat.TotalRequests <= 0 {
			c.Chat.TotalRequests = 10
		}
		if c.Chat.TimeoutSeconds <= 0 {
			c.Chat.TimeoutSeconds = 60
		}
		if c.Chat.Model == "" {
			return fmt.Errorf("chat.model 不能为空")
		}
		if len(c.Chat.Prompts) == 0 {
			return fmt.Errorf("chat.prompts 不能为空")
		}
	}

	if c.Image.Enabled {
		if c.Image.Concurrency <= 0 {
			c.Image.Concurrency = 1
		}
		if c.Image.TotalRequests <= 0 {
			c.Image.TotalRequests = 5
		}
		if c.Image.TimeoutSeconds <= 0 {
			c.Image.TimeoutSeconds = 120
		}
		if c.Image.Model == "" {
			return fmt.Errorf("image.model 不能为空")
		}
		if len(c.Image.Prompts) == 0 {
			return fmt.Errorf("image.prompts 不能为空")
		}
	}

	if c.Video.Enabled {
		if c.Video.Concurrency <= 0 {
			c.Video.Concurrency = 1
		}
		if c.Video.TotalRequests <= 0 {
			c.Video.TotalRequests = 3
		}
		if c.Video.SubmitTimeoutSeconds <= 0 {
			c.Video.SubmitTimeoutSeconds = 30
		}
		if c.Video.PollTimeoutSeconds <= 0 {
			c.Video.PollTimeoutSeconds = 300
		}
		if c.Video.PollIntervalSeconds <= 0 {
			c.Video.PollIntervalSeconds = 5
		}
		if c.Video.Model == "" {
			return fmt.Errorf("video.model 不能为空")
		}
		if len(c.Video.Prompts) == 0 {
			return fmt.Errorf("video.prompts 不能为空")
		}
	}

	return nil
}
