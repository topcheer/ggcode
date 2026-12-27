package im

import (
	"fmt"
	"strings"
)

func FormatApprovalRequest(lang ToolLanguage, toolName, rawArgs string) string {
	present := DescribeTool(lang, toolName, rawArgs)
	detail := FormatToolInline(present.DisplayName, present.Detail)
	switch lang {
	case ToolLangZhCN:
		return fmt.Sprintf("🔒 需要审批: %s\n\n回复 y 允许 · a 总是允许 · n 拒绝", detail)
	default:
		return fmt.Sprintf("🔒 Approval required: %s\n\nReply y allow · a always allow · n deny", detail)
	}
}

func FormatApprovalResult(lang ToolLanguage, toolName, decision string) string {
	present := DescribeTool(lang, toolName, "")
	detail := FormatToolInline(present.DisplayName, present.Detail)
	switch lang {
	case ToolLangZhCN:
		switch decision {
		case "allow":
			return fmt.Sprintf("✅ 已允许: %s", detail)
		case "always":
			return fmt.Sprintf("✅ 已总是允许: %s", detail)
		case "deny":
			return fmt.Sprintf("❌ 已拒绝: %s", detail)
		}
	default:
		switch decision {
		case "allow":
			return fmt.Sprintf("✅ Allowed: %s", detail)
		case "always":
			return fmt.Sprintf("✅ Always allowed: %s", detail)
		case "deny":
			return fmt.Sprintf("❌ Denied: %s", detail)
		}
	}
	return ""
}

// RoomApprovalPrompt is what FormatRoomApprovalRequest renders: the agent as
// the roster shows it, the approval's number, the tool call, and - when
// several wait - every pending approval for the listing.
type RoomApprovalPrompt struct {
	Label    string
	Number   int
	ToolName string
	RawArgs  string
	Pending  []RoomApprovalInfo
}

// FormatRoomApprovalRequest is FormatApprovalRequest for a fleet (peer-agents
// US9): the header names the agent ("alice_dev · dev") and the request's
// number among the pending ones, and the reply is that number - allow - or
// "a N" / "n N" for always / deny. With several pending the prompt ends with
// their listing so one reply can name any of them.
func FormatRoomApprovalRequest(lang ToolLanguage, p RoomApprovalPrompt) string {
	present := DescribeTool(lang, p.ToolName, p.RawArgs)
	detail := FormatToolInline(present.DisplayName, present.Detail)
	var b strings.Builder
	if lang == ToolLangZhCN {
		fmt.Fprintf(&b, "🔒 需要审批 · %s · #%d\n\n   %s\n\n回复 %d 允许 · a %d 总是允许 · n %d 拒绝", p.Label, p.Number, detail, p.Number, p.Number, p.Number)
	} else {
		fmt.Fprintf(&b, "🔒 Approval required · %s · #%d\n\n   %s\n\nReply %d allow · a %d always allow · n %d deny", p.Label, p.Number, detail, p.Number, p.Number, p.Number)
	}
	if len(p.Pending) > 1 {
		b.WriteByte('\n')
		if lang == ToolLangZhCN {
			b.WriteString("待审批：")
		} else {
			b.WriteString("Pending: ")
		}
		for i, a := range p.Pending {
			if i > 0 {
				b.WriteString(" · ")
			}
			fmt.Fprintf(&b, "#%d %s", a.Number, a.Agent)
		}
	}
	return b.String()
}

// FormatRoomApprovalResult is FormatApprovalResult naming the agent that asked.
func FormatRoomApprovalResult(lang ToolLanguage, agent, toolName, decision string) string {
	msg := FormatApprovalResult(lang, toolName, decision)
	if msg == "" || strings.TrimSpace(agent) == "" {
		return msg
	}
	return msg + " — " + agent
}
