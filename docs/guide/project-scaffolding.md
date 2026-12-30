# Project scaffolding

`scaffold_project` generates a project skeleton in one call instead of a
series of `write_file` calls. `internal/tool/scaffold_project.go`,
templates in `scaffold_templates.go`.

## Parameters

| Parameter | Meaning |
|---|---|
| `language` | Required: `go`, `typescript`, `python` or `rust`. |
| `project_name` | Required; used for the Go module path default (`github.com/example/<name>`), the binary directory and package names. |
| `output_dir` | Project root (default: working directory). Must pass the sandbox check or the call fails with `output_dir not allowed by sandbox policy`. |
| `options.module_path` | Go module path. |
| `options.ci` | Write `.github/workflows/ci.yml`. Default `true`; an explicit `false` turns it off. |
| `options.docker` | Write a `Dockerfile`. Default `false`. |

## Files

| Language | Files |
|---|---|
| Go | `go.mod`, `cmd/<name>/main.go`, `cmd/<name>/main_test.go`, `Makefile`, `.gitignore`, `README.md`, `.github/workflows/ci.yml`, `Dockerfile` |
| TypeScript | `package.json`, `tsconfig.json`, `src/index.ts`, `src/index.test.ts`, `eslint.config.js`, `jest.config.js`, `.gitignore`, `README.md`, `.github/workflows/ci.yml`, `Dockerfile` |
| Python | `pyproject.toml`, `<name>/__init__.py`, `<name>/main.py`, `tests/test_main.py`, `.gitignore`, `README.md`, `.github/workflows/ci.yml`, `Dockerfile` |
| Rust | `Cargo.toml`, `src/main.rs`, `src/lib.rs`, `tests/integration_test.rs`, `.gitignore`, `README.md`, `.github/workflows/ci.yml`, `Dockerfile` |

## Behaviour

- Existing files are never overwritten: a path that already exists is
  reported as `skipped (already exists)`; the rest of the scaffold is still
  written. A path outside the sandbox is `failed (outside sandbox)`.
- The result is a JSON manifest: `summary`, `language`, `project_name`,
  `output_dir`, `total`, `created`, `skipped`, and `files` with a per-file
  `status` (`created`, `skipped (already exists)`, `failed (outside sandbox)`,
  `failed (I/O error)`).
- Templates are capped at 40 files.

```json
{
  "summary": "Scaffolded go project \"my-service\": 8 files created",
  "language": "go",
  "project_name": "my-service",
  "output_dir": "/path/to/project",
  "total": 8, "created": 8, "skipped": 0,
  "files": [{"path": "go.mod", "status": "created"}]
}
```
