package tui2

// Keys for the status bar's fleet badge (cmd/ggcode/fleet_ui.go
// fleetBadgeText): the counters are composed one by one so a zero counter is
// simply not shown - the badge used to read "◆ 1 working -① 0 unread -⚠ 0
// approvals -Alt+R Room" on every seat's status bar in English only (owner
// report 2027-01-01: the Room header was fixed, the status bar was not).
// Registered in init() into every language map so TestCatalogKeyParity sees
// one key set; the wording follows the Room header's segments.

func init() {
	add := func(m map[string]string, kv ...string) {
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
	}
	add(zhUIStrings,
		"◆ %d working", "◆ %d 工作中",
		"① %d unread", "① %d 未读",
		"⚠ %d approvals", "⚠ %d 待审批",
		"Alt+R Room", "Alt+R Room",
	)
	add(zhTWUIStrings,
		"◆ %d working", "◆ %d 工作中",
		"① %d unread", "① %d 未讀",
		"⚠ %d approvals", "⚠ %d 待審批",
		"Alt+R Room", "Alt+R Room",
	)
	add(jaUIStrings,
		"◆ %d working", "◆ %d 実行中",
		"① %d unread", "① %d 未読",
		"⚠ %d approvals", "⚠ %d 承認待ち",
		"Alt+R Room", "Alt+R Room",
	)
	add(koUIStrings,
		"◆ %d working", "◆ %d 작업 중",
		"① %d unread", "① %d 안 읽음",
		"⚠ %d approvals", "⚠ %d 승인 대기",
		"Alt+R Room", "Alt+R Room",
	)
	add(deUIStrings,
		"◆ %d working", "◆ %d arbeiten",
		"① %d unread", "① %d ungelesen",
		"⚠ %d approvals", "⚠ %d Freigaben",
		"Alt+R Room", "Alt+R Room",
	)
	add(esUIStrings,
		"◆ %d working", "◆ %d trabajando",
		"① %d unread", "① %d sin leer",
		"⚠ %d approvals", "⚠ %d aprobaciones",
		"Alt+R Room", "Alt+R Room",
	)
	add(frUIStrings,
		"◆ %d working", "◆ %d au travail",
		"① %d unread", "① %d non lus",
		"⚠ %d approvals", "⚠ %d approbations",
		"Alt+R Room", "Alt+R Room",
	)
	add(ptUIStrings,
		"◆ %d working", "◆ %d trabalhando",
		"① %d unread", "① %d não lidos",
		"⚠ %d approvals", "⚠ %d aprovações",
		"Alt+R Room", "Alt+R Room",
	)
	add(ruUIStrings,
		"◆ %d working", "◆ %d работают",
		"① %d unread", "① %d непрочитанных",
		"⚠ %d approvals", "⚠ %d согласований",
		"Alt+R Room", "Alt+R Room",
	)
	add(viUIStrings,
		"◆ %d working", "◆ %d đang chạy",
		"① %d unread", "① %d chưa đọc",
		"⚠ %d approvals", "⚠ %d chờ duyệt",
		"Alt+R Room", "Alt+R Room",
	)
}
