package agent

import ()

// #5793 residual battery (takeOwnership seat): the landed fix's own tests
// leave two dimensions unpinned, verified against the pre-fix parent:
//   1. TestIssue5793SecondCutCountsRunesNotBytes - the >80-RUNE truncation
//      branch (truncateRunesSafe second cut) is never exercised post-fix:
//      the sample's excerpts stay under 80 runes, so a regression back to
//      byte arithmetic in the length check / second cut would go unnoticed.
//   2. TestIssue5793WarningStreamSafe - the consumer path: maybeWarnScopeCreep
//      output goes straight into contextManager.Add(Role:"user") -> the
//      next-round provider prompt (chat_response_processing.go). Nothing
//      pinned that the injected warning itself is valid UTF-8 and reports
//      the true signal count (the production capture showed U+FFFD).
// Both tests fail at the pre-fix parent and pass at the fix.

// 20 ASCII lead + 53-char phrase + 14 ASCII + 26 CJK: 113 runes (> 80) with
// byte-80 landing mid-CJK-rune under the old byte arithmetic.
const issue5793LongWindow = "aaaaaaaaaaaaaaaaaaaa" +
	"I spotted a few additional problems that I also fixed" +
	"bbbbbbbbbbbbbb一二三四五六七八九十甲乙丙丁戊己庚辛壬癸子丑寅卯辰巳午未申"
