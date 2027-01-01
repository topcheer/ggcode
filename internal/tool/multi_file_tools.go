package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/safego"
)

type MultiFileRead struct {
	SandboxCheck AllowedPathChecker
}

func (t MultiFileRead) Name() string { return "multi_file_read" }

func (t MultiFileRead) Description() string {
	return "Read multiple files in one call before a coordinated multi-file edit. " +
		"Output uses `=== FILE: path ===` blocks with numbered lines; copy them into multi_file_edit old_text. " +
		"For images or rich media, use read_file instead. Keep batches small with absolute, unique paths."
}

func (t MultiFileRead) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"files": {
			"type": "array",
			"description": "Files to read, returned in the same order. Keep batches small and use absolute paths. The same file may appear multiple times with different offset/limit windows; identical duplicate windows are collapsed (deduped). Prefer offset/limit around the lines you plan to edit.",
			"items": {
				"type": "object",
				"properties": {
					"path": {
						"type": "string",
						"description": "Absolute path to the existing file to read."
					},
					"offset": {
						"type": "integer",
						"description": "1-based line number to start from. Omit or use 0 to read from the beginning."
					},
					"limit": {
						"type": "integer",
						"description": "Maximum number of lines to read for this file. Omit to use the multi_file_read default cap. Prefer narrow ranges around the target edit."
					}
				},
				"required": ["path"]
			}
		},
		"description": {
			"type": "string",
			"description": "Optional. Brief activity label shown in the UI."
		}
	},
	"required": ["files"]
}`)
}

func (t MultiFileRead) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	_ = ctx
	var args struct {
		Files []struct {
			Path   string `json:"path"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		} `json:"files"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if len(args.Files) == 0 {
		return Result{IsError: true, Content: "files array must not be empty"}, nil
	}
	if len(args.Files) > maxMultiFileReadFiles {
		return Result{IsError: true, Content: fmt.Sprintf("too many files: got %d, max %d. Split the read into smaller batches.", len(args.Files), maxMultiFileReadFiles)}, nil
	}

	type readReq struct {
		Path   string
		Offset int
		Limit  int
		Cont   bool
	}
	type reqKey struct {
		path   string
		offset int
		limit  int
	}
	reqs := make([]readReq, 0, len(args.Files))
	seen := map[reqKey]struct{}{}
	pathWindow := map[string]int{}
	deduped := 0
	for i, f := range args.Files {
		path, err := cleanAbsolutePath(f.Path)
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("files[%d]: %v", i, err)}, nil
		}

		if f.Offset < 0 {
			return Result{IsError: true, Content: fmt.Sprintf("files[%d]: offset must be >= 0", i)}, nil
		}
		if f.Limit < 0 {
			return Result{IsError: true, Content: fmt.Sprintf("files[%d]: limit must be >= 0", i)}, nil
		}
		if f.Limit > maxExplicitMultiFileReadLimit {
			return Result{IsError: true, Content: fmt.Sprintf("files[%d]: limit %d exceeds max %d. Narrow the range or split the batch.", i, f.Limit, maxExplicitMultiFileReadLimit)}, nil
		}
		key := reqKey{path: path, offset: f.Offset, limit: f.Limit}
		if _, ok := seen[key]; ok {
			deduped++
			continue
		}
		seen[key] = struct{}{}
		pathWindow[path]++
		reqs = append(reqs, readReq{Path: path, Offset: f.Offset, Limit: f.Limit, Cont: pathWindow[path] > 1})
	}

	type readResult struct {
		index int
		block string
	}
	results := make([]readResult, len(reqs))
	concurrency := 5
	if len(reqs) < concurrency {
		concurrency = len(reqs)
	}
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, req := range reqs {
		wg.Add(1)
		go func(idx int, r readReq) {
			defer wg.Done()
			defer safego.Recover("tool.multi_file_read")
			sem <- struct{}{}
			defer func() { <-sem }()

			var block string
			if t.SandboxCheck != nil && !t.SandboxCheck(r.Path) {
				block = formatMultiFileReadErrorBlock(r.Path, "Error: path not allowed by sandbox policy")
			} else {
				text, err := readTextContentAtPath(r.Path, r.Offset, r.Limit, readFileRangeOptions{
					defaultLimit: defaultMultiFileReadLimit,
					moreHint:     "Use multi_file_read or read_file with a narrower range for more.",
				})
				if err != nil {
					block = formatMultiFileReadErrorBlock(r.Path, err.Error())
				} else {
					block = formatMultiFileReadFileBlockWindow(r.Path, text, r.Cont)
				}
			}
			results[idx] = readResult{index: idx, block: block}
		}(i, req)
	}
	wg.Wait()

	var body strings.Builder
	succeeded, failed, skipped := 0, 0, 0
	currentLines, currentBytes := 0, 0
	limitReached := false
	seenContent := make([]bool, len(reqs))
	for i := range reqs {
		if limitReached {
			body.WriteString(formatMultiFileReadSkippedBlock(reqs[i].Path))
			skipped++
			continue
		}

		block := results[i].block
		blockLines := strings.Count(block, "\n")
		blockBytes := len(block)
		if currentLines+blockLines > maxMultiFileReadTotalLines || currentBytes+blockBytes > maxMultiFileReadTotalBytes {
			limitReached = true
			for j := i; j < len(reqs); j++ {
				body.WriteString(formatMultiFileReadSkippedBlock(reqs[j].Path))
				skipped++
			}
			break
		}
		body.WriteString(block)
		currentLines += blockLines
		currentBytes += blockBytes
		if strings.HasPrefix(block, "=== ERROR: ") {
			failed++
		} else {
			succeeded++
			seenContent[i] = true
		}
	}

	summary := fmt.Sprintf("[multi_file_read summary] requested=%d succeeded=%d failed=%d skipped=%d deduped=%d", len(args.Files), succeeded, failed, skipped, deduped)
	if deduped > 0 {
		summary += " [identical duplicate windows collapsed]"
	}
	if skipped > 0 {
		summary += " [split batch or narrow ranges to read skipped files]"
	}
	content := summary
	if body.Len() > 0 {
		content += "\n\n" + strings.TrimSuffix(body.String(), "\n")
	}

	for i := range reqs {
		if seenContent[i] {
			defaultFileTracker.RecordRead(reqs[i].Path)
		}
	}

	return Result{Content: content, IsError: false}, nil
}

type MultiFileEdit struct {
	SandboxCheck AllowedPathChecker
	WorkingDir   string
}

func (t MultiFileEdit) Name() string { return "multi_file_edit" }

func (t MultiFileEdit) Description() string {
	return "Apply coordinated edits across multiple existing files in one call. Use multi_edit_file instead when all edits are in a single file. " +
		"Recommended workflow: 1) read target files with multi_file_read or read_file, 2) paste the numbered lines directly into old_text, 3) put the desired replacement in new_text. " +
		"Group all edits for the same file into one files[] entry. Within each file, all old_text matches are resolved against the ORIGINAL file content, not after earlier edits in the same request. " +
		"Default mode is atomic: if any file fails to plan, no files are written. Use mode=partial_success only when mixed write outcomes are acceptable."
}

func (t MultiFileEdit) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"mode": {
			"type": "string",
			"enum": ["atomic", "partial_success"],
			"description": "Optional. Defaults to atomic. atomic writes no files if any file fails to plan. partial_success writes successful files and reports failures separately."
		},
		"files": {
			"type": "array",
			"description": "Files to edit in one coordinated change. Prefer grouping all edits for the same file into one entry. If the same path appears multiple times, the edits are automatically merged.",
			"items": {
				"type": "object",
				"properties": {
					"path": {
						"type": "string",
						"description": "Absolute path to the existing file to edit."
					},
					"edits": {
						"type": "array",
						"description": "Non-overlapping edits for this file. All old_text matches are resolved against the original file content, not after earlier edits in this same files[] entry.",
						"items": {
							"type": "object",
							"properties": {
								"old_text": {
									"type": "string",
									"description": "Text to find. Best practice: paste the numbered lines directly from multi_file_read/read_file, including the line-number prefixes. Without those anchors, old_text must match the file content and be unique for that file."
								},
								"new_text": {
									"type": "string",
									"description": "Replacement text. You may keep or remove copied line-number prefixes and multi_file_read/read_file wrapper lines; they are stripped automatically."
								}
							},
							"required": ["old_text", "new_text"]
						}
					}
				},
				"required": ["path", "edits"]
			}
		},
		"description": {
			"type": "string",
			"description": "Optional. Brief activity label shown in the UI."
		}
	},
	"required": ["files"]
}`)
}

