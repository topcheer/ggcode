package tui

import (
	"fmt"
	"github.com/topcheer/ggcode/internal/chat"
	"strings"
)

func buildLongSessionModel(turns int) Model {
	m := newTestModel()
	m.width = 180
	m.height = 52
	for i := 0; i < turns; i++ {
		m.chatWriteUserMarkdown(fmt.Sprintf("u-%d", i), fmt.Sprintf("第 %d 轮用户请求：请检查这个模块的性能问题并给出修复方案", i))
		a := chat.NewAssistantItem(fmt.Sprintf("a-%d", i), m.chatStyles)
		a.SetText(strings.Repeat(fmt.Sprintf("这是第 %d 轮助手回复的内容，包含分析与结论。", i), 30))
		a.SetFinished()
		m.chatList.Append(a)
		m.chatStartTool(ToolStatusMsg{
			ToolID:   fmt.Sprintf("t-%d", i),
			ToolName: "read_file",
			Running:  true,
			RawArgs:  fmt.Sprintf(`{"path":"/some/long/path/to/file/number/%d.go"}`, i),
		})
		m.chatFinishTool(ToolStatusMsg{
			ToolID:   fmt.Sprintf("t-%d", i),
			ToolName: "read_file",
			Running:  false,
			Result:   strings.Repeat("file content line\n", 120),
		})
	}
	return m
}
