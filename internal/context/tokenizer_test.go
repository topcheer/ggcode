package context

import (
	"strings"
	"testing"
)

func TestEstimateTokens(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  int
	}{
		{"empty", "", 1},
		{"ascii_short", "hello", 2},
		{"ascii_long", "hello world", 4},
		{"cjk_short", "你好", 3},
		{"cjk_long", "你好世界", 5},
		{"mixed", "hello你好", 4},
		{"single_ascii", "a", 1},
		{"single_cjk", "中", 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := EstimateTokens(tt.input)
			if got != tt.want {
				t.Errorf("EstimateTokens(%q) = %d, want %d", tt.input, got, tt.want)
			}
		})
	}
}

func TestEstimateTokens_CJKMoreThanASCII(t *testing.T) {
	ascii := EstimateTokens("abcdefgh")
	cjk := EstimateTokens("一二三四五六七八")
	if cjk <= ascii {
		t.Errorf("CJK tokens (%d) should be > ASCII tokens (%d)", cjk, ascii)
	}
}

func BenchmarkEstimateTokens_ASCII(b *testing.B) {
	text := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 500)
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = EstimateTokens(text)
	}
}

func BenchmarkEstimateTokens_CJK(b *testing.B) {
	text := strings.Repeat("敏捷的棕色狐狸跳过了懒狗。", 500)
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = EstimateTokens(text)
	}
}

func BenchmarkEstimateTokens_Mixed(b *testing.B) {
	text := strings.Repeat("function 测试() { return 'hello 世界'; }", 200)
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = EstimateTokens(text)
	}
}
