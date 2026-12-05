package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type langProfile struct {
	Name            string
	Extensions      []string
	IsTestFile      func(string) bool
	TestFilePaths   func(workingDir, srcFile string) []string
	TargetedTestCmd func(workingDir, srcFile string) string
	FuncRegex       *regexp.Regexp
	SkipFuncNames   *regexp.Regexp
}

var goLangProfile = langProfile{
	Name:       "go",
	Extensions: []string{".go"},
	IsTestFile: func(name string) bool {
		return strings.HasSuffix(name, "_test.go")
	},
	TestFilePaths: func(workingDir, srcFile string) []string {
		base := filepath.Base(srcFile)
		name := strings.TrimSuffix(base, ".go")
		dir := filepath.Dir(srcFile)
		return []string{filepath.Join(dir, name+"_test.go")}
	},
	TargetedTestCmd: func(workingDir, srcFile string) string {
		return goTargetedTestCommand(workingDir, srcFile)
	},
}

var tsFuncRegex = regexp.MustCompile(

	`(?:export\s+(?:async\s+)?(?:function|const)\s+(\w+))|(?:export\s+class\s+(\w+))|(?:^|\n)\s*(?:public|private|protected)?\s*(\w+)\s*\([^)]*\)\s*\{`,
)

var tsSkipFunc = regexp.MustCompile(`^(test|it|describe|beforeEach|afterEach|beforeAll|afterAll|constructor|render|main|default)$`)

var tsLangProfile = langProfile{
	Name:       "typescript",
	Extensions: []string{".ts", ".tsx", ".js", ".jsx"},
	IsTestFile: func(name string) bool {
		lower := strings.ToLower(name)
		return strings.HasSuffix(lower, ".test.ts") ||
			strings.HasSuffix(lower, ".test.tsx") ||
			strings.HasSuffix(lower, ".test.js") ||
			strings.HasSuffix(lower, ".test.jsx") ||
			strings.HasSuffix(lower, ".spec.ts") ||
			strings.HasSuffix(lower, ".spec.tsx") ||
			strings.HasSuffix(lower, ".spec.js") ||
			strings.HasSuffix(lower, ".spec.jsx") ||
			strings.HasSuffix(name, "__tests__.ts") ||
			strings.HasSuffix(name, "__tests__.js")
	},
	TestFilePaths: func(workingDir, srcFile string) []string {
		dir := filepath.Dir(srcFile)
		base := filepath.Base(srcFile)
		ext := filepath.Ext(base)
		nameNoExt := strings.TrimSuffix(base, ext)
		return []string{
			filepath.Join(dir, nameNoExt+".test"+ext),
			filepath.Join(dir, nameNoExt+".spec"+ext),
			filepath.Join(dir, "__tests__", nameNoExt+".test"+ext),
		}
	},
	TargetedTestCmd: func(workingDir, srcFile string) string {
		runner := detectJSRunner(workingDir)
		if runner == "" {
			return ""
		}
		dir := filepath.Dir(srcFile)

		return runner + " " + filepath.ToSlash(dir)
	},
	FuncRegex:     tsFuncRegex,
	SkipFuncNames: tsSkipFunc,
}

func detectJSRunner(workingDir string) string {
	data, err := os.ReadFile(filepath.Join(workingDir, "package.json"))
	if err != nil {
		return ""
	}
	content := string(data)

	if strings.Contains(content, "vitest") {
		return "npx vitest run"
	}

	if strings.Contains(content, "jest") {
		return "npx jest"
	}

	if strings.Contains(content, "\"test\"") {
		return "npm test"
	}
	return ""
}

var pyFuncRegex = regexp.MustCompile(

	`(?:^|\n)\s*(?:async\s+)?def\s+(\w+)`,
)

var pySkipFunc = regexp.MustCompile(`^(__init__|__main__|setUp|tearDown|setUpClass|tearDownClass|main|_.*|test_.*)$`)

var pyLangProfile = langProfile{
	Name:       "python",
	Extensions: []string{".py"},
	IsTestFile: func(name string) bool {
		lower := strings.ToLower(name)
		return strings.HasPrefix(lower, "test_") ||
			strings.HasSuffix(lower, "_test.py") ||
			strings.HasSuffix(lower, "_spec.py")
	},
	TestFilePaths: func(workingDir, srcFile string) []string {
		dir := filepath.Dir(srcFile)
		base := filepath.Base(srcFile)
		name := strings.TrimSuffix(base, ".py")
		testsDir := filepath.Join(dir, "tests")
		return []string{
			filepath.Join(dir, "test_"+name+".py"),
			filepath.Join(dir, name+"_test.py"),
			filepath.Join(testsDir, "test_"+name+".py"),
			filepath.Join(testsDir, name+"_test.py"),
		}
	},
	TargetedTestCmd: func(workingDir, srcFile string) string {

		if fileExists(filepath.Join(workingDir, "pyproject.toml")) ||
			fileExists(filepath.Join(workingDir, "pytest.ini")) ||
			fileExists(filepath.Join(workingDir, "setup.py")) ||
			fileExists(filepath.Join(workingDir, "tox.ini")) {
			dir := filepath.Dir(srcFile)
			return "python -m pytest " + filepath.ToSlash(dir)
		}
		return ""
	},
	FuncRegex:     pyFuncRegex,
	SkipFuncNames: pySkipFunc,
}