func snapshotDriftLines(plans []PlannedFileEdit) []string {
	var drift []string
	for _, plan := range plans {
		if plan.Path == "" || plan.OldContent == "" && !plan.Existed {
			continue
		}
		disk, err := readWholeFileForEdit(plan.Path)
		if err != nil {
			if os.IsNotExist(err) {
				drift = append(drift, fmt.Sprintf("%s: deleted on disk since the batch was planned", plan.Path))
			}
			continue
		}
		if string(disk) == plan.OldContent {
			continue
		}
		oldLines := strings.Split(plan.OldContent, "\n")
		newLines := strings.Split(string(disk), "\n")
		firstDiff := 0
		max := len(oldLines)
		if len(newLines) < max {
			max = len(newLines)
		}
		for firstDiff < max && oldLines[firstDiff] == newLines[firstDiff] {
			firstDiff++
		}

		oldCount, newCount := len(oldLines), len(newLines)
		if strings.HasSuffix(plan.OldContent, "\n") {
			oldCount--
		}
		if strings.HasSuffix(string(disk), "\n") {
			newCount--
		}
		drift = append(drift, fmt.Sprintf(
			"%s: changed on disk since the batch was planned (snapshot %d lines, disk %d lines, first difference at line %d) - re-read before retrying",
			plan.Path, oldCount, newCount, firstDiff+1))
	}
	return drift
}

