package context

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
)

const (
	pccMaxBlocks        = 4
	pccMinPayloadTokens = 12000
)

// splitPayloadUnits cuts the payload at message boundaries: a line that is
// exactly "[role]" starts a new unit. The first unit (the verbatim user
// requests preamble) keeps its own unit.
func splitPayloadUnits(payload string) [][]string {
	lines := strings.Split(payload, "\n")
	units := [][]string{}
	cur := []string{}
	for _, ln := range lines {
		if strings.HasPrefix(ln, "[") && strings.HasSuffix(ln, "]") && len(cur) > 0 {
			units = append(units, cur)
			cur = []string{}
		}
		cur = append(cur, ln)
	}
	if len(cur) > 0 {
		units = append(units, cur)
	}
	return units
}

// splitPayloadBlocks splits a payload larger than targetTokens into at most
// pccMaxBlocks blocks of roughly EQUAL size, cut at message boundaries.
//
// Blocks are balanced on purpose: an earlier greedy version filled each block
// up to targetTokens and then dumped everything that was left into the last
// one, so a 60x-target payload became blocks of ~1x, ~1x, ~1x and ~57x. That
// giant block either exceeded the model's input window (prompt-too-long,
// parallel path abandoned for the even bigger single call) or dominated the
// wall time while the other three workers sat idle.
func splitPayloadBlocks(payload string, targetTokens int) []string {
	if targetTokens <= 0 || EstimateTokens(payload) <= targetTokens {
		return nil
	}
	units := splitPayloadUnits(payload)
	if len(units) <= 1 {
		return nil
	}
	unitTokens := make([]int, len(units))
	total := 0
	for i, u := range units {
		unitTokens[i] = EstimateTokens(strings.Join(u, "\n"))
		total += unitTokens[i]
	}
	n := (total + targetTokens - 1) / targetTokens
	if n > pccMaxBlocks {
		n = pccMaxBlocks
	}
	if n <= 1 {
		return nil
	}
	share := (total + n - 1) / n
	blocks := make([]string, 0, n)
	var sb strings.Builder
	acc := 0
	for i, u := range units {
		if sb.Len() > 0 && acc >= share && len(blocks) < n-1 && len(units)-i >= n-len(blocks) {
			blocks = append(blocks, sb.String())
			sb.Reset()
			acc = 0
		}
		sb.WriteString(strings.Join(u, "\n"))
		sb.WriteByte('\n')
		acc += unitTokens[i]
	}
	if sb.Len() > 0 {
		blocks = append(blocks, sb.String())
	}
	if len(blocks) <= 1 {
		return nil
	}
	return blocks
}

func pccBlockSystemPrompt(blockBudget int) string {
	return fmt.Sprintf(`You are summarizing ONE BLOCK of a longer conversation between a user and an AI coding assistant. Other blocks are being summarized in parallel; your block summary will be concatenated with the others in order, so do NOT reference content outside your block.

Your block summary must be under %d tokens. Be extremely concise.

Structure your output as bullet points (skip categories that are empty):
- Task/goal statements
- Completed & verified work (mark ✅)
- In-flight changes (file, function, what was being edited)
- Key files touched (path + 1-3 word note)
- Decisions & USER CONSTRAINTS (must preserve)
- Dead ends / failed approaches (with reason)
- Background tasks / sub-agents (IDs and purpose)
- Verbatim user requests in this block

Omit: full source code, verbose command output, tool-call mechanics.`, blockBudget)
}

