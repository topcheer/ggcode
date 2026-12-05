package agent

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const importGraphTTL = 5 * time.Minute

type importGraphEntry struct {
	graph   map[string][]string
	modPath string
	builtAt time.Time
}

var importGraphCache struct {
	sync.Mutex
	dir      string
	data     importGraphEntry
	building bool
}

func detectGoBuildTags(workingDir string) []string {
	for _, mf := range []string{"Makefile", "makefile", "GNUmakefile"} {
		data, err := os.ReadFile(filepath.Join(workingDir, mf))
		if err != nil {
			continue
		}
		content := string(data)

		vars := makefileVars(content)
		words := strings.Fields(expandMakefileVars(content, vars))
		for i, w := range words {

			if w == "-tags" && i+1 < len(words) {
				return splitBuildTagList(words[i+1])
			}

			if strings.HasPrefix(w, "-tags=") {
				return splitBuildTagList(strings.TrimPrefix(w, "-tags="))
			}
		}
		break
	}
	return nil
}

func makefileVars(content string) map[string]string {
	vars := map[string]string{}
	for _, ln := range strings.Split(content, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		eq := strings.Index(ln, "=")
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(ln[:eq], ":"), "+"))
		if name == "" || strings.ContainsAny(name, " \t$") {
			continue
		}
		if _, dup := vars[name]; dup {
			continue
		}
		vars[name] = strings.TrimSpace(ln[eq+1:])
	}
	return vars
}

func expandMakefileVars(s string, vars map[string]string) string {
	for pass := 0; pass < 2; pass++ {
		changed := false
		for name, val := range vars {
			ref := "$(" + name + ")"
			if strings.Contains(s, ref) {
				s = strings.ReplaceAll(s, ref, val)
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return s
}

func splitBuildTagList(v string) []string {
	tag := strings.Trim(v, "'\"")
	tags := strings.Split(tag, ",")
	var result []string
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t != "" && !strings.HasPrefix(t, "$") {
			result = append(result, t)
		}
	}
	return result
}
