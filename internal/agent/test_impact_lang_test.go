package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLangProfileForFile(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"foo.go", "go"},
		{"foo_test.go", "go"},
		{"foo.ts", "typescript"},
		{"foo.tsx", "typescript"},
		{"foo.js", "typescript"},
		{"foo.jsx", "typescript"},
		{"foo.py", "python"},
		{"foo.rs", "rust"},
		{"Foo.java", "java"},
		{"foo.rb", "ruby"},
		{"Foo.swift", "swift"},
		{"foo.dart", "dart"},
		{"foo.txt", ""},
		{"foo.md", ""},
		{"README", ""},
		{"Makefile", ""},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			p := langProfileForFile(tt.path)
			if tt.want == "" {
				if p != nil {
					t.Errorf("langProfileForFile(%q) = %s, want nil", tt.path, p.Name)
				}
				return
			}
			if p == nil {
				t.Fatalf("langProfileForFile(%q) = nil, want %s", tt.path, tt.want)
			}
			if p.Name != tt.want {
				t.Errorf("langProfileForFile(%q) = %s, want %s", tt.path, p.Name, tt.want)
			}
		})
	}
}

func TestIsTestFile(t *testing.T) {
	tests := []struct {
		lang string
		file string
		want bool
	}{

		{"go", "foo_test.go", true},
		{"go", "foo.go", false},

		{"typescript", "foo.test.ts", true},
		{"typescript", "foo.spec.tsx", true},
		{"typescript", "foo.test.js", true},
		{"typescript", "foo.spec.jsx", true},
		{"typescript", "foo.ts", false},

		{"python", "test_foo.py", true},
		{"python", "foo_test.py", true},
		{"python", "foo.py", false},

		{"rust", "foo_test.rs", true},
		{"rust", "foo.rs", false},

		{"java", "FooTest.java", true},
		{"java", "FooTests.java", true},
		{"java", "Foo.java", false},

		{"ruby", "foo_test.rb", true},
		{"ruby", "foo_spec.rb", true},
		{"ruby", "foo.rb", false},

		{"swift", "FooTests.swift", true},
		{"swift", "Foo.swift", false},

		{"dart", "foo_test.dart", true},
		{"dart", "foo.dart", false},
	}
	for _, tt := range tests {
		t.Run(tt.lang+"/"+tt.file, func(t *testing.T) {
			var profile *langProfile
			for i, p := range allLangProfiles() {
				if p.Name == tt.lang {
					profile = &allLangProfiles()[i]
					break
				}
			}
			if profile == nil {
				t.Fatalf("unknown language: %s", tt.lang)
			}
			got := profile.IsTestFile(tt.file)
			if got != tt.want {
				t.Errorf("%s.IsTestFile(%q) = %v, want %v", tt.lang, tt.file, got, tt.want)
			}
		})
	}
}

