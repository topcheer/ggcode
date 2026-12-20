# Tool Macros（工具宏）

> sa-148 · Tool Composition · 对标 ACE（arXiv:2510.04618）学习闭环的"可调用资产"缺口

## 问题

重复型多步只读操作（如发版前检查：`git_status` + `git_log` + 版本文件 `grep`）每次都要 LLM 重新展开逐个调用，或者用户手写 skill markdown。策略 playbook 学到了成功序列却只注入提示词，无法物化为可重放资产——**学与用之间断链**。

## 方案

`macro` builtin：把一段只读工具调用序列**录制一次**，之后**一行调用重放**。

### 动作

| action | 参数 | 说明 |
|---|---|---|
| `define` | `name`, `description`, `steps:[{tool, args}]` | 持久化宏（同名覆盖）。steps 1–8 步；args 支持 `{{1}}`..`{{9}}` 位置占位符 |
| `run` | `name`, `args:[...]` | 替换占位符后按序执行，遇错中止 |
| `list` / `get` / `delete` | `name` | 管理已存宏 |

存储：`.ggcode/macros.json`（工作区共享，cmd_snippet 同款惯例；损坏自动隔离 fail-open）。

### 示例

```json
{"action":"define","name":"release-preflight","description":"发版前检查","steps":[
  {"tool":"git_status"},
  {"tool":"git_log","args":{"count":3}},
  {"tool":"grep","args":{"pattern":"versionName","glob":"*.gradle"}}
]}
```

```json
{"action":"run","name":"release-preflight"}
```

## 安全模型

- 宏只能组合**只读工具**（与 `code_execution` 的只读白名单同源：`internal/tool/code_execution.go` 的 `sandboxToolGroups`，覆盖文件/git/LSP/代码情报/记忆与召回/后台命令/定时与任务/agent 与团队/MCP/运行时/网络 共 70 余个只读工具；action 型工具因含写动作一律不入列）。`edit_file`/`run_command` 等写操作在 define 时即被拒绝——写操作永远走正常逐调用审批（含 diff 预览），宏无法旁路权限。注意 `code_execution` 自 2026-11-30 起在只读白名单之外**单独**放开了 `run_command`（超时钳到 25 s、每次最多 20 条，见其工具描述），自 2026-12-20 起同样单独放开了 `lanchat`（list / history / receipt / pending / send / broadcast 全部动作，每次运行最多 10 条，见 `sandboxSideEffectTools`）；这两条放开的边界只在沙箱内，`define_tool` / 宏的步骤白名单仍不含它们。白名单与 `code_execution` 的工具描述由同一份分组生成，沙箱内可用 `tools.names()` / `tools.describe(name)` 自查
- 宏不能调用宏（`macro` 不在只读集），递归结构上不可能
- 占位符替换做 JSON 转义，注入值无法逃出字符串字面量
- 输出预算：单步 2KB / 总量 16KB 截断

## 与 playbook 联动

策略 playbook 中某模式命中 ≥3 次后，系统提示会提示模型"该序列可用 macro 固化"——把 ACE 式学习闭环到可执行资产。

## 相关

- [command-snippets.md](command-snippets.md) — shell 命令复用（宏组合的是**工具调用**，snippet 复用的是**shell 命令**）
- [code_execution](../design/) — 即时 JS 沙箱批量调用（每次写代码；宏是命名持久资产）

## 步骤输出引用（Step Output References）

宏工具步骤间可传递数据：`{{steps[N].key}}` 将第 N 步的输出注入后续步骤参数。

- `key` 支持 JSON 字段（点路径，如 `items.0.name`）；`raw` 取整段文本
- **仅可后向引用**（N < 当前步）：define 时静态拒绝前向/自引用，杜绝环
- 引用键不存在时 call 失败并报 `unresolvable step reference`（显式失败优于静默空值）

示例：

```json
{"action":"define","name":"find_then_read","description":"定位后读取",
 "steps":[
  {"tool":"search_files","args":{"pattern":"{{symbol}}"}},
  {"tool":"read_file","args":{"path":"{{steps[0].path}}"}}
 ]}
```
