package tui2

// Catalog keys for /mcp answers|answer|discard (slash_mcp_answers.go). The
// keys register into every language map from init() so TestCatalogKeyParity
// sees the same key set in each; a key that already exists is a collision
// with an established translation and panics here instead of silently
// overwriting it.

// uiStringCatalogs is every per-language map, in registry order (i18n.go).
var uiStringCatalogs = []map[string]string{
	zhUIStrings, zhTWUIStrings, jaUIStrings, koUIStrings, esUIStrings,
	frUIStrings, deUIStrings, ruUIStrings, ptUIStrings, viUIStrings,
}

// registerUIStrings adds one topic's keys, keyed by language, to the
// catalogs. The slice position of each language is fixed (uiStringCatalogs
// order); a missing translation is a parity failure the test reports. A key
// that already exists is a collision with an established translation: the
// existing entry stays and the pair is recorded for
// TestTopicCatalogsRegisterWithoutCollisions (a panic here would take the
// whole TUI down over a translation).
func registerUIStrings(perLang map[string]map[string]string) {
	for i, cat := range uiStringCatalogs {
		lang := uiStringLangs[i]
		keys, ok := perLang[lang]
		if !ok {
			continue // parity: "missing key" names the language
		}
		for k, v := range keys {
			if _, exists := cat[k]; exists {
				uiStringCollisions = append(uiStringCollisions, lang+"\x00"+k)
				continue
			}
			cat[k] = v
		}
	}
}

// uiStringCollisions lists "lang\x00key" pairs a topic catalog tried to
// register over an existing key (see registerUIStrings).
var uiStringCollisions []string

// uiStringLangs is the registry order of uiStringCatalogs.
var uiStringLangs = []string{"zh", "zh-TW", "ja", "ko", "es", "fr", "de", "ru", "pt", "vi"}

