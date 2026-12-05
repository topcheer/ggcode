package agent

import (
	"strings"
	"sync"
)

type depPair struct {
	producer string
	consumer string
	argMatch func(producerArgs, consumerArgs map[string]interface{}) bool
}

var depPairs = []depPair{

	{producer: "write_file", consumer: "run_command", argMatch: depWriteThenBuild},

	{producer: "write_file", consumer: "start_command", argMatch: depWriteThenBuild},

	{producer: "edit_file", consumer: "run_command", argMatch: depEditThenBuild},
	{producer: "edit_file", consumer: "start_command", argMatch: depEditThenBuild},

	{producer: "multi_edit_file", consumer: "run_command", argMatch: depMultiEditThenBuild},
	{producer: "multi_edit_file", consumer: "start_command", argMatch: depMultiEditThenBuild},

	{producer: "file_ops", consumer: "write_file", argMatch: depMkdirThenWrite},

	{producer: "file_ops", consumer: "edit_file", argMatch: depMkdirThenWrite},

	{producer: "run_command", consumer: "edit_file", argMatch: depCheckoutThenEdit},
	{producer: "run_command", consumer: "multi_edit_file", argMatch: depCheckoutThenEdit},

	{producer: "run_command", consumer: "write_file", argMatch: depCheckoutThenEdit},

	{producer: "run_command", consumer: "run_command", argMatch: depModInitThenGet},

	{producer: "start_command", consumer: "run_command", argMatch: depModInitThenGet},
}

func depWriteThenBuild(_ map[string]interface{}, consumerArgs map[string]interface{}) bool {
	return commandIsBuildLike(consumerArgs)
}

func depEditThenBuild(_ map[string]interface{}, consumerArgs map[string]interface{}) bool {
	return commandIsBuildLike(consumerArgs)
}

func depMultiEditThenBuild(_ map[string]interface{}, consumerArgs map[string]interface{}) bool {
	return commandIsBuildLike(consumerArgs)
}

func depMkdirThenWrite(producerArgs, consumerArgs map[string]interface{}) bool {
	mkdirPath := extractFileOpsMkdirTarget(producerArgs)
	if mkdirPath == "" {
		return false
	}
	writePath := extractStringArg(consumerArgs, "path")
	if writePath == "" {
		writePath = extractStringArg(consumerArgs, "file_path")
	}
	if writePath == "" {
		return false
	}
	return strings.HasPrefix(writePath, mkdirPath+"/") || writePath == mkdirPath
}

func depCheckoutThenEdit(producerArgs, _ map[string]interface{}) bool {
	cmd := strings.ToLower(extractStringArg(producerArgs, "command"))
	return strings.Contains(cmd, "git checkout") || strings.Contains(cmd, "git switch") || strings.Contains(cmd, "git rebase")
}

func depModInitThenGet(producerArgs, consumerArgs map[string]interface{}) bool {
	cmd := strings.ToLower(extractStringArg(producerArgs, "command"))
	if !(strings.Contains(cmd, "go mod init") || strings.Contains(cmd, "go mod tidy") || strings.Contains(cmd, "go mod download")) {
		return false
	}
	consumer := strings.ToLower(extractStringArg(consumerArgs, "command"))
	for _, kw := range []string{"go get", "go build", "go install", "go run", "go test", "go vet", "go mod verify"} {
		if strings.Contains(consumer, kw) {
			return true
		}
	}
	return false
}

var buildCommandPrefixes = []string{
	"go build", "go test", "go vet", "go run", "go install", "go generate",
	"cargo build", "cargo test", "cargo check", "cargo run",
	"npm test", "npm run build", "npm run test",
	"yarn build", "yarn test", "pnpm build", "pnpm test",
	"tsc", "make", "mvn", "gradle", "pytest",
	"python -m build", "pip install", "cmake --build", "bazel build",
}

func commandIsBuildLike(args map[string]interface{}) bool {
	cmd := strings.ToLower(extractStringArg(args, "command"))
	if cmd == "" {
		return false
	}
	for _, seg := range strings.FieldsFunc(cmd, func(r rune) bool {
		return r == '\n' || r == ';' || r == '|' || r == '&'
	}) {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		for _, p := range buildCommandPrefixes {
			if seg == p || strings.HasPrefix(seg, p+" ") {
				return true
			}
		}
	}
	return false
}

func extractStringArg(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	v, ok := args[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func extractFileOpsMkdirTarget(args map[string]interface{}) string {
	if args == nil {
		return ""
	}

	ops, ok := args["operations"]
	if !ok {
		return ""
	}
	arr, ok := ops.([]interface{})
	if !ok {
		return ""
	}
	for _, op := range arr {
		om, ok := op.(map[string]interface{})
		if !ok {
			continue
		}
		action, _ := om["action"].(string)
		if action == "mkdir" {
			if p, ok := om["source"].(string); ok && p != "" {
				return p
			}
			if p, ok := om["destination"].(string); ok && p != "" {
				return p
			}
		}
	}
	return ""
}

type cfDepState struct {
	mu          sync.Mutex
	warnCount   int
	maxWarnings int
}

func newCFDepState() *cfDepState {
	return &cfDepState{
		maxWarnings: 2,
	}
}

type cfDepAction struct {
	tool    string
	args    map[string]interface{}
	batchID int
}

func (s *cfDepState) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warnCount = 0
}
