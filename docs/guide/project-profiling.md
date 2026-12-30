# Project profile

At session start ggcode detects the project's language, build system and
frameworks from marker files in the working directory and puts one line into
the system prompt, so build/test commands are right from the first turn.
Deterministic, no LLM cost. `internal/config/project_profile.go`
(`DetectProjectProfile`, `FormatForSystemPrompt`), assembled in
`internal/agentruntime/prompt.go` and refreshed by the background section
collector.

## Output

```
Project: lang=Go | build=go | build-cmd=go build -tags goolm ./... | test=go test -tags goolm ./... | fw=mautrix
```

Fields that are empty are omitted; with no marker file and no `.go` source
the line is omitted entirely. `lint=` appears only for Cargo (`cargo clippy`)
and npm projects with a `lint` script.

## Markers

| Marker | Language | Build system / commands |
|---|---|---|
| `go.mod` | Go | `go`: `go build ./...`, `go test ./...`. With a `Makefile` that mentions `goolm` or sets `TAGS` to include it, both commands become `-tags goolm`. `mautrix` in `go.mod` adds `fw=mautrix`. |
| `package.json` | JavaScript/TypeScript | `npm`: `npm run build`, `npm test`; `lint` script → `npm run lint`. Frameworks by dependency name: React, Vue, Next.js, Svelte, Express, Wails. |
| `tsconfig.json` | TypeScript | (language only) |
| `Cargo.toml` | Rust | `cargo`: `cargo build`, `cargo test`, `cargo clippy`. Frameworks: tokio, actix, axum. |
| `pyproject.toml` | Python | `pip/poetry`: `pip install -e .`, `pytest` |
| `requirements.txt` | Python | `pip`: `pip install -r requirements.txt`, `pytest` |
| `setup.py` | Python | `setuptools`: `python setup.py build`, `pytest` |
| `pom.xml` | Java/Kotlin | Maven: `mvn compile`, `mvn test` |
| `build.gradle` | Java/Kotlin | Gradle: `./gradlew build`, `./gradlew test` |
| `build.gradle.kts` | Kotlin | Gradle: `./gradlew build`, `./gradlew test` |
| `Gemfile` | Ruby | Bundler: `bundle install`, `bundle exec rspec` |
| `CMakeLists.txt` | C/C++ | CMake: `cmake --build build`, `ctest --test-dir build` |
| `pubspec.yaml` | Dart | Flutter: `flutter build`, `flutter test`; `fw=Flutter` |
| `Package.swift` | Swift | Swift Package Manager: `swift build`, `swift test` |
| `Dockerfile`, `docker-compose.yml` | - | `fw=Docker`, `fw=Docker Compose` |

The first build system found wins (`BuildSystem` is only set when still
empty). A `.go` file directly in the working directory (not recursive) adds
`lang=Go` when there is no `go.mod`. `fw=monorepo`
is added when `package.json` has a `workspaces` field or
`pnpm-workspace.yaml`, `lerna.json` or `nx.json` exists.

## Package symbol counts

The same prompt gets a `## Package symbols` section per language present
(`internal/agentruntime/project_symbols.go`, `multilang_symbols.go`):
`N Go packages, M exported symbols. Largest: pkg (n), ...` followed by a
pointer to the `symbols` tool. Go packages are discovered to depth 2 from the
root, skipping dot-directories, `vendor`, `testdata` and `node_modules`;
packages with more than 200 Go files are skipped. TypeScript/JavaScript and
Python sections have the same shape (`N TypeScript/JavaScript modules, ...`,
`N Python modules, ...`) with regex-extracted exports. Only counts are shown
(up to 8 packages in `Largest:`); each scan has a 2 s budget and a truncated
scan reuses the last complete result.

No configuration; always on.