func (t MultiFileEdit) PreviewChanges(input json.RawMessage) ([]PlannedFileEdit, error) {
	mode, entries, errRes := t.parseInput(input)
	if errRes != nil {
		return nil, errors.New(errRes.Content)
	}
	plans, _, hasFailures := t.planEntries(entries)
	if mode == "atomic" && hasFailures {
		return nil, nil
	}
	return plans, nil
}

func (t MultiFileEdit) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	mode, entries, errRes := t.parseInput(input)
	if errRes != nil {
		return *errRes, nil
	}
	plans, results, hasFailures := t.planEntries(entries)
	byPath := make(map[string]int, len(results))
	for i, r := range results {
		byPath[r.Path] = i
	}

	out := MultiFileEditContent{
		Mode:         mode,
		PlannedFiles: len(plans),
		Results:      results,
	}

	if mode == "atomic" && hasFailures {
		for _, plan := range plans {
			idx := byPath[plan.Path]
			out.Results[idx].Status = "planned"
			out.Results[idx].AppliedEditCount = plan.AppliedEditCount
			out.SkippedPaths = append(out.SkippedPaths, plan.Path)
		}
		out.FailedFiles = countMultiFileEditStatus(out.Results, "error")
		out.SkippedFiles = len(out.SkippedPaths)
		out.FailedPaths = collectMultiFileEditPaths(out.Results, "error")
		out.Summary = fmt.Sprintf("Requested %d files: 0 written, %d failed, %d skipped by atomic mode", len(entries), out.FailedFiles, out.SkippedFiles)

		out.SnapshotDrift = snapshotDriftLines(plans)
		content, err := json.Marshal(out)
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("error marshaling result: %v", err)}, nil
		}
		return Result{IsError: true, Content: string(content)}, nil
	}

	if mode == "atomic" {

		for _, plan := range plans {
			CaptureDiagnosticBaseline(t.WorkingDir, plan.Path)
		}
		if failedPath, writeErr := applyAtomicPlans(ctx, plans); writeErr != nil {

			for _, plan := range plans {
				ClearDiagnosticBaseline(plan.Path)
			}
			for _, plan := range plans {
				idx := byPath[plan.Path]
				if plan.Path == failedPath {
					out.Results[idx].Status = "error"
					out.Results[idx].Error = writeErr.Error()
					out.FailedPaths = append(out.FailedPaths, plan.Path)
					continue
				}
				out.Results[idx].Status = "planned"
				out.Results[idx].AppliedEditCount = plan.AppliedEditCount
				out.SkippedPaths = append(out.SkippedPaths, plan.Path)
			}
			out.FailedFiles = len(out.FailedPaths)
			out.SkippedFiles = len(out.SkippedPaths)
			out.Summary = fmt.Sprintf("Requested %d files: 0 written, %d failed, %d skipped by atomic mode", len(entries), out.FailedFiles, out.SkippedFiles)

			out.SnapshotDrift = snapshotDriftLines(plans)
			content, err := json.Marshal(out)
			if err != nil {
				return Result{IsError: true, Content: fmt.Sprintf("error marshaling result: %v", err)}, nil
			}
			return Result{IsError: true, Content: string(content)}, nil
		}
		for _, plan := range plans {
			idx := byPath[plan.Path]
			out.Results[idx].Status = "success"
			out.Results[idx].AppliedEditCount = plan.AppliedEditCount
			out.WrittenPaths = append(out.WrittenPaths, plan.Path)
		}
		out.WrittenFiles = len(out.WrittenPaths)
		out.Applied = true
		out.Summary = fmt.Sprintf("Requested %d files: %d written, 0 failed, 0 skipped", len(entries), out.WrittenFiles)
		for _, plan := range plans {
			out.SecretWarnings += scanAndWarn(plan.Path, plan.NewContent)
			out.DiagnosticWarnings += postEditDiagnostics(t.WorkingDir, plan.Path)
			out.DiagnosticWarnings += syntaxCheck(plan.Path, []byte(plan.NewContent))

			defaultFileTracker.RecordWrite(plan.Path)
		}
		content, err := json.Marshal(out)
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("error marshaling result: %v", err)}, nil
		}
		return Result{IsError: false, Content: string(content)}, nil
	}

	planByPath := make(map[string]PlannedFileEdit, len(plans))
	for _, plan := range plans {
		planByPath[plan.Path] = plan
	}
	for _, plan := range plans {
		if ctx.Err() != nil {
			idx := byPath[plan.Path]
			out.Results[idx].Status = "error"
			out.Results[idx].Error = "cancelled"
			out.FailedPaths = append(out.FailedPaths, plan.Path)
			continue
		}

		unlockW, staleErr := guardStaleWrite(plan)
		if staleErr != nil {
			idx := byPath[plan.Path]
			out.Results[idx].Status = "error"
			out.Results[idx].Error = staleErr.Error()
			out.FailedPaths = append(out.FailedPaths, plan.Path)
			continue
		}
		writeData, _ := formatGoBytes(plan.Path, []byte(plan.NewContent))

		if string(writeData) == plan.OldContent {
			unlockW()
			idx := byPath[plan.Path]
			out.Results[idx].Status = "skipped"
			out.Results[idx].Error = "no change: content identical"
			out.SkippedPaths = append(out.SkippedPaths, plan.Path)
			out.SkippedFiles = len(out.SkippedPaths)
			continue
		}

		CaptureDiagnosticBaseline(t.WorkingDir, plan.Path)
		if err := atomicWriteFile(ctx, plan.Path, writeData, 0644); err != nil {
			unlockW()
			idx := byPath[plan.Path]
			out.Results[idx].Status = "error"
			out.Results[idx].Error = fmt.Sprintf("error writing file: %v", err)
			out.FailedPaths = append(out.FailedPaths, plan.Path)
			continue
		}
		unlockW()
		idx := byPath[plan.Path]
		out.Results[idx].Status = "success"
		out.Results[idx].AppliedEditCount = plan.AppliedEditCount
		out.WrittenPaths = append(out.WrittenPaths, plan.Path)
	}
	out.WrittenFiles = len(out.WrittenPaths)
	out.FailedFiles = countMultiFileEditStatus(out.Results, "error")
	for _, result := range out.Results {
		if result.Status == "error" && result.Path != "" && !containsStringValue(out.FailedPaths, result.Path) {
			out.FailedPaths = append(out.FailedPaths, result.Path)
		}
	}
	out.Applied = out.FailedFiles == 0 && (out.WrittenFiles+out.SkippedFiles) == len(entries)
	out.Summary = fmt.Sprintf("Requested %d files: %d written, %d failed, %d skipped", len(entries), out.WrittenFiles, out.FailedFiles, out.SkippedFiles)
	for _, plan := range plans {
		if idx, ok := byPath[plan.Path]; ok && out.Results[idx].Status == "success" {
			out.SecretWarnings += scanAndWarn(plan.Path, plan.NewContent)
			out.DiagnosticWarnings += postEditDiagnostics(t.WorkingDir, plan.Path)
			out.DiagnosticWarnings += syntaxCheck(plan.Path, []byte(plan.NewContent))

			defaultFileTracker.RecordWrite(plan.Path)
		}
	}
	content, err := json.Marshal(out)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("error marshaling result: %v", err)}, nil
	}
	return Result{IsError: out.FailedFiles > 0, Content: string(content)}, nil
}

