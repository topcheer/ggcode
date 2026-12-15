package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/runeval"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

// openTUIDiagnostic dispatches /evidence, /why, /refusals, /traj,
// /export-training and /runreport to the same agent helpers used by the
// legacy Bubble Tea TUI.
func openTUIDiagnostic(ag *agent.Agent, backend *tui2.AgentBackend, store session.Store, workingDir, kind, arg string) (string, error) {
	if ag == nil {
		return "", fmt.Errorf("agent unavailable")
	}
	switch kind {
	case "evidence":
		out := agent.FormatCitations(agent.EvidenceCitations(ag.Messages()))
		if out == "" {
			return "No evidence citations found in the last answer.", nil
		}
		return out, nil
	case "why":
		parts := []string{"/why"}
		if f := strings.Fields(arg); len(f) > 0 {
			parts = append(parts, f...)
		}
		out := agent.ExplainDecisions(ag.Messages(), agent.WhyCountArg(parts))
		if out == "" {
			return "No recent decisions to explain yet.", nil
		}
		return out, nil
	case "refusals":
		fields := strings.Fields(arg)
		if len(fields) > 0 {
			switch strings.ToLower(fields[0]) {
			case "clear":
				ag.ClearRefusals()
				return "Refusal ledger cleared.", nil
			case "forget", "remove", "delete", "rm":
				if len(fields) < 2 {
					return "", fmt.Errorf("usage: /refusals forget <n> (n = index from /refusals)")
				}
				n, err := strconv.Atoi(fields[1])
				if err != nil {
					return "", fmt.Errorf("usage: /refusals forget <n> (n must be a number from /refusals)")
				}
				if ex := ag.ForgetRefusal(n); ex != "" {
					return fmt.Sprintf("Forgot refusal #%d: %q", n, ex), nil
				}
				return fmt.Sprintf("No refusal #%d - run /refusals to list entries.", n), nil
			}
		}
		return ag.RefusalSummary(), nil
	case "traj":
		fields := strings.Fields(arg)
		sub := "list"
		if len(fields) > 0 {
			sub = strings.ToLower(fields[0])
		}
		switch sub {
		case "clear", "purge":
			if len(fields) >= 2 && strings.EqualFold(fields[1], "global") {
				if err := agent.TrajClearGlobalLearnings(); err != nil {
					return "", err
				}
				return "Global trajectory learnings cleared.", nil
			}
			if err := agent.TrajClearLearnings(workingDir); err != nil {
				return "", err
			}
			out := "Workspace trajectory learnings cleared."
			if n, err := agent.TrajGlobalRemaining(); err == nil && n > 0 {
				out += fmt.Sprintf(" (%d global learning(s) remain; use /traj clear global to remove them)", n)
			}
			return out, nil
		case "list", "":
			views := agent.TrajListLearnings(workingDir)
			if len(views) == 0 {
				return "No trajectory learnings yet.", nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Trajectory learnings (%d):\n", len(views))
			for i, v := range views {
				marker := " "
				if v.General {
					marker = "g"
				}
				insight := []rune(v.Insight)
				if len(insight) > 80 {
					insight = append(insight[:80], []rune("...")...)
				}
				fmt.Fprintf(&b, "%s %2d. [%s] %s (conf %.2f, x%d)\n", marker, i+1, v.Type, string(insight), v.Confidence, v.Reinforced+1)
			}
			return strings.TrimRight(b.String(), "\n"), nil
		case "export":
			out := agent.TrajGlobalStorePath()
			if len(fields) >= 2 {
				out = strings.TrimSpace(fields[1])
			}
			if out == "" {
				return "", fmt.Errorf("no export path available")
			}
			n, err := agent.TrajExportLearnings(workingDir, out)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Exported %d trajectory learning(s) to %s", n, out), nil
		case "import":
			in := agent.TrajGlobalStorePath()
			if len(fields) >= 2 {
				in = strings.TrimSpace(fields[1])
			}
			if in == "" {
				return "", fmt.Errorf("no import path available")
			}
			n, err := agent.TrajMergeInto(workingDir, in)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Imported %d trajectory learning(s) from %s", n, in), nil
		default:
			return "Usage: /traj [list | clear [global] | export [path] | import [path]]", nil
		}
	case "export-training":
		msgs := ag.Messages()
		if len(msgs) == 0 {
			return "No messages to export.", nil
		}
		n, err := agent.ExportSessionTrainingSample(workingDir, "(tui manual export)", msgs)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Exported %d training sample(s).", n), nil
	case "runreport":
		fields := strings.Fields(arg)
		if len(fields) > 0 && (fields[0] == "all" || fields[0] == "-a" || fields[0] == "--all") {
			return openTUIRunReportAll(store), nil
		}
		var msgs []provider.Message
		if ag != nil {
			msgs = ag.Messages()
		}
		if len(msgs) == 0 && backend != nil {
			if ses := backend.Session(); ses != nil {
				msgs = ses.Messages
			}
		}
		if len(msgs) == 0 {
			return "No messages to evaluate yet.", nil
		}
		var usage []runeval.UsageSample
		if backend != nil {
			if ses := backend.Session(); ses != nil {
				for _, e := range ses.UsageHistory {
					usage = append(usage, runeval.UsageSample{Source: e.Source, Usage: e.Usage})
				}
			}
		}
		return runeval.Render(runeval.EvaluateWithCoordination(msgs, usage, runeval.CoordEventsFromMessages(msgs))), nil
	}
	return "", fmt.Errorf("unknown diagnostic %q", kind)
}

func openTUIRunReportAll(store session.Store) string {
	js, ok := store.(*session.JSONLStore)
	if !ok {
		return "Cross-session report requires a JSONL session store."
	}
	list, err := js.List()
	if err != nil {
		return fmt.Sprintf("Failed to list sessions: %v", err)
	}
	if len(list) > 50 {
		list = list[:50]
	}
	reports := make([]runeval.SessionReport, 0, len(list))
	for _, meta := range list {
		full, err := js.Load(meta.ID)
		if err != nil || full == nil || len(full.Messages) == 0 {
			reports = append(reports, runeval.SessionReport{ID: meta.ID, Title: meta.Title})
			continue
		}
		usage := make([]runeval.UsageSample, 0, len(full.UsageHistory))
		for _, e := range full.UsageHistory {
			usage = append(usage, runeval.UsageSample{Source: e.Source, Usage: e.Usage})
		}
		reports = append(reports, runeval.SessionReport{
			ID: meta.ID, Title: meta.Title,
			Report: runeval.EvaluateWithCoordination(full.Messages, usage, runeval.CoordEventsFromMessages(full.Messages)),
		})
	}
	return runeval.RenderAggregate(runeval.Aggregate(reports))
}