// chatTextStream runs a text-only summarization request over the STREAMING
// transport and returns the concatenated text plus usage.
//
// Compaction summaries are long generations over large inputs. Several
// OpenAI-compatible gateways (bigmodel among them) reject such calls unless
// they are streamed - "streaming is required for operations that may take
// longer than 10 minutes" - and the retry layer then burns its whole 2-minute
// budget re-sending a request that can never succeed (measured: 6+ minutes
// of pure backoff before the compaction gave up). Streaming also lets the
// caller observe progress instead of staring at a spinner for minutes.
func chatTextStream(ctx context.Context, prov provider.Provider, msgs []provider.Message) (string, provider.TokenUsage, error) {
	ch, err := prov.ChatStream(ctx, msgs, nil)
	if err != nil {
		return "", provider.TokenUsage{}, err
	}
	var sb strings.Builder
	var usage provider.TokenUsage
	for ev := range ch {
		switch ev.Type {
		case provider.StreamEventText:
			sb.WriteString(ev.Text)
		case provider.StreamEventDone:
			if ev.Usage != nil {
				usage = *ev.Usage
			}
		case provider.StreamEventError:
			if ev.Error != nil {
				return "", usage, ev.Error
			}
		}
	}
	text := strings.TrimSpace(sb.String())
	if text == "" {
		return "", usage, errEmptySummary
	}
	return text, usage, nil
}

var errEmptySummary = errors.New("summarization returned empty text")

func summarizeParallel(ctx context.Context, prov provider.Provider, blocks []string, summaryTokenLimit int, onUsage func(provider.TokenUsage)) (string, bool) {
	numBlocks := len(blocks)
	blockBudget := summaryTokenLimit / numBlocks
	if blockBudget < 1 {
		blockBudget = 1
	}
	type blockResult struct {
		idx   int
		text  string
		usage provider.TokenUsage
		err   error
	}
	results := make([]blockResult, numBlocks)
	var wg sync.WaitGroup
	started := time.Now()
	for i := range blocks {
		wg.Add(1)
		idx := i
		safego.Go("ctx.pcc.block", func() {
			defer wg.Done()
			blockStart := time.Now()
			summaryMsgs := []provider.Message{
				{
					Role: "system",
					Content: []provider.ContentBlock{{
						Type: "text",
						Text: pccBlockSystemPrompt(blockBudget),
					}},
				},
				{
					Role: "user",
					Content: []provider.ContentBlock{{
						Type: "text",
						Text: fmt.Sprintf("Summarize this block (block %d of %d):\n\n%s", idx+1, numBlocks, blocks[idx]),
					}},
				},
			}
			respText, usage, err := chatTextStream(ctx, prov, summaryMsgs)
			if err != nil {
				debug.Log("ctx", "summarizeParallel: block %d/%d FAILED after %s (input~%d tokens): %v",
					idx+1, numBlocks, time.Since(blockStart).Round(time.Millisecond), EstimateTokens(blocks[idx]), err)
				results[idx] = blockResult{idx: idx, err: err}
				return
			}
			debug.Log("ctx", "summarizeParallel: block %d/%d done in %s (input~%d tokens, output %d tokens, %d chars)",
				idx+1, numBlocks, time.Since(blockStart).Round(time.Millisecond), EstimateTokens(blocks[idx]), usage.OutputTokens, len(respText))
			results[idx] = blockResult{idx: idx, text: respText, usage: usage}
		})
	}
	wg.Wait()
	debug.Log("ctx", "summarizeParallel: %d blocks finished in %s", numBlocks, time.Since(started).Round(time.Millisecond))
	var parts []string
	for _, r := range results {
		if r.err != nil {
			debug.Log("ctx", "summarizeParallel: block %d failed (%v) — falling back to sequential path", r.idx, r.err)
			return "", false
		}
		if r.text == "" {
			debug.Log("ctx", "summarizeParallel: block %d returned empty text — falling back to sequential path", r.idx)
			return "", false
		}
		parts = append(parts, r.text)
	}
	for _, r := range results {
		if (r.usage.InputTokens > 0 || r.usage.OutputTokens > 0) && onUsage != nil {
			onUsage(r.usage)
		}
	}
	joined := strings.Join(parts, "\n\n---\n\n")
	debug.Log("ctx", "summarizeParallel: %d blocks, joined summary len=%d chars est=%d tokens budget=%d",
		numBlocks, len(joined), EstimateTokens(joined), summaryTokenLimit)
	return joined, true
}
