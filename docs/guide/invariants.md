# Declarative Behavior Invariants (.ggcode/invariants.json)

ggcode 支持在文件中声明**行为不变式**（behavior invariants），运行时在每次工具调用前做**确定性断言**。与提示级约束（概率性，可能被模型忽略）不同，不变式由代码强制执行，违规可直接阻断调用。

## 文件位置

| 作用域 | 路径 | 优先级 |
|--------|------|--------|
| 用户级 | `~/.ggcode/invariants.json` | 低 |
| 项目级 | `<项目根>/.ggcode/invariants.json` | 高（同 `id` 覆盖用户级） |

文件不存在时引擎完全惰性，行为零变化（默认状态）。

## 格式

```json
{
  "invariants": [
    {
      "id": "no-delete-env",
      "on_tools": ["file_ops"],
      "op": "delete",
      "path_glob": "**/.env*",
      "mode": "block",
      "message": "never delete env files"
    },
    {
      "id": "only-own-products",
      "on_tools": ["file_ops"],
      "op": "delete",
      "created_by_run": true,
      "mode": "block",
      "message": "only delete files this run created"
    }
  ]
}
```

### 字段

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | string | 唯一标识（必填）；出现在违规消息与审计条目中 |
| `on_tools` | []string | 工具名，支持首/尾 `*` 通配（`file_*`、`*_file`）；空 = 所有工具 |
| `op` | string | 操作类别谓词：`delete` / `write` / `mkdir` / `move` / `exec`；空 = 任意 |
| `path_glob` | string | 目标路径 glob，支持 `**` 跨目录与裸名（`.env` 匹配任意目录下的 `.env`）；空 = 任意目标 |
| `created_by_run` | bool | 要求谓词：`true` = 目标必须是本次运行产出（写入过）的文件；`false` = 必须不是 |
| `mode` | string | `block`（拒绝调用）或 `warn`（放行但追加警示）；未知值安全降级为 `warn` |
| `message` | string | 违规时展示给 agent 的说明 |

所有谓词**合取**（同时满足才算匹配）；`created_by_run` 是例外——它是要求谓词，不满足即违规。

### 匹配的工具与目标

- 目标路径提取：`write_file`/`edit_file`/`multi_edit_file` 的 `file_path`、`file_ops` 各操作的 `source`/`destination`、`batch_replace` 的 `files[0]`
- op 分类：文件写工具=`write`；`file_ops` 按操作类型=`delete`/`mkdir`/`move`；`run_command`/`start_command` 等=`exec`；只读工具不参与
- run 产出登记：每次成功的写类调用自动登记目标路径，供 `created_by_run` 比对

## 审计集成

开启 `GGCODE_AUDIT_LEDGER` 时，block 级拒绝以 `invalid` 状态入账，条目携带 `invariant_id` 字段，可通过审计链追溯是哪条不变式拒绝了哪个调用。

## 覆盖范围

不变式在 `executeTool` 咽喉点强制执行，覆盖主会话、并行工具批、后台命令、workflow 步骤；子代理与 A2A 每任务代理会继承工作目录并从同一份 `invariants.json` 加载同一套规则——远程派发的任务在本机执行时，同样受项目声明的 block/warn 约束（与 ClawGuard 式"每次工具调用边界确定性拦截"对齐）。

## 审计报告（读取审计链）

审计链不只可验证，还可事后重构为人类可读报告：

```
GGCODE_AUDIT_LEDGER=/path/to/audit.jsonl ggcode   # 会话期间写入审计链
ggcode audit report --path /path/to/audit.jsonl   # 事后重构该 run
```

`audit report` 输出：哈希链验证状态（篡改证据前置显示）、人工审批时间线（approved/user_denied/ask_timeout）、策略拒绝计数（`policy_denied`：用户配置的 deny 规则生效——区别于人工拒绝，规则生效事件同样入账本）、不变式拒绝计数（`invariant_id`）、A2A 远程任务归因（peer/task）、每工具活动直方图、错误聚类（路径/文件名/数字归一化后同形状错误合并计数）。可选 `--session` 只看单个会话；`--files f1,f2` 传入本次变更文件后追加 blast-radius 审查深度提示（`copy` < `code` < `critical`，涉及迁移/鉴权/基础设施/CI/密钥的变更标记为 critical）。

