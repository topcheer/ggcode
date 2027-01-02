package tui2

// Keys added for the Room's batched "finished its turn" row (peers/fleet.go
// flushFinished; owner report 2027-01-02): seats that end a Room-started turn
// without a post inside a short window share one summary row instead of one
// row each. The per-seat row ("%s finished its turn without posting in the
// Room (Enter opens its panel)") stays in each catalog's own file. Registered
// in init() into every language map so TestCatalogKeyParity sees one key set.

func init() {
	add := func(m map[string]string, kv ...string) {
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
	}
	const finishedMany = "%d agents finished their turn without posting in the Room (Enter on an agent opens its panel)"
	add(zhUIStrings,
		finishedMany, "%d 个代理完成了本回合（未在 Room 发言，Enter 选中代理可打开其面板）",
	)
	add(zhTWUIStrings,
		finishedMany, "%d 個代理完成了本回合（未在 Room 發言，Enter 選取代理可開啟其面板）",
	)
	add(jaUIStrings,
		finishedMany, "%d エージェントがターンを終えました（Room に投稿なし。エージェントを選んで Enter でパネルを開けます）",
	)
	add(koUIStrings,
		finishedMany, "%d개 에이전트가 턴을 마쳤습니다 (Room에 글을 남기지 않음, 에이전트에서 Enter로 패널 확인)",
	)
	add(esUIStrings,
		finishedMany, "%d agentes terminaron su turno sin publicar en la Room (Enter en un agente abre su panel)",
	)
	add(frUIStrings,
		finishedMany, "%d agents ont fini leur tour sans publier dans le Room (Enter sur un agent ouvre son panneau)",
	)
	add(deUIStrings,
		finishedMany, "%d Agenten haben ihren Zug beendet, ohne im Room zu posten (Enter auf einen Agenten öffnet sein Panel)",
	)
	add(ruUIStrings,
		finishedMany, "Агенты, завершившие ход без записи в Room: %d (Enter на агенте открывает его панель)",
	)
	add(ptUIStrings,
		finishedMany, "%d agentes terminaram o turno sem postar na Room (Enter em um agente abre o painel)",
	)
	add(viUIStrings,
		finishedMany, "%d agent đã xong lượt mà không gửi vào Room (Enter vào một agent mở bảng của nó)",
	)
}
