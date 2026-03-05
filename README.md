# AI Gateway Benchmark Tool

针对 AI 网关服务的系统压测工具，覆盖 **文本对话**、**图像生成**、**视频生成** 三大核心场景。

## 特性

- 🚀 **多场景压测**: 支持 Chat Completions / Image Generations / Video Generations
- ⚡ **并发控制**: 基于 Goroutine 池 + Semaphore 的精确并发控制
- 📊 **延迟统计**: Min / Avg / P50 / P90 / P95 / P99 / Max 百分位统计
- 📝 **多格式报告**: 终端彩色输出 + Markdown 报告 + CSV 详细数据
- 🎬 **异步任务**: 视频生成支持 提交 + 轮询 全流程压测
- ⚙️ **灵活配置**: YAML 配置文件，支持独立启用/禁用各场景

## 快速开始

### 1. 编译

```bash
go build -o ai-benchtest ./main.go
```

### 2. 修改配置

编辑 `config.yaml`，填写你的网关地址和 API Key：

```yaml
server:
  base_url: "https://your-api-gateway.example.com"
  api_key: "sk-your-api-key-here"
```

### 3. 运行

```bash
# 使用默认配置
./ai-benchtest

# 使用指定配置文件
./ai-benchtest -config custom.yaml

# 查看版本
./ai-benchtest -version
```

## 配置说明

### 压测场景配置

| 场景    | 接口                          | 说明                              |
| ------- | ----------------------------- | --------------------------------- |
| `chat`  | `POST /v1/chat/completions`   | OpenAI Chat 格式，支持流式/非流式 |
| `image` | `POST /v1/images/generations` | OpenAI Images 格式                |
| `video` | `POST /v1/video/generations`  | 异步提交 + 轮询模式               |

### 关键参数

| 参数              | 说明       | 建议值                               |
| ----------------- | ---------- | ------------------------------------ |
| `concurrency`     | 并发数     | Chat: 10-50, Image: 3-10, Video: 1-5 |
| `total_requests`  | 总请求数   | 根据需要设定                         |
| `timeout_seconds` | 单请求超时 | Chat: 30-60s, Image: 60-120s         |
| `prompts`         | 提示词列表 | 随机选取发送，尽量多样化             |

## 输出

### 终端输出

实时显示每个请求的成功/失败状态和耗时，最终输出汇总报告。

### Markdown 报告

自动保存到 `reports/` 目录，包含各场景统计表格和延迟分布。

### CSV 数据

每个场景独立输出 CSV 文件，包含每条请求的详细数据，可导入 Excel 分析。

## 项目结构

```
ai-benchtest/
├── main.go                     # 入口文件
├── config.yaml                 # 配置文件
├── go.mod
├── go.sum
├── internal/
│   ├── config/config.go        # 配置加载与校验
│   ├── client/client.go        # HTTP 客户端 (API 调用封装)
│   ├── runner/runner.go        # 压测执行引擎 (并发调度)
│   └── report/report.go        # 报告生成 (终端/MD/CSV)
└── reports/                    # 报告输出目录 (自动创建)
```

## 注意事项

1. **视频压测** 涉及异步轮询，单次请求总耗时可能长达数分钟
2. 注意 API Key 的 **额度消耗**，建议先小规模测试
3. 建议在接近生产环境的网络条件下执行
4. 图像和视频模型请确认你的网关已配置对应的 channel