type multiFileEditEntry struct {
	Path  string
	Edits []textEdit
}

func (t MultiFileEdit) parseInput(input json.RawMessage) (string, []multiFileEditEntry, *Result) {
	var args struct {
		Mode  string `json:"mode"`
		Files []struct {
			Path  string `json:"path"`
			Edits []struct {
				OldText string `json:"old_text"`
				NewText string `json:"new_text"`
			} `json:"edits"`
		} `json:"files"`
	}
	editKeys := filesEditsKeys(input) // as sent, before alias normalization
	input = NormalizeEditKeyAliases(input)
	if err := json.Unmarshal(input, &args); err != nil {
		return "", nil, &Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}
	}
	mode := args.Mode
	if mode == "" {
		mode = "atomic"
	}
	if mode != "atomic" && mode != "partial_success" {
		return "", nil, &Result{IsError: true, Content: fmt.Sprintf("unsupported mode %q", mode)}
	}
	if len(args.Files) == 0 {
		return "", nil, &Result{IsError: true, Content: "files array must not be empty"}
	}
	if len(args.Files) > maxMultiFileEditFiles {
		return "", nil, &Result{IsError: true, Content: fmt.Sprintf("too many files: got %d, max %d. Split the edit into smaller batches.", len(args.Files), maxMultiFileEditFiles)}
	}
	totalEdits := 0
	totalPayloadBytes := 0
	var entries []multiFileEditEntry
	pathIndex := map[string]int{}
	for i, f := range args.Files {
		path, err := cleanAbsolutePath(f.Path)
		if err != nil {
			return "", nil, &Result{IsError: true, Content: fmt.Sprintf("files[%d]: %v", i, err)}
		}
		if len(f.Edits) == 0 {
			return "", nil, &Result{IsError: true, Content: fmt.Sprintf("files[%d].edits must not be empty", i)}
		}
		if len(f.Edits) > maxMultiFileEditEditsPerFile {
			return "", nil, &Result{IsError: true, Content: fmt.Sprintf("files[%d]: too many edits: got %d, max %d", i, len(f.Edits), maxMultiFileEditEditsPerFile)}
		}

		validatedEdits := make([]textEdit, len(f.Edits))
		for j, edit := range f.Edits {
			if edit.OldText == "" {
				return "", nil, &Result{IsError: true, Content: fmt.Sprintf(
					"files[%d].edits[%d]: old_text must not be empty%s", i, j, editKeysHint(nth(nth(editKeys, i), j)),
				)}
			}
			validatedEdits[j] = textEdit{OldText: edit.OldText, NewText: edit.NewText}
			totalPayloadBytes += len(edit.OldText) + len(edit.NewText)
		}

		if idx, ok := pathIndex[path]; ok {

			existingCount := len(entries[idx].Edits)
			mergedCount := existingCount + len(validatedEdits)
			if mergedCount > maxMultiFileEditEditsPerFile {
				return "", nil, &Result{IsError: true, Content: fmt.Sprintf("files[%d]: merged duplicate path %s would have %d edits, max %d", i, path, mergedCount, maxMultiFileEditEditsPerFile)}
			}
			entries[idx].Edits = append(entries[idx].Edits, validatedEdits...)
			totalEdits += len(validatedEdits)
		} else {
			pathIndex[path] = len(entries)
			entries = append(entries, multiFileEditEntry{Path: path, Edits: validatedEdits})
			totalEdits += len(validatedEdits)
		}
	}
	if totalEdits > maxMultiFileEditTotalEdits {
		return "", nil, &Result{IsError: true, Content: fmt.Sprintf("too many edits: got %d, max %d. Split the edit into smaller batches.", totalEdits, maxMultiFileEditTotalEdits)}
	}
	if totalPayloadBytes > maxMultiFileEditPayloadBytes {
		return "", nil, &Result{IsError: true, Content: fmt.Sprintf("combined old_text/new_text payload too large (%d bytes, max %d). Split the edit into smaller batches.", totalPayloadBytes, maxMultiFileEditPayloadBytes)}
	}
	return mode, entries, nil
}

