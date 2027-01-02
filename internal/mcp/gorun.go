package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
)

// Precompiled `go run` servers.
//
// A stdio server configured as `go run pkg@version` recompiles the whole
// program on every start and keeps the `go run` parent resident for the
// server's lifetime. The Room host ran one copy per seat (35 of them, each
// compiling at start) before servers were shared by config. With
// sharing there is one instance per process; this file removes the compile
// from every start after the first: the package is built once into a
// per-user cache directory keyed by the version string, and the server runs
// that binary. The build runs again only when the version string changes
// (`@latest` is resolved to a concrete version first, so a new release is
// picked up on the next start).
//
// Only the module-aware form is precompiled - `go run pkg@version [args...]`.
// A plain import path or directory (`go run .`, `go run ./cmd/x`) tracks the
// working tree, so a cached binary would go stale; it keeps `go run` (and
// still gets the one-instance-per-process sharing). GGCODE_MCP_GORUN=off
// disables precompiling entirely.

// goRunBuildTimeout bounds one `go build`. The first start of a version may
// compile a large program from a cold module cache; the build outlives the
// caller's deadline on purpose so that it fills the cache for every later
// start, in this process and in any other.
const goRunBuildTimeout = 10 * time.Minute

// goRunResolveTimeout bounds the `go list -m` that turns a version query
// (`@latest`) into a concrete version.
const goRunResolveTimeout = 60 * time.Second

// goRunBuildBook tracks the builds in flight in this process, by target
// path, so concurrent first starts of one server share a single compile.
type goRunBuildBook struct {
	mu       sync.Mutex
	inflight map[string]chan struct{}
}

var goRunBuilds = &goRunBuildBook{inflight: make(map[string]chan struct{})}

// semverLike matches an exact module version (`v1.2.3`, `v1.2.3-pre`, a
// pseudo-version); anything else after the `@` is a version query the go
// command has to resolve (`latest`, `upgrade`, a branch, a commit).
var semverLike = regexp.MustCompile(`^v\d+\.\d+\.\d+[0-9A-Za-z.+-]*$`)

// parseGoRun reports whether command/args is the precompilable
// `go run pkg@version [args...]` form and splits it into the package spec
// and the program arguments.
func parseGoRun(command string, args []string) (spec string, rest []string, ok bool) {
	if baseCommandName(command) != "go" || len(args) < 2 || args[0] != "run" {
		return "", nil, false
	}
	target := args[1]
	// Flags between `run` and the package (`go run -tags x pkg@v`) keep
	// the plain form: the build would have to reproduce them.
	if strings.HasPrefix(target, "-") {
		return "", nil, false
	}
	at := strings.LastIndex(target, "@")
	if at <= 0 || at == len(target)-1 {
		return "", nil, false
	}
	return target, append([]string(nil), args[2:]...), true
}

// goRunPrecompileDisabled honours the GGCODE_MCP_GORUN=off escape hatch.
func goRunPrecompileDisabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("GGCODE_MCP_GORUN")), "off")
}

// goRunCacheDir is the per-user binary cache: <home>/.ggcode/mcp-bin/<key>/server.
// It is skipped (and `go run` kept) when there is no home to write to or a
// test would touch the real one.
func goRunCacheDir() (string, error) {
	home := config.HomeDir()
	if home == "" {
		return "", errors.New("no home directory for the mcp-bin cache")
	}
	dir := filepath.Join(home, ".ggcode", "mcp-bin")
	if err := config.GuardRealHomePath(dir, "mcp-bin cache"); err != nil {
		return "", err
	}
	return dir, nil
}

// resolveGoRun rewrites `go run pkg@version args...` into the cached binary
// built from that version plus args. ok is false when the form is not
// precompilable or precompiling is disabled (the caller keeps `go run`).
// A non-nil error with ok=true means the rewrite was wanted but failed
// (offline, build error, unwritable cache): the caller falls back to `go run`.
func resolveGoRun(ctx context.Context, command string, args []string) (bin string, rest []string, ok bool, err error) {
	spec, rest, ok := parseGoRun(command, args)
	if !ok || goRunPrecompileDisabled() {
		return "", nil, false, nil
	}
	cacheDir, err := goRunCacheDir()
	if err != nil {
		return "", nil, true, err
	}
	key := spec
	pkg, version, _ := strings.Cut(spec, "@")
	if !semverLike.MatchString(version) {
		resolved, lerr := goListModuleVersion(ctx, spec)
		if lerr != nil {
			return "", nil, true, fmt.Errorf("resolving %s: %w", spec, lerr)
		}
		key = pkg + "@" + resolved
	}
	sum := sha256.Sum256([]byte(key))
	bin = filepath.Join(cacheDir, hex.EncodeToString(sum[:])[:16], "server"+goRunExeSuffix())
	if _, serr := os.Stat(bin); serr == nil {
		return bin, rest, true, nil
	}
	debug.Log("mcp-gorun", "building %s -> %s (first use of this version)", key, bin)
	if berr := buildGoRunBinary(ctx, bin, key); berr != nil {
		return "", nil, true, berr
	}
	return bin, rest, true, nil
}

func goRunExeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// goListModuleVersion turns `pkg@latest` (or any version query) into the
// concrete version the go command would build.
func goListModuleVersion(ctx context.Context, spec string) (string, error) {
	listCtx, cancel := context.WithTimeout(ctx, goRunResolveTimeout)
	defer cancel()
	out, err := exec.CommandContext(listCtx, "go", "list", "-m", "-json", spec).Output()
	if err != nil {
		return "", err
	}
	var mod struct {
		Version string `json:"Version"`
	}
	if jerr := json.Unmarshal(out, &mod); jerr != nil || mod.Version == "" {
		return "", fmt.Errorf("no version in `go list -m -json %s` output", spec)
	}
	return mod.Version, nil
}

// buildGoRunBinary runs `go build -o bin spec` unless bin already exists or
// another goroutine is building it (single-flight per target path: 35 seats
// asking for the same server produce one build). The binary is built under a
// process-unique temporary name and renamed into place, so a concurrent start
// in another process never sees a half-written file.
func buildGoRunBinary(ctx context.Context, bin, spec string) error {
	goRunBuilds.mu.Lock()
	if done, building := goRunBuilds.inflight[bin]; building {
		goRunBuilds.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		if _, err := os.Stat(bin); err != nil {
			return fmt.Errorf("go build %s: concurrent build did not produce %s", spec, bin)
		}
		return nil
	}
	done := make(chan struct{})
	goRunBuilds.inflight[bin] = done
	goRunBuilds.mu.Unlock()
	defer func() {
		goRunBuilds.mu.Lock()
		delete(goRunBuilds.inflight, bin)
		goRunBuilds.mu.Unlock()
		close(done)
	}()

	if _, err := os.Stat(bin); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", bin, os.Getpid())
	buildCtx, cancel := context.WithTimeout(context.Background(), goRunBuildTimeout)
	defer cancel()
	cmd := exec.CommandContext(buildCtx, "go", "build", "-o", tmp, spec)
	cmd.Env = os.Environ()
	debug.Log("mcp-gorun", "go build -o %s %s", tmp, spec)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("go build %s: %v: %s", spec, err, goRunTail(out))
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, bin); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// goRunTail keeps the end of the compiler output (where the errors are).
func goRunTail(out []byte) string {
	text := strings.TrimSpace(string(out))
	if len(text) > 400 {
		text = "..." + text[len(text)-400:]
	}
	if text == "" {
		return "(no output)"
	}
	return text
}