var mcpAnswerUIStrings = map[string]map[string]string{
	"zh": {
		"MCP answers are unavailable in this session.":                                                                   "此会话中无法使用 MCP 答复功能。",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "没有待处理的 MCP 答复。（在 MCP 服务器提问时按 Esc 会将其排入此处。）",
		"Pending MCP answers: %d":                                                                                        "待处理的 MCP 答复：%d",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  服务器='%s' 工具=%s %s 后过期",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "用以下命令答复：/mcp answer <id> <text>（多字段轮次：/mcp answer --json <id> '{...}'）",
		"Discard with: /mcp discard <id>":                                                                                "丢弃用：/mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "用法：/mcp answer <id> <text...>（或 /mcp answer --json '<id> {以请求键为键的对象}'）",
		"usage: /mcp answer <id> <text...>":                                                                              "用法：/mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "缺少待答复的 id；用 /mcp answers 查看",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "--json 载荷缺少 id：当前有 %d 个待答复项；请在 --json 后给出 id（/mcp answer --json <id> '{...}'）",
		"no pending MCP answer %q; list with /mcp answers":                                                               "没有待答复的 MCP 项 %q；用 /mcp answers 查看",
		"building answer: %v":                                                                                            "构造答复时出错：%v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s 失败：%v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "MCP 答复 %s 已接受；服务器又提了一个追问——新的待答复项 %s 已入队（见 /mcp answers）。",
		"MCP answer %s resumed and completed:\n%s": "MCP 答复 %s 已恢复并完成：\n%s",
		"(empty tool result)":                      "（空的工具结果）",
		"usage: /mcp discard <id>":                 "用法：/mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "没有待答复的 MCP 项 %q（可能已过期或已被丢弃）",
		"Discarded pending MCP answer %s.":                                         "已丢弃待处理的 MCP 答复 %s。",
	},
	"zh-TW": {
		"MCP answers are unavailable in this session.":                                                                   "此工作階段中無法使用 MCP 回覆功能。",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "沒有待處理的 MCP 回覆。（在 MCP 伺服器提問時按 Esc 會將其排入此處。）",
		"Pending MCP answers: %d":                                                                                        "待處理的 MCP 回覆：%d",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  伺服器='%s' 工具=%s %s 後過期",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "用以下指令回覆：/mcp answer <id> <text>（多欄位輪次：/mcp answer --json <id> '{...}'）",
		"Discard with: /mcp discard <id>":                                                                                "捨棄用：/mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "用法：/mcp answer <id> <text...>（或 /mcp answer --json '<id> {以請求鍵為鍵的物件}'）",
		"usage: /mcp answer <id> <text...>":                                                                              "用法：/mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "缺少待回覆的 id；用 /mcp answers 查看",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "--json 酬載缺少 id：目前有 %d 個待回覆項；請在 --json 後給出 id（/mcp answer --json <id> '{...}'）",
		"no pending MCP answer %q; list with /mcp answers":                                                               "沒有待回覆的 MCP 項 %q；用 /mcp answers 查看",
		"building answer: %v":                                                                                            "建構回覆時出錯：%v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s 失敗：%v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "MCP 回覆 %s 已接受；伺服器又提出了一個追問——新的待回覆項 %s 已入列（見 /mcp answers）。",
		"MCP answer %s resumed and completed:\n%s": "MCP 回覆 %s 已恢復並完成：\n%s",
		"(empty tool result)":                      "（空的工具結果）",
		"usage: /mcp discard <id>":                 "用法：/mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "沒有待回覆的 MCP 項 %q（可能已過期或已被捨棄）",
		"Discarded pending MCP answer %s.":                                         "已捨棄待處理的 MCP 回覆 %s。",
	},
	"ja": {
		"MCP answers are unavailable in this session.":                                                                   "このセッションでは MCP の回答機能を利用できません。",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "保留中の MCP 回答はありません。（MCP サーバーの質問で Esc を押すとここに追加されます。）",
		"Pending MCP answers: %d":                                                                                        "保留中の MCP 回答：%d 件",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  サーバー='%s' ツール=%s 有効期限あと%s",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "回答するには：/mcp answer <id> <text>（複数フィールドのラウンド：/mcp answer --json <id> '{...}'）",
		"Discard with: /mcp discard <id>":                                                                                "破棄するには：/mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "使い方：/mcp answer <id> <text...>（または /mcp answer --json '<id> {リクエストキーをキーとしたオブジェクト}'）",
		"usage: /mcp answer <id> <text...>":                                                                              "使い方：/mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "保留中の id が指定されていません。/mcp answers で一覧できます",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "--json ペイロードに id がありません：保留中の回答が %d 件あります。--json の後に id を指定してください（/mcp answer --json <id> '{...}'）",
		"no pending MCP answer %q; list with /mcp answers":                                                               "保留中の MCP 回答 %q はありません。/mcp answers で一覧できます",
		"building answer: %v":                                                                                            "回答の組み立てエラー：%v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s に失敗しました：%v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "MCP 回答 %s を受け付けました。サーバーが追加の質問をしたため、新しい保留中の回答 %s をキューに入れました（/mcp answers を参照）。",
		"MCP answer %s resumed and completed:\n%s": "MCP 回答 %s を再開し、完了しました：\n%s",
		"(empty tool result)":                      "（空のツール結果）",
		"usage: /mcp discard <id>":                 "使い方：/mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "保留中の MCP 回答 %q はありません（期限切れか、すでに破棄された可能性があります）",
		"Discarded pending MCP answer %s.":                                         "保留中の MCP 回答 %s を破棄しました。",
	},
	"ko": {
		"MCP answers are unavailable in this session.":                                                                   "이 세션에서는 MCP 응답 기능을 사용할 수 없습니다.",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "대기 중인 MCP 응답이 없습니다. (MCP 서버 질문에서 Esc를 누르면 여기에 대기합니다.)",
		"Pending MCP answers: %d":                                                                                        "대기 중인 MCP 응답: %d개",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  서버='%s' 도구=%s %s 후 만료",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "응답 방법: /mcp answer <id> <text>   (다중 필드 라운드: /mcp answer --json <id> '{...}')",
		"Discard with: /mcp discard <id>":                                                                                "취소 방법: /mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "사용법: /mcp answer <id> <text...> (또는 /mcp answer --json '<id> {요청 키로 키가 지정된 객체}')",
		"usage: /mcp answer <id> <text...>":                                                                              "사용법: /mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "대기 id가 지정되지 않았습니다. 목록은 /mcp answers에서 확인하십시오",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "--json 페이로드에 id가 없습니다: 대기 중인 응답이 %d개 있습니다. --json 뒤에 id를 지정하십시오 (/mcp answer --json <id> '{...}')",
		"no pending MCP answer %q; list with /mcp answers":                                                               "대기 중인 MCP 응답 %q이(가) 없습니다. 목록은 /mcp answers에서 확인하십시오",
		"building answer: %v":                                                                                            "응답 작성 오류: %v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s 실패: %v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "MCP 응답 %s이(가) 수락되었습니다. 서버가 후속 질문을 하여 새 대기 응답 %s이(가) 대기열에 추가되었습니다 (/mcp answers 참고).",
		"MCP answer %s resumed and completed:\n%s": "MCP 응답 %s이(가) 재개되어 완료되었습니다:\n%s",
		"(empty tool result)":                      "(빈 도구 결과)",
		"usage: /mcp discard <id>":                 "사용법: /mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "대기 중인 MCP 응답 %q이(가) 없습니다 (만료되었거나 이미 취소되었을 수 있음)",
		"Discarded pending MCP answer %s.":                                         "대기 중인 MCP 응답 %s을(를) 취소했습니다.",
	},
	"es": {
		"MCP answers are unavailable in this session.":                                                                   "Las respuestas MCP no están disponibles en esta sesión.",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "No hay respuestas MCP pendientes. (Esc en una pregunta de un servidor MCP la deja en cola aquí.)",
		"Pending MCP answers: %d":                                                                                        "Respuestas MCP pendientes: %d",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  servidor='%s' herramienta=%s caduca en %s",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "Responda con: /mcp answer <id> <text>   (rondas de varios campos: /mcp answer --json <id> '{...}')",
		"Discard with: /mcp discard <id>":                                                                                "Descarte con: /mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "uso: /mcp answer <id> <text...> (o /mcp answer --json '<id> {objeto con claves por solicitud}')",
		"usage: /mcp answer <id> <text...>":                                                                              "uso: /mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "falta el id pendiente; enumere con /mcp answers",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "carga --json sin id: hay %d respuestas pendientes activas; indique el id tras --json (/mcp answer --json <id> '{...}')",
		"no pending MCP answer %q; list with /mcp answers":                                                               "no hay respuesta MCP pendiente %q; enumere con /mcp answers",
		"building answer: %v":                                                                                            "al construir la respuesta: %v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s falló: %v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "Respuesta MCP %s aceptada; el servidor hizo una pregunta de seguimiento: nueva respuesta pendiente %s en cola (ver /mcp answers).",
		"MCP answer %s resumed and completed:\n%s": "Respuesta MCP %s reanudada y completada:\n%s",
		"(empty tool result)":                      "(resultado de herramienta vacío)",
		"usage: /mcp discard <id>":                 "uso: /mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "no hay respuesta MCP pendiente %q (puede haber caducado o ya haberse descartado)",
		"Discarded pending MCP answer %s.":                                         "Respuesta MCP pendiente %s descartada.",
	},
	"fr": {
		"MCP answers are unavailable in this session.":                                                                   "Les réponses MCP ne sont pas disponibles dans cette session.",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "Aucune réponse MCP en attente. (Échap sur une question d'un serveur MCP la met en file d'attente ici.)",
		"Pending MCP answers: %d":                                                                                        "Réponses MCP en attente : %d",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  serveur='%s' outil=%s expire dans %s",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "Répondez avec : /mcp answer <id> <text>   (tours multi-champs : /mcp answer --json <id> '{...}')",
		"Discard with: /mcp discard <id>":                                                                                "Rejetez avec : /mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "usage : /mcp answer <id> <text...> (ou /mcp answer --json '<id> {objet indexé par clé de requête}')",
		"usage: /mcp answer <id> <text...>":                                                                              "usage : /mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "id en attente manquant ; liste avec /mcp answers",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "charge utile --json sans id : %d réponses en attente actives ; donnez l'id après --json (/mcp answer --json <id> '{...}')",
		"no pending MCP answer %q; list with /mcp answers":                                                               "aucune réponse MCP en attente %q ; liste avec /mcp answers",
		"building answer: %v":                                                                                            "construction de la réponse : %v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s a échoué : %v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "Réponse MCP %s acceptée ; le serveur a posé une question de suivi — nouvelle réponse en attente %s mise en file (voir /mcp answers).",
		"MCP answer %s resumed and completed:\n%s": "Réponse MCP %s reprise et terminée :\n%s",
		"(empty tool result)":                      "(résultat d'outil vide)",
		"usage: /mcp discard <id>":                 "usage : /mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "aucune réponse MCP en attente %q (elle a peut-être expiré ou a déjà été rejetée)",
		"Discarded pending MCP answer %s.":                                         "Réponse MCP en attente %s rejetée.",
	},
	"de": {
		"MCP answers are unavailable in this session.":                                                                   "MCP-Antworten sind in dieser Sitzung nicht verfügbar.",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "Keine ausstehenden MCP-Antworten. (Esc bei einer Frage eines MCP-Servers reiht sie hier ein.)",
		"Pending MCP answers: %d":                                                                                        "Ausstehende MCP-Antworten: %d",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  Server='%s' Tool=%s läuft ab in %s",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "Antworten mit: /mcp answer <id> <text>   (Runden mit mehreren Feldern: /mcp answer --json <id> '{...}')",
		"Discard with: /mcp discard <id>":                                                                                "Verwerfen mit: /mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "Verwendung: /mcp answer <id> <text...> (oder /mcp answer --json '<id> {nach Anfrage-Schlüssel gegliedertes Objekt}')",
		"usage: /mcp answer <id> <text...>":                                                                              "Verwendung: /mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "ausstehende ID fehlt; auflisten mit /mcp answers",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "--json-Nutzlast ohne ID: %d ausstehende Antworten aktiv; die ID nach --json angeben (/mcp answer --json <id> '{...}')",
		"no pending MCP answer %q; list with /mcp answers":                                                               "keine ausstehende MCP-Antwort %q; auflisten mit /mcp answers",
		"building answer: %v":                                                                                            "Antwortaufbau: %v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s fehlgeschlagen: %v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "MCP-Antwort %s akzeptiert; der Server hat eine Nachfrage gestellt – neue ausstehende Antwort %s eingereiht (siehe /mcp answers).",
		"MCP answer %s resumed and completed:\n%s": "MCP-Antwort %s fortgesetzt und abgeschlossen:\n%s",
		"(empty tool result)":                      "(leeres Tool-Ergebnis)",
		"usage: /mcp discard <id>":                 "Verwendung: /mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "keine ausstehende MCP-Antwort %q (möglicherweise abgelaufen oder bereits verworfen)",
		"Discarded pending MCP answer %s.":                                         "Ausstehende MCP-Antwort %s verworfen.",
	},
	"ru": {
		"MCP answers are unavailable in this session.":                                                                   "Ответы MCP недоступны в этом сеансе.",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "Нет отложенных ответов MCP. (Esc на вопрос сервера MCP ставит его в очередь здесь.)",
		"Pending MCP answers: %d":                                                                                        "Отложенные ответы MCP: %d",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  сервер='%s' инструмент=%s истекает через %s",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "Ответьте командой: /mcp answer <id> <text>   (многополевые раунды: /mcp answer --json <id> '{...}')",
		"Discard with: /mcp discard <id>":                                                                                "Отменить: /mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "использование: /mcp answer <id> <text...> (или /mcp answer --json '<id> {объект с ключами запросов}')",
		"usage: /mcp answer <id> <text...>":                                                                              "использование: /mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "не указан id отложенного ответа; список: /mcp answers",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "полезная нагрузка --json без id: активно отложенных ответов — %d; укажите id после --json (/mcp answer --json <id> '{...}')",
		"no pending MCP answer %q; list with /mcp answers":                                                               "нет отложенного ответа MCP %q; список: /mcp answers",
		"building answer: %v":                                                                                            "построение ответа: %v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s: ошибка: %v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "Ответ MCP %s принят; сервер задал уточняющий вопрос — новый отложенный ответ %s в очереди (см. /mcp answers).",
		"MCP answer %s resumed and completed:\n%s": "Ответ MCP %s возобновлён и завершён:\n%s",
		"(empty tool result)":                      "(пустой результат инструмента)",
		"usage: /mcp discard <id>":                 "использование: /mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "нет отложенного ответа MCP %q (возможно, истёк или уже отменён)",
		"Discarded pending MCP answer %s.":                                         "Отложенный ответ MCP %s отменён.",
	},
	"pt": {
		"MCP answers are unavailable in this session.":                                                                   "As respostas MCP não estão disponíveis nesta sessão.",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "Não há respostas MCP pendentes. (Esc numa pergunta de um servidor MCP coloca-a na fila aqui.)",
		"Pending MCP answers: %d":                                                                                        "Respostas MCP pendentes: %d",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  servidor='%s' ferramenta=%s expira em %s",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "Responda com: /mcp answer <id> <text>   (rondas de vários campos: /mcp answer --json <id> '{...}')",
		"Discard with: /mcp discard <id>":                                                                                "Descarte com: /mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "uso: /mcp answer <id> <text...> (ou /mcp answer --json '<id> {objeto com chaves por pedido}')",
		"usage: /mcp answer <id> <text...>":                                                                              "uso: /mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "falta o id pendente; liste com /mcp answers",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "carga --json sem id: há %d respostas pendentes ativas; indique o id após --json (/mcp answer --json <id> '{...}')",
		"no pending MCP answer %q; list with /mcp answers":                                                               "não há resposta MCP pendente %q; liste com /mcp answers",
		"building answer: %v":                                                                                            "ao construir a resposta: %v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s falhou: %v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "Resposta MCP %s aceita; o servidor fez uma pergunta de acompanhamento — nova resposta pendente %s na fila (ver /mcp answers).",
		"MCP answer %s resumed and completed:\n%s": "Resposta MCP %s retomada e concluída:\n%s",
		"(empty tool result)":                      "(resultado de ferramenta vazio)",
		"usage: /mcp discard <id>":                 "uso: /mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "não há resposta MCP pendente %q (pode ter expirado ou já ter sido descartada)",
		"Discarded pending MCP answer %s.":                                         "Resposta MCP pendente %s descartada.",
	},
	"vi": {
		"MCP answers are unavailable in this session.":                                                                   "Trả lời MCP không khả dụng trong phiên này.",
		"No pending MCP answers. (Esc on an MCP server question queues it here.)":                                        "Không có câu trả lời MCP đang chờ. (Nhấn Esc khi máy chủ MCP hỏi sẽ đưa câu hỏi vào đây.)",
		"Pending MCP answers: %d":                                                                                        "Câu trả lời MCP đang chờ: %d",
		"  %s  server='%s' tool=%s expires in %s":                                                                        "  %s  máy chủ='%s' công cụ=%s hết hạn sau %s",
		"Answer with: /mcp answer <id> <text>   (multi-field rounds: /mcp answer --json <id> '{...}')":                   "Trả lời bằng: /mcp answer <id> <text>   (vòng nhiều trường: /mcp answer --json <id> '{...}')",
		"Discard with: /mcp discard <id>":                                                                                "Bỏ bằng: /mcp discard <id>",
		"usage: /mcp answer <id> <text...> (or /mcp answer --json '<id> {request-keyed object}')":                        "cách dùng: /mcp answer <id> <text...> (hoặc /mcp answer --json '<id> {đối tượng khóa theo yêu cầu}')",
		"usage: /mcp answer <id> <text...>":                                                                              "cách dùng: /mcp answer <id> <text...>",
		"missing pending id; list with /mcp answers":                                                                     "thiếu id đang chờ; liệt kê bằng /mcp answers",
		"--json payload without id: %d pending answers live; pass the id after --json (/mcp answer --json <id> '{...}')": "tải trọng --json không có id: đang có %d câu trả lời chờ; hãy đưa id sau --json (/mcp answer --json <id> '{...}')",
		"no pending MCP answer %q; list with /mcp answers":                                                               "không có câu trả lời MCP đang chờ %q; liệt kê bằng /mcp answers",
		"building answer: %v":                                                                                            "xây dựng câu trả lời: %v",
		"mcp answer %s failed: %v":                                                                                       "mcp answer %s thất bại: %v",
		"MCP answer %s accepted; the server asked a follow-up question — new pending answer %s queued (see /mcp answers).": "Đã chấp nhận câu trả lời MCP %s; máy chủ hỏi thêm — câu trả lời chờ mới %s đã vào hàng đợi (xem /mcp answers).",
		"MCP answer %s resumed and completed:\n%s": "Câu trả lời MCP %s đã tiếp tục và hoàn tất:\n%s",
		"(empty tool result)":                      "(kết quả công cụ rỗng)",
		"usage: /mcp discard <id>":                 "cách dùng: /mcp discard <id>",
		"no pending MCP answer %q (it may have expired or been discarded already)": "không có câu trả lời MCP đang chờ %q (có thể đã hết hạn hoặc đã bị bỏ)",
		"Discarded pending MCP answer %s.":                                         "Đã bỏ câu trả lời MCP đang chờ %s.",
	},
}

func init() { registerUIStrings(mcpAnswerUIStrings) }