func (t MultiFileEdit) planEntries(entries []multiFileEditEntry) ([]PlannedFileEdit, []MultiFileEditFileResult, bool) {
	type planResult struct {
		oldContent string
		newContent string
		applied    int
		errMsg     string
	}
	planResults := make([]planResult, len(entries))

	for i := range planResults {
		planResults[i] = planResult{errMsg: "internal error: edit planning did not complete"}
	}

	concurrency := 5
	if len(entries) < concurrency {
		concurrency = len(entries)
	}
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, entry := range entries {
		wg.Add(1)
		go func(idx int, e multiFileEditEntry) {
			defer wg.Done()
			defer safego.Recover("tool.multi_file_edit.plan")
			sem <- struct{}{}
			defer func() { <-sem }()

			if t.SandboxCheck != nil && !t.SandboxCheck(e.Path) {
				planResults[idx] = planResult{errMsg: "Error: path not allowed by sandbox policy"}
				return
			}
			data, err := readWholeFileForEdit(e.Path)
			if err != nil {
				planResults[idx] = planResult{errMsg: fmt.Sprintf("error reading file: %v", err)}
				return
			}
			oldContent := string(data)
			newContent, applied, msg := planTextEdits(oldContent, e.Edits)
			if msg != "" {
				if stale := staleReadHint(e.Path); stale != "" {
					msg += ". " + stale
				}
				planResults[idx] = planResult{errMsg: msg}
				return
			}
			planResults[idx] = planResult{oldContent: oldContent, newContent: newContent, applied: applied}
		}(i, entry)
	}
	wg.Wait()

	plans := make([]PlannedFileEdit, 0, len(entries))
	results := make([]MultiFileEditFileResult, len(entries))
	hasFailures := false
	for i, entry := range entries {
		results[i].Path = entry.Path
		pr := planResults[i]
		if pr.errMsg != "" {
			results[i].Status = "error"
			results[i].Error = pr.errMsg
			hasFailures = true
			continue
		}
		results[i].Status = "planned"
		results[i].AppliedEditCount = pr.applied
		plans = append(plans, PlannedFileEdit{
			Path:             entry.Path,
			OldContent:       pr.oldContent,
			NewContent:       pr.newContent,
			AppliedEditCount: pr.applied,
			Existed:          true,
		})
	}
	return plans, results, hasFailures
}