func TestTargetedVerifyCommandMulti(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(t *testing.T, dir string)
		filePath string
		wantFn   func(cmd string) bool
	}{
		{
			name: "go file returns go test command",
			setup: func(t *testing.T, dir string) {
				os.WriteFile(filepath.Join(dir, "go.mod"),
					[]byte("module test\n\ngo 1.21\n"), 0o644)
				os.MkdirAll(filepath.Join(dir, "internal", "foo"), 0o755)
			},
			filePath: "internal/foo/bar.go",
			wantFn: func(cmd string) bool {
				return strings.Contains(cmd, "go test")
			},
		},
		{
			name: "typescript with vitest",
			setup: func(t *testing.T, dir string) {
				os.WriteFile(filepath.Join(dir, "package.json"),
					[]byte(`{"devDependencies": {"vitest": "^1.0"}}`), 0o644)
			},
			filePath: "src/foo.ts",
			wantFn: func(cmd string) bool {
				return strings.Contains(cmd, "vitest")
			},
		},
		{
			name: "typescript with jest",
			setup: func(t *testing.T, dir string) {
				os.WriteFile(filepath.Join(dir, "package.json"),
					[]byte(`{"devDependencies": {"jest": "^29.0"}}`), 0o644)
			},
			filePath: "src/foo.ts",
			wantFn: func(cmd string) bool {
				return strings.Contains(cmd, "jest")
			},
		},
		{
			name: "python with pytest",
			setup: func(t *testing.T, dir string) {
				os.WriteFile(filepath.Join(dir, "pyproject.toml"),
					[]byte("[tool.pytest]\n"), 0o644)
			},
			filePath: "src/foo.py",
			wantFn: func(cmd string) bool {
				return strings.Contains(cmd, "pytest")
			},
		},
		{
			name: "rust returns cargo test",
			setup: func(t *testing.T, dir string) {
				os.WriteFile(filepath.Join(dir, "Cargo.toml"),
					[]byte("[package]\nname = \"test\"\n"), 0o644)
			},
			filePath: "src/foo.rs",
			wantFn: func(cmd string) bool {
				return cmd == "cargo test"
			},
		},
		{
			name: "java with maven",
			setup: func(t *testing.T, dir string) {
				os.WriteFile(filepath.Join(dir, "pom.xml"),
					[]byte("<project></project>"), 0o644)
			},
			filePath: "src/main/java/Foo.java",
			wantFn: func(cmd string) bool {
				return strings.Contains(cmd, "mvn")
			},
		},
		{
			name: "java with gradle",
			setup: func(t *testing.T, dir string) {
				os.WriteFile(filepath.Join(dir, "build.gradle"),
					[]byte("apply plugin: 'java'\n"), 0o644)
			},
			filePath: "src/main/java/Foo.java",
			wantFn: func(cmd string) bool {
				return strings.Contains(cmd, "gradle")
			},
		},
		{
			name: "dart with flutter",
			setup: func(t *testing.T, dir string) {
				os.WriteFile(filepath.Join(dir, "pubspec.yaml"),
					[]byte("name: test\ndependencies:\n  flutter:\n    sdk: flutter\n"), 0o644)
			},
			filePath: "lib/foo.dart",
			wantFn: func(cmd string) bool {
				return strings.Contains(cmd, "flutter test")
			},
		},
		{
			name: "swift package",
			setup: func(t *testing.T, dir string) {
				os.WriteFile(filepath.Join(dir, "Package.swift"),
					[]byte("// swift-tools-version:5.0\n"), 0o644)
			},
			filePath: "Sources/Foo/foo.swift",
			wantFn: func(cmd string) bool {
				return cmd == "swift test"
			},
		},
		{
			name:     "unsupported language returns empty",
			setup:    func(t *testing.T, dir string) {},
			filePath: "docs/readme.md",
			wantFn: func(cmd string) bool {
				return cmd == ""
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.setup(t, dir)
			cmd := targetedVerifyCommandMulti(dir, tt.filePath)
			if !tt.wantFn(cmd) {
				t.Errorf("targetedVerifyCommandMulti(%q) = %q, assertion failed", tt.filePath, cmd)
			}
		})
	}
}

func TestDetectJSRunner(t *testing.T) {
	tests := []struct {
		name    string
		pkgJSON string
		want    string
	}{
		{
			name:    "vitest detected",
			pkgJSON: `{"devDependencies": {"vitest": "^1.0.0"}}`,
			want:    "npx vitest run",
		},
		{
			name:    "jest detected",
			pkgJSON: `{"devDependencies": {"jest": "^29.0.0"}}`,
			want:    "npx jest",
		},
		{
			name:    "npm test fallback",
			pkgJSON: `{"scripts": {"test": "node --test"}}`,
			want:    "npm test",
		},
		{
			name:    "no test runner",
			pkgJSON: `{"dependencies": {"express": "^4.0"}}`,
			want:    "",
		},
		{
			name:    "no package.json",
			pkgJSON: "",
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.pkgJSON != "" {
				os.WriteFile(filepath.Join(dir, "package.json"), []byte(tt.pkgJSON), 0o644)
			}
			got := detectJSRunner(dir)
			if got != tt.want {
				t.Errorf("detectJSRunner() = %q, want %q", got, tt.want)
			}
		})
	}
}
