# tui2 前端及请求构建链路的 LLM prefix 稳定性审计(2026-12-21)

审计基线:`main@7ea0d4566`(PR #6157 合入后)。修复 PR:#6159(分支 `tui2-prefix-stability-test`)。

## 1. 结论

以 `docs/design/prompt-prefix-cache.md` 的不变量为准绳,把 tui2 的请求链路
(`internal/tui2` → `internal/agent` → `internal/context` → `internal/provider`)逐段读完,并用一个端到端测试把
provider 实际收到的 payload(逐条消息 JSON + tools 数组)钉住:

- **消息列表本身是 append-only 的,系统头只有一个写者**。tui2 的 UI 状态(侧栏、Agents 面板、子代理通知、终端 resize、图片去重/驱逐、导出)都不会进入请求;`TurnRequest` 只带 prompt 与回调,没有逐轮变化的模型/语言/模式字段。这部分是健康的。
- **真正破坏缓存的是 tools 数组、请求参数和"重载保真度"**,其中一条是硬性的、和前端无关、命中率接近 0 的问题:
  `delegate` 工具的描述按 Go map 顺序列出 ACP agent,只要装了 ≥2 个外部 agent,几乎每次 run 的 tools 数组都不同,而 tools 数组位于缓存前缀的最头部——一次改动就是整段 miss。本机装了 9 个 ACP agent,两次 run 字节相同的概率约为 1/9!。
- tui2 相对 legacy TUI 缺失的几处接线(用户回合无 `Origin`、未接 compaction checkpoint、图片回退留下被拒回合)会让**重载后的上下文与 live 不一致**(重复的 "continue" 被折叠、整个未压缩 transcript 回放、被拒图片反复重发),每次重启/切换会话都是一次性全量 miss,并且伴随上下文膨胀或重复请求失败。
- 其余(usage hints 挂在工具描述上、MCP 重连、自适应 reasoning_effort、tool_search 激活)是事件驱动或设计内的例外,逐条列出并给出建议,本次不改。

所有确认的回归都已在 #6159 修复,每项都有先失败后通过的回归测试;负向验证(把修复撤回后测试确实失败)已逐项做过。

## 2. 审计方法

1. 三条并行只读审计:
   - 请求组装路径的逐轮可变性(系统头 / 历史 / 请求参数);
   - tools 数组与 provider 请求参数的确定性;
   - 历史消息完整性、重载路径与 2026-12-19~21 合并批次(#6147–#6157)的 prefix 风险。
2. 对每条 finding 回到源码核对(file:line),区分"每轮必变"、"事件驱动"、"一次性"与"设计内例外"。
3. 端到端测试 `internal/tui2/prefix_stability_test.go`:真实 `AgentBackend` + 录制 provider,跨多个回合、工具往返、图片回合与 UI 操作,断言 tools 数组逐字节相同、消息列表逐条为前缀、system 角色只出现在 index 0。

## 3. 发现清单(按严重度)

### P0 — `delegate` 工具描述顺序来自 map 迭代(tools 数组逐 run 变化)

- 证据:`internal/acpclient/manager.go` `Available()` 直接返回 `acpgo.ClientManager.Available()`(`client_manager.go:98-106`,`for name := range m.discoveries`);`internal/tool/delegate.go` `Description()` 按该顺序逐个输出 `- **name** (title): desc`,而 `Parameters()` 却做了 `sort.Strings`。
- 影响:tools 数组在缓存前缀最前面(设计文档 2026-12-07 的实测:追加/重排一个 tool 定义 → `cached_tokens` 从 12672 掉到 0)。n 个 agent 时两次 run 字节相同的概率为 1/n!。
- 复现:`TestDelegateToolDefinitionIsDeterministic` 用 4 个 agent 的 mock registry,修复前第 1 次迭代即报 "tools array changed between ToDefinitions calls"。
- 修复:包装层 `Available()` 排序;`Description()` 再排一次(双保险)。与前端无关,legacy TUI / daemon / ACP 同样受益。

### P1 — tui2 用户回合不带 `Origin:"human"`(重载折叠重复提示、会话规则永不记录)

- 证据:`AgentBackend.RunTurn` 调 `RunStream/RunStreamWithContent` 时未传 origin(legacy `internal/tui/submit.go:510`、webui `server_websocket.go:466`、IM `daemon_bridge.go:1066`、ACP 都传 `agent.OriginHuman`)。`internal/session/store.go:886` `dedupeUserMsgs` 对非 human 的重复 user 消息去重;`internal/agent/run_stream_setup.go:109` `rulesWritableForRun = userOrigin == OriginHuman && ...`,因此 tui2 下 `RulesMayChange()` 永远为 false(tui2 甚至在 `slash.go:522`、`leader_inbox_notify.go:126`、`subagent_notify.go:122` 接了 `InhibitNextRefusalRuleWrite`,说明本意是"普通回合 = 用户原话")。
- 影响:会话重载时重复的 "continue"/"yes" 只剩一条(live ≠ 重载,一次性 miss + 语义丢失);用户原话中的禁令永远不会被自动记录为会话规则;`agentruntime/handoff.go:70` 按 `Origin=="human"` 找用户消息也会漏掉。
- 修复:`TurnRequest.Origin`(`backend.go:167`);`Shell.startTurn` = 用户原话,`startTurnAs(..., "")` 供机器写入的 idle digest 使用(`shell.go:3599`);`runUserTurn` 透传(`backend_agent.go:508`)。发送侧副本不含 origin(`message_validation.go:78`),模型 payload 字节不变。
- 测试:`TestShellUserTurnsCarryHumanOriginAndSurviveReload`(含 JSONL 往返重载)。

### P1 — tui2 未接 compaction checkpoint;`/compact` 摘要不落盘(重载回放整份 transcript)

- 证据:`SetCheckpointHandler` 只在 `cmd/ggcode/daemon.go:549`、`internal/tui/repl.go:1544`、acp 接线;tui2 只接了 `SetPersistHandler`。`context.Manager.Summarize`(手动 `/compact`,legacy 与 tui2 共用)替换消息列表但不调 `onPersist`,而 `ApplyCompactResult` 会(`manager.go:967-971`)。加载器 `store.go:1192-1233` 找不到 summary 消息就回退到全量消息。
- 影响:重启/切换会话后恢复的是压缩前的完整 transcript:与 live 前缀不同(全量 miss)、体积可能立即再次触发压缩(又是一次 miss + 一次摘要调用)。
- 修复:`NewAgentBackend` 接 `SetCheckpointHandler(b.saveCheckpoint)`(`backend_agent.go:92/102`);`Summarize` 持久化 summary(+state)(`manager.go:1231-1243`);`CompactContext` 后 `SaveCheckpointWithLastMsgID("")`(`backend_agent.go:403`)。
- 测试:`TestBackendCompactRecordsCheckpointAndRestoresCompactedContext`(8 回合 → `/compact` → `store.Load` 得到以摘要开头的 ContextMessages,`CheckpointTokens` 等于压缩后 token 数)。
- 残留(所有前端共有,未改):加载器只恢复 `[summary] + 压缩后新增消息`,live 中逐字保留的 recent tail 在重载后不在上下文里(它只存在于摘要中)。要做到字节级还原需要写带 `CheckpointMessages` 的 checkpoint 记录(加载器已支持该格式,`store.go:1067-1075`),建议作为后续项。

### P1 — 图片回退不移除被拒回合(被拒图片反复重发 + 重复用户回合)

- 证据:`RunStreamWithContent` 在 D1 阶段就把含图片的 user turn 追加进上下文(`run_stream_setup.go:88`);400 后 tui2 直接 `RunStream(prompt)` 再追加一条文本 turn,原图片回合留在历史里。`RemoveLastUserMessage` 之前没有任何调用方。
- 影响:之后的每个请求都带着被拒图片 → 再次 400 → 再回退,历史里堆积重复 user turn;每轮多付一次失败请求。
- 修复:回退前 `b.ag.RemoveLastUserMessage()`(`backend_agent.go:494`)。
- 测试:`TestShellImageFallbackDropsRejectedTurn`(录制 provider 对含图片请求返回 400):重试请求与下一轮都不含图片块,"describe this" 恰好出现一次,前缀 append-only。

### P2 — `prompt_cache_key` 在 provider 替换后丢失、被 Fallback 吞掉

- 证据:唯一写点 `agent.go` `SetSessionID` 只作用于当时的 provider;`ApplyProviderToAgent`(/model 切换、会话 provider 切换)不重设;`FallbackProvider` 转发 `SetSessionID/SetReasoningEffort/...` 但不转发 `SetPromptCacheKey`。
- 影响:不是前缀改写,而是粘性路由丢失(hit 率下降),且切换后保持"一致地没有 key"。
- 修复:`Agent.SetProvider` 重绑(`agent.go:887-895`);`FallbackProvider.SetPromptCacheKey/PromptCacheKey`(`fallback.go:544-560`)。测试:`TestSetProviderKeepsSessionPromptCacheKey`、`TestFallbackProviderForwardsPromptCacheKey`。

### P2 — 系统头里的持久团队提示带分钟级时间戳

- 证据:`agentruntime/prompt.go:256` `t.LastActive.Format("2006-01-02 15:04")`。系统头在 skills 变更、`save_memory`、设置变更时重建(`root.go:898-910`);字节相同时写者是短路的,但团队一有活动,重建出的 head 就变了 → 全量 miss。
- 修复:日期精度(`prompt.go:259`)。

### P2 — MCP sampling 的 sampling override 写在共享 provider 上(竞态泄漏 temperature/stop/max_tokens)

- 证据:`mcp_sampling.go:141-156` 在 agent 自己的 provider 实例上 `SetSamplingOverride`,只用 `samplingMaxTokensMu` 串行化 sampling 调用;子代理/teammate 共用同一 provider 对象,窗口期内构造的请求会带上这些参数(`openai.go:185-218`)。
- 修复:采样调用改用 `CloneProviderWithModel` 的按次副本(`mcp_sampling.go:75-83`),不实现 Clone 的 provider 维持原 set/restore 行为。测试:`TestMCPSamplingOverrideStaysOnTheCallCopy`。

## 4. 已核实安全(不改)

- tui2 → agent 只有一条写入路径 `RunTurn`;UI transcript(`SetMessages`)、隐藏工具过滤、图片去重/驱逐、导出、`ResetAgents` 都不到达 provider 消息列表。
- 系统头单写者(`UpdateFirstSystemMessage`,字节相同即短路);MCP TOC 段确定性排序;keyed instructions 只在变更时插 announce 行(两次一次性 miss,设计内)。
- 用户回合的易变 tail(#5807)随新 user turn 追加,不改前缀;env-drift、turn-impact、correction/sentiment 反馈都走 tail。
- `MicrocompactIfOverThreshold` 为 no-op;`compact_context` 不做机械折叠;`ReconcileToolCalls`/孤儿 tool_result 删除/PTL 截断是设计内例外,只在需要时改动。
- tools 数组:注册表按名排序、`injectArgRationaleSchema` 走 `map`+`json.Marshal`(键有序)、tool_search 激活集合排序、MCP 描述按注册静态、`delegate.Parameters()` 排序;provider 序列化(`convertTools`、strict schema、Anthropic/Gemini/Responses)对同一输入确定。
- 请求参数:adaptive `reasoning_effort`(dwell 3、每 run ≤2 次,error-recovery 例外)与 model cascade 是设计内分区;Anthropic `effortCarrier` 在生产中未启用。
- 合并批次 #6147–#6157:leader-inbox / sub-agent idle 唤醒以 user 角色追加摘要回合(tail,一次性)、`SetSession`/`ResetAgents`/usage 记账不碰消息;与 #6147/#6149 的改动在 main 上共存无回归(全量 tui2 测试通过)。

## 5. 残留风险与建议(本次未改)

| 项 | 位置 | 性质 | 建议 |
|---|---|---|---|
| usage hints 挂在工具描述上 | `internal/agent/tool_usage_hints.go:162-187`,`run_stream_setup.go:143-150` | 事件驱动:命中正则(`:75`,范围很宽)的普通参数错误 → 下一 run 该工具描述变长(全量 miss),下一次成功后再变短(再 miss) | 把 hints 挪到 turn-context tail(与 #5807 同一位置)或会话内粘滞不删除;代价是模型看到 hints 的位置变化,需要单独评估 |
| MCP server 连接/重连/list_changed | `plugin/mcp_loader.go:285-383, 415-551` | 每次事件改 tools 数组(tool-search 开启时还会改 head 的 TOC,两次 miss);不稳定的服务器会反复触发 | 运维层面稳定 MCP;可考虑把重连的注册合并到一个 debounce 窗口 |
| 自适应 effort / 子代理共享 provider | `adaptive_effort.go:276-311`,`subsystems.go:160-166` | 设计内;但 `setReasoningEffortInternal` 改的是共享实例,窗口期内子代理请求会带切换后的 effort | 子代理用 `CloneWithModel` 副本(与 sampling 修复同思路) |
| 压缩后重载丢 recent tail | `session/store.go:1192-1233` | 所有前端共有;一次性 miss + 内容只在摘要里 | 写带 `CheckpointMessages` 的 checkpoint 记录以字节级还原 |
| keyed instructions announce 行 | `keyed_instructions.go:272-283` | 每次 keyed 变更两次一次性 miss(设计内) | 无 |
| Moonshot/Kimi `$ref` 展开 | `moonshot_schema.go:145-196` | 仅 >8000 节点且含 `$ref` 的 schema,map 顺序决定哪些节点回退 | 条件极低;如遇到再按确定顺序分配预算 |
| >200 条消息的会话重载 | `store.go:193, 880-956` | 重载时 cap 尾部并在 index 0 加截断说明 | 一次性;属设计 |

## 6. 修复落地与验证

- PR #6159(`tui2-prefix-stability-test` → main),19 个文件,+714/−20:
  - `internal/acpclient/manager.go`、`internal/tool/delegate.go`(P0)
  - `internal/tui2/backend.go`、`backend_agent.go`、`shell.go`、`leader_inbox_notify.go`、`subagent_notify.go`(P1 origin / 图片回退 / checkpoint 接线)
  - `internal/context/manager.go`(`Summarize` 持久化摘要)
  - `internal/agent/agent.go`、`internal/provider/fallback.go`(P2 cache key)
  - `internal/agentruntime/prompt.go`、`mcp_sampling.go`(P2)
  - 测试:`internal/tui2/prefix_stability_test.go`(端到端 payload)、`backend_origin_test.go`、`internal/tool/delegate_order_test.go`、`internal/agent/prompt_cache_key_setprovider_test.go`、`internal/provider/fallback_cache_key_test.go`、`internal/agentruntime/regressions_sampling_isolation_test.go` (section `from zz_sampling_isolation_test.go`)
  - 文档:`docs/design/prompt-prefix-cache.md` 新增 "Determinism gaps closed by the 2026-12-21 audit"
- 本地验证:`go build -tags goolm ./...`;`go vet` 全部改动包;`go test ./internal/{agent,tui2,tool,context,provider,agentruntime}` 全绿;负向验证逐项确认(撤回修复 → 对应测试失败)。