// guardStaleWrite takes the per-path write lock and refuses the write when
// the file no longer matches what the plan was computed from.
//
// The plan is read WITHOUT this lock (planEntries reads every file first and
// the writes come later, in the agent's path even after a user confirmation),
// so a concurrent writer - another agent, a formatter, the user's editor -
// could change the file in between. The mtime heuristic below only noticed
// that when an earlier read_file had recorded the path, and only at the
// filesystem's timestamp granularity; a file changed in the same second was
// overwritten. Re-reading under the lock closes the window: content that
// still equals the plan's snapshot is current whatever its mtime says, and
// content that differs is refused instead of overwritten.
func guardStaleWrite(plan PlannedFileEdit) (func(), error) {
	path := plan.Path
	unlock := LockWritePath(path)
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		if stale, since := defaultFileTracker.CheckStale(path); stale {
			unlock()
			return nil, fmt.Errorf("file modified externally since last read (changed after %s) — re-read before writing", since.Format("2006-01-02 15:04:05"))
		}
	}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if !plan.Existed {
			unlock()
			return nil, fmt.Errorf("file appeared on disk after the batch was planned - re-read before retrying")
		}
		if string(data) != plan.OldContent {
			unlock()
			return nil, fmt.Errorf("file changed on disk since it was read for this edit (planned %d bytes, now %d bytes) - re-read before retrying", len(plan.OldContent), len(data))
		}
	case os.IsNotExist(err):
		if plan.Existed {
			unlock()
			return nil, fmt.Errorf("file disappeared from disk since it was read for this edit - re-read before retrying")
		}
	default:
		unlock()
		return nil, fmt.Errorf("cannot re-read file before writing: %w", err)
	}
	return unlock, nil
}

