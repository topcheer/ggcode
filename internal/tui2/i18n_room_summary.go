package tui2

// Keys added for the Room header's per-counter segments (room_view.go
// headerSummary): the counts are composed one by one so a zero counter is
// simply not shown ("0 unread · 0 approvals" on every seat header was noise,
// owner report 2026-12-31). Registered in init() into every language map so
// TestCatalogKeyParity sees one key set; the wording is the corresponding
// half of the former all-in-one " · %d agents · ◆ %d working · ① %d unread ·
// ⚠ %d approvals" entry of each catalog.

func init() {
	add := func(m map[string]string, kv ...string) {
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
	}
	add(zhUIStrings,
		" · %d agents", " · %d 个代理",
		" · ◆ %d working", " · ◆ %d 工作中",
		" · ① %d unread", " · ① %d 未读",
		" · ⚠ %d approvals", " · ⚠ %d 待审批",
	)
	add(zhTWUIStrings,
		" · %d agents", " · %d 個代理",
		" · ◆ %d working", " · ◆ %d 工作中",
		" · ① %d unread", " · ① %d 未讀",
		" · ⚠ %d approvals", " · ⚠ %d 待審批",
	)
	add(jaUIStrings,
		" · %d agents", " · %d エージェント",
		" · ◆ %d working", " · ◆ %d 実行中",
		" · ① %d unread", " · ① %d 未読",
		" · ⚠ %d approvals", " · ⚠ %d 承認待ち",
	)
	add(koUIStrings,
		" · %d agents", " · %d 에이전트",
		" · ◆ %d working", " · ◆ %d 작업 중",
		" · ① %d unread", " · ① %d 안 읽음",
		" · ⚠ %d approvals", " · ⚠ %d 승인 대기",
	)
	add(deUIStrings,
		" · %d agents", " · %d Agenten",
		" · ◆ %d working", " · ◆ %d arbeiten",
		" · ① %d unread", " · ① %d ungelesen",
		" · ⚠ %d approvals", " · ⚠ %d Freigaben",
	)
	add(esUIStrings,
		" · %d agents", " · %d agentes",
		" · ◆ %d working", " · ◆ %d trabajando",
		" · ① %d unread", " · ① %d sin leer",
		" · ⚠ %d approvals", " · ⚠ %d aprobaciones",
	)
	add(frUIStrings,
		" · %d agents", " · %d agents du Room",
		" · ◆ %d working", " · ◆ %d au travail",
		" · ① %d unread", " · ① %d non lus",
		" · ⚠ %d approvals", " · ⚠ %d approbations",
	)
	add(ptUIStrings,
		" · %d agents", " · %d agentes",
		" · ◆ %d working", " · ◆ %d trabalhando",
		" · ① %d unread", " · ① %d não lidos",
		" · ⚠ %d approvals", " · ⚠ %d aprovações",
	)
	add(ruUIStrings,
		" · %d agents", " · %d агентов",
		" · ◆ %d working", " · ◆ %d работают",
		" · ① %d unread", " · ① %d непрочитанных",
		" · ⚠ %d approvals", " · ⚠ %d согласований",
	)
	add(viUIStrings,
		" · %d agents", " · %d agent",
		" · ◆ %d working", " · ◆ %d đang chạy",
		" · ① %d unread", " · ① %d chưa đọc",
		" · ⚠ %d approvals", " · ⚠ %d chờ duyệt",
	)
}
