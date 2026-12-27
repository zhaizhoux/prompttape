# prompttape

**零外部依赖的声明式 Agent 工具轨迹与提示词回归评测运行器 —— 12 项确定性评分器、A/B 回归对比门禁、JUnit XML 与 GitHub PR Markdown 报告，单 5MB Go 二进制开箱即用。**

## 核心特性

- **12 项零 LLM 成本确定性评分器**：覆盖 `contains`、`not_contains`、`regex`、`json_valid`、`json_required_keys`、`tool_called`、`tool_not_called`、`tool_sequence`、`tool_args_contains`、`max_latency_ms`、`max_tokens` 与 `no_secret_leak`。
- **多目标接入**：支持 OpenAI 兼容接口（可无缝组合 `chatshim` / `llmcassette`）、本地脚本/CLI Agent（`exec`）与离线 `mock` 夹具。
- **A/B 回归门禁（`prompttape compare`）**：对比两份报告的通过率、退化项、成本与延迟，出现退化自动返回退出码 1。

```bash
go install github.com/zhaizhoux/prompttape/cmd/prompttape@latest
prompttape demo
```

## 开源协议

MIT License