var rustFuncRegex = regexp.MustCompile(

	`(?:^|\n)\s*pub\s+(?:async\s+)?fn\s+(\w+)`,
)

var rustSkipFunc = regexp.MustCompile(`^(main|test_.*)$`)

var rustLangProfile = langProfile{
	Name:       "rust",
	Extensions: []string{".rs"},
	IsTestFile: func(name string) bool {

		return strings.HasSuffix(name, "_test.rs") || strings.HasSuffix(name, "test.rs")
	},
	TestFilePaths: func(workingDir, srcFile string) []string {
		dir := filepath.Dir(srcFile)
		base := filepath.Base(srcFile)
		name := strings.TrimSuffix(base, ".rs")
		return []string{
			filepath.Join(dir, name+"_test.rs"),
			filepath.Join(dir, "tests", name+"_test.rs"),
			filepath.Join(filepath.Dir(dir), "tests", name+".rs"),
		}
	},
	TargetedTestCmd: func(workingDir, srcFile string) string {

		if fileExists(filepath.Join(workingDir, "Cargo.toml")) {
			return "cargo test"
		}
		return ""
	},
	FuncRegex:     rustFuncRegex,
	SkipFuncNames: rustSkipFunc,
}

var javaFuncRegex = regexp.MustCompile(

	`(?:public|protected)\s+(?:static\s+)?(?:\w+(?:<[^>]*>)?\s+)+(\w+)\s*\(`,
)

var javaSkipFunc = regexp.MustCompile(`^(main|toString|equals|hashCode|compareTo|setUp|tearDown)$`)

var javaLangProfile = langProfile{
	Name:       "java",
	Extensions: []string{".java"},
	IsTestFile: func(name string) bool {
		return strings.HasSuffix(name, "Test.java") ||
			strings.HasSuffix(name, "Tests.java") ||
			strings.HasSuffix(name, "IT.java") ||
			strings.HasSuffix(name, "Spec.java")
	},
	TestFilePaths: func(workingDir, srcFile string) []string {
		dir := filepath.Dir(srcFile)
		base := filepath.Base(srcFile)
		name := strings.TrimSuffix(base, ".java")

		testDir := dir
		if i := strings.Index(dir, filepath.Join("src", "main", "java")); i >= 0 {
			testDir = dir[:i] + filepath.Join("src", "test", "java") + dir[i+len(filepath.Join("src", "main", "java")):]
		}
		return []string{
			filepath.Join(testDir, name+"Test.java"),
			filepath.Join(testDir, name+"Tests.java"),
			filepath.Join(testDir, name+"IT.java"),
		}
	},
	TargetedTestCmd: func(workingDir, srcFile string) string {
		base := filepath.Base(srcFile)
		name := strings.TrimSuffix(base, ".java")
		if fileExists(filepath.Join(workingDir, "pom.xml")) {
			return "mvn test -Dtest=" + name + "Test"
		}
		if fileExists(filepath.Join(workingDir, "build.gradle")) ||
			fileExists(filepath.Join(workingDir, "build.gradle.kts")) {
			return "gradle test --tests *" + name + "Test"
		}
		return ""
	},
	FuncRegex:     javaFuncRegex,
	SkipFuncNames: javaSkipFunc,
}

var rubyFuncRegex = regexp.MustCompile(

	`(?:^|\n)\s*def\s+(?:self\.)?(\w+)`,
)

var rubySkipFunc = regexp.MustCompile(`^(initialize|test_.*)$`)

var rubyLangProfile = langProfile{
	Name:       "ruby",
	Extensions: []string{".rb"},
	IsTestFile: func(name string) bool {
		return strings.HasSuffix(name, "_test.rb") || strings.HasSuffix(name, "_spec.rb")
	},
	TestFilePaths: func(workingDir, srcFile string) []string {
		dir := filepath.Dir(srcFile)
		base := filepath.Base(srcFile)
		name := strings.TrimSuffix(base, ".rb")
		return []string{
			filepath.Join(dir, name+"_test.rb"),
			filepath.Join(dir, name+"_spec.rb"),
			filepath.Join(dir, "test", name+"_test.rb"),
			filepath.Join(dir, "spec", name+"_spec.rb"),
		}
	},
	TargetedTestCmd: func(workingDir, srcFile string) string {
		dir := filepath.Dir(srcFile)

		isRSpecProject := fileExists(filepath.Join(workingDir, ".rspec")) ||
			fileExists(filepath.Join(workingDir, "spec"))
		for _, seg := range strings.Split(filepath.ToSlash(dir), "/") {
			if seg == "spec" {
				isRSpecProject = true
			}
		}
		if isRSpecProject && strings.HasSuffix(srcFile, "_spec.rb") {
			return "rspec " + filepath.ToSlash(srcFile)
		}
		return "bundle exec rake test"
	},
	FuncRegex:     rubyFuncRegex,
	SkipFuncNames: rubySkipFunc,
}

