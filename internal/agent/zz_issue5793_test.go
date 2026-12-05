package agent

import ()

// #5793: scanScopeCreep built its excerpt windows with byte arithmetic
// (start-20 / loc[1]+40 / excerpt[:80]) with no rune-boundary handling -
// the #5775/#5776 family residue at its 4th site. In CJK-mixed agent
// output every window edge lands mid-rune, producing invalid UTF-8 that
// is injected into the provider stream via maybeWarnScopeCreep, and the
// corrupted byte strings also poison the L80 dedup key so one hit can be
// counted multiple times (observed 2 logical signals reported as 4).
// These tests pin the rune-safe form (same as premature_abstract #5776).

const issue5793Sample = "顺便我也会先处理完这个问题因为since I'm already here顺手清理一下不需要的导入语句以及其他的小问题另外I cleaned up the imports也都处理好了"
