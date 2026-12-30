# Cross-Tool Rules File Compatibility

## Motivation

Teams use several agents on one repository (an IDE agent, a CLI agent, a review bot), and each tool has its own rules file, so conventions get duplicated or a tool gets dropped. `AGENTS.md` is the converging open standard, but existing repositories still carry tool-specific files such as `.cursorrules` or `.github/copilot-instructions.md`. ggcode reads those as **compatibility sources**, appended after the primary files so ggcode-native conventions take precedence.

### File Priority (high to low)

1. **Primary** - `GGCODE.md` (ggcode native), `AGENTS.md` (open standard), `CLAUDE.md` (Claude Code), `COPILOT.md` (GitHub Copilot project file)
2. **Compatibility** - `.cursorrules` (Cursor), `.windsurfrules` (Windsurf), `.clinerules` (Cline)
3. **Subdirectory** - `.github/copilot-instructions.md` (GitHub Copilot)

### Scope

- `.cursorrules` / `.windsurfrules` / `.clinerules` sit in `ProjectMemoryFilenames`, so they are looked up wherever the primary files are looked up (`~/.ggcode/` and each project directory the cascade walks); `.github/copilot-instructions.md` is looked up in project directories only (`CompatibilitySubdirRules`).
- They are **merged** with primary content - not replacing it
- They appear in the "Project Memory" system prompt hint, labeled by base name

### What This Is Not

- Not a conversion tool — we don't translate between formats
- Not a whole-tree scan — the cascade collects only the nearest AGENTS.md layers
  from an accessed path's directory upward to the repository root; it is not a
  recursive discovery of every AGENTS.md in the monorepo
- Not a replacement for `GGCODE.md` — just a fallback for cross-tool repos
- Not auto-injected instructions — collected layers surface as index-style
  references (oversized or taint-matching files degrade to index lines), never
  as silently trusted directives

## Implementation

`internal/memory/project.go`: `.cursorrules`, `.windsurfrules` and `.clinerules` are in `ProjectMemoryFilenames`; `.github/copilot-instructions.md` is in `CompatibilitySubdirRules`, checked by `listProjectMemoryFiles()`.