func applyAtomicPlans(ctx context.Context, plans []PlannedFileEdit) (string, error) {
	written := make([]PlannedFileEdit, 0, len(plans))
	for _, plan := range plans {
		if ctx.Err() != nil {

			if err := rollbackPlans(ctx, written); err != nil {
				return plan.Path, fmt.Errorf("cancelled (rollback incomplete: %v)", err)
			}
			return plan.Path, fmt.Errorf("cancelled")
		}

		unlockW, staleErr := guardStaleWrite(plan)
		if staleErr != nil {
			if rerr := rollbackPlans(ctx, written); rerr != nil {
				return plan.Path, fmt.Errorf("%v (rollback incomplete: %v)", staleErr, rerr)
			}
			return plan.Path, staleErr
		}
		writeData, _ := formatGoBytes(plan.Path, []byte(plan.NewContent))
		if err := atomicWriteFile(ctx, plan.Path, writeData, 0644); err != nil {
			unlockW()
			if rerr := rollbackPlans(ctx, written); rerr != nil {
				return plan.Path, fmt.Errorf("error writing file: %v (rollback incomplete: %v)", err, rerr)
			}
			return plan.Path, fmt.Errorf("error writing file: %v", err)
		}
		unlockW()
		written = append(written, plan)
	}
	return "", nil
}

func rollbackPlans(ctx context.Context, written []PlannedFileEdit) error {
	var firstErr error
	for i := len(written) - 1; i >= 0; i-- {
		if err := atomicWriteFile(ctx, written[i].Path, []byte(written[i].OldContent), 0644); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s: %v", written[i].Path, err)
		}

		defaultFileTracker.RecordWrite(written[i].Path)
	}
	return firstErr
}

func formatMultiFileReadFileBlockWindow(path, text string, cont bool) string {
	if cont {
		return fmt.Sprintf("=== FILE: %s (cont.) ===\n%s[end file]\n", path, ensureTrailingNewline(text))
	}
	return fmt.Sprintf("=== FILE: %s ===\n%s[end file]\n", path, ensureTrailingNewline(text))
}

func formatMultiFileReadErrorBlock(path, errText string) string {
	return fmt.Sprintf("=== ERROR: %s ===\n%s\n[end error]\n", path, strings.TrimSpace(errText))
}

func formatMultiFileReadSkippedBlock(path string) string {
	return fmt.Sprintf("=== FILE: %s ===\n[skipped: combined output limit reached; split into a smaller batch]\n[end file]\n", path)
}

func ensureTrailingNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

func countMultiFileEditStatus(results []MultiFileEditFileResult, status string) int {
	count := 0
	for _, result := range results {
		if result.Status == status {
			count++
		}
	}
	return count
}

func collectMultiFileEditPaths(results []MultiFileEditFileResult, status string) []string {
	var paths []string
	for _, result := range results {
		if result.Status == status && result.Path != "" {
			paths = append(paths, result.Path)
		}
	}
	return paths
}

func containsStringValue(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