var swiftFuncRegex = regexp.MustCompile(

	`(?:^|\n)\s*(?:public\s+|static\s+|class\s+)*func\s+(\w+)`,
)

var swiftSkipFunc = regexp.MustCompile(`^(main|setUp|tearDown|test.*)$`)

var swiftLangProfile = langProfile{
	Name:       "swift",
	Extensions: []string{".swift"},
	IsTestFile: func(name string) bool {
		return strings.HasSuffix(name, "Tests.swift") || strings.HasSuffix(name, "Test.swift")
	},
	TestFilePaths: func(workingDir, srcFile string) []string {
		dir := filepath.Dir(srcFile)
		base := filepath.Base(srcFile)
		name := strings.TrimSuffix(base, ".swift")
		return []string{
			filepath.Join(dir, name+"Tests.swift"),
			filepath.Join(dir, "Tests", name+"Tests.swift"),
		}
	},
	TargetedTestCmd: func(workingDir, srcFile string) string {

		if fileExists(filepath.Join(workingDir, "Package.swift")) {
			return "swift test"
		}

		return ""
	},
	FuncRegex:     swiftFuncRegex,
	SkipFuncNames: swiftSkipFunc,
}

var dartFuncRegex = regexp.MustCompile(

	`(?:^|\n)\s*(?:static\s+)?(?:\w+(?:<[^>]*>)?\s+)?(\w+)\s*\([^)]*\)\s*(?:async\s*)?\{`,
)

var dartSkipFunc = regexp.MustCompile(`^(main|setUp|tearDown|test.*)$`)

var dartLangProfile = langProfile{
	Name:       "dart",
	Extensions: []string{".dart"},
	IsTestFile: func(name string) bool {
		return strings.HasSuffix(name, "_test.dart")
	},
	TestFilePaths: func(workingDir, srcFile string) []string {
		dir := filepath.Dir(srcFile)
		base := filepath.Base(srcFile)
		name := strings.TrimSuffix(base, ".dart")

		abs := srcFile
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(workingDir, abs)
		}
		if rel, err := filepath.Rel(workingDir, abs); err == nil && strings.HasPrefix(rel, "lib"+string(filepath.Separator)) {

			sub := strings.TrimSuffix(strings.TrimPrefix(rel, "lib"+string(filepath.Separator)), ".dart")
			return []string{
				filepath.Join("test", sub+"_test.dart"),
				filepath.Join(dir, name+"_test.dart"),
			}
		}
		return []string{
			filepath.Join(dir, name+"_test.dart"),
			filepath.Join(dir, "test", name+"_test.dart"),
		}
	},
	TargetedTestCmd: func(workingDir, srcFile string) string {
		dir := filepath.Dir(srcFile)
		if fileExists(filepath.Join(workingDir, "pubspec.yaml")) {

			data, err := os.ReadFile(filepath.Join(workingDir, "pubspec.yaml"))
			if err == nil && strings.Contains(string(data), "flutter") {
				return "flutter test " + filepath.ToSlash(dir)
			}
			return "dart test " + filepath.ToSlash(dir)
		}
		return ""
	},
	FuncRegex:     dartFuncRegex,
	SkipFuncNames: dartSkipFunc,
}

var controlFlowKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true,
	"catch": true, "else": true, "do": true, "try": true,
	"return": true, "new": true, "delete": true, "await": true,
	"yield": true, "match": true, "loop": true, "when": true,
	"case": true, "break": true, "continue": true, "throw": true,
	"finally": true, "async": true, "class": true, "interface": true,
	"type": true, "enum": true, "import": true, "export": true,
	"from": true, "const": true, "let": true, "var": true,
	"function": true, "void": true, "bool": true, "int": true,
	"double": true, "String": true, "dynamic": true, "Object": true,
}

func allLangProfiles() []langProfile {
	return []langProfile{
		goLangProfile,
		tsLangProfile,
		pyLangProfile,
		rustLangProfile,
		javaLangProfile,
		rubyLangProfile,
		swiftLangProfile,
		dartLangProfile,
	}
}

func langProfileForFile(filePath string) *langProfile {
	ext := strings.ToLower(filepath.Ext(filePath))
	if ext == "" {
		return nil
	}
	for i, p := range allLangProfiles() {
		for _, e := range p.Extensions {
			if ext == e {
				return &allLangProfiles()[i]
			}
		}
	}
	return nil
}

func targetedVerifyCommandMulti(workingDir, filePath string) string {
	profile := langProfileForFile(filePath)
	if profile == nil {
		return ""
	}
	return profile.TargetedTestCmd(workingDir, filePath)
}