## 审计可视化（audit viz）

`ggcode audit viz` 从审计链生成**自包含离线 HTML 决策时间线**（零外链资产）：链验证横幅（篡改/截断时红色降级——绝不静默展示不可信链）、汇总卡片（条目/带 rationale 条数/错误/gate 拒绝/工具数）、可过滤时间线（按状态/工具/文本，vanilla JS 零依赖；状态配色：ok/approved 绿、错误红、gate/denied 橙、ask_timeout 紫、cancelled 灰）。

```
ggcode audit viz --path audit.jsonl -o ggaudit.html   # 生成并自动打开
ggcode audit viz --session <id> --max-entries 500 --no-open
```

每条展示 seq/时间/工具/状态徽标/时长/session/invariant/peer+task 归因、`why:`（arg_rationale，#5476 入账的决策理由）与 `err:`。**安全**：rationale/err 为模型派生文本，渲染全程 `html.EscapeString`；无客户端数据注入面；链验证失败时横幅降级提示"视为不可信"。依据：AgentGUI（arXiv:2607.26300）轨迹可视化定位快 38%；arXiv:2611.13254 失败 run 反证 88% 无人消费——可视化呈现是可靠性短板的最后一公里。

## 设计边界

- 引擎是**确定性护栏**，不替代权限系统（permission）或会话拒绝规则（[session refusal rules](session-refusal-rules.md)）
- 坏 JSON 文件降级为该作用域无规则（另一作用域不受影响），不会阻断会话
- 与 AgentSpec（arXiv 2505.04447）的声明式 spec + 确定性运行时监视器思路对齐

## Workflow Spec（有状态工作流规范）

不变式引擎是无状态的**单调用**规则；`workflow-spec.json` 补上**有状态的步骤层**（r26，Lean4Agent 启发）：声明步骤顺序（前置条件）、产物锚定（哪个文件证明步骤发生过）与收尾核对。

```json
{
  "steps": [
    {"id": "write-tests", "artifact_glob": "internal/**/*_test.go"},
    {"id": "run-tests", "requires": ["write-tests"], "mode": "warn", "on_commands": ["go test*"]},
    {"id": "release", "requires": ["run-tests"], "mode": "block", "on_commands": ["git push*", "git tag*"]}
  ]
}
```

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | string | 步骤标识（唯一） |
| `artifact_glob` | string | 产物路径 glob；本 run 内任一写类调用产出匹配路径即视为**完成** |
| `on_commands` | []string | 命令 glob（`git push*` 前缀 / `*test*` 包含 / 精确）；空 = 仅产物节点，不拦命令 |
| `requires` | []string | 前置步骤 id 列表，须全部完成才放行 `on_commands` 匹配的命令 |
| `mode` | string | `block`（默认，拒绝调用）或 `warn`（放行但追加反例警示） |
| `message` | string | 违规时附加说明 |

行为：

- **前置门**：执行匹配某步骤 `on_commands` 的 `run_command` 时检查 `requires`；未满足则 block/warn，消息含**反例步**（"release 需要 run-tests，但尚无产物匹配 ..."）
- **产物锚定完成**：写类调用成功后按 `artifact_glob` 自动登记完成——不信任口头"这步做完了"
- **收尾核对**：agent 声明任务完成前，未产生产物的声明步骤会被列出并要求核实（与 fulfillment gate 同点注入）
- 双作用域合并（`~/.ggcode/` + 项目 `.ggcode/`）、坏 JSON 降级惰性、无文件零行为变化——均与不变式一致
- block 级拒绝以 `workflow:<step_id>` 作为 `invariant_id` 入审计链

纯门控节点（无 `artifact_glob`，如上例 `run-tests`）永不单独"完成"——它只作为被依赖方时要求配 `artifact_glob`，或仅用于把警示挂在命令前。定理证明级形式验证（Lean/TLA+）不在本层范围。
