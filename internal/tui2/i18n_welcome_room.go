package tui2

// Keys added for the welcome block's Room-mode hint (welcome.go): the
// empty-session guide never said Room mode exists (owner report 2026-12-31).
// Registered in init() into every language map so TestCatalogKeyParity sees
// one key set.

func init() {
	add := func(m map[string]string, kv ...string) {
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
	}
	add(zhUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room 开启多代理 Room 模式 · /agent <名称> 添加一个座席 · Alt+B 看板",
		"/room: a Room of agents · /agent <name> adds a seat", "/room：多代理 Room 模式 · /agent <名称> 添加座席",
		"/room: a Room of agents", "/room：多代理 Room 模式",
	)
	add(zhTWUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room 開啟多代理 Room 模式 · /agent <名稱> 新增一個座席 · Alt+B 看板",
		"/room: a Room of agents · /agent <name> adds a seat", "/room：多代理 Room 模式 · /agent <名稱> 新增座席",
		"/room: a Room of agents", "/room：多代理 Room 模式",
	)
	add(jaUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room でエージェントの Room を開始 · /agent <名前> でシートを追加 · Alt+B ボード",
		"/room: a Room of agents · /agent <name> adds a seat", "/room：エージェントの Room · /agent <名前> でシートを追加",
		"/room: a Room of agents", "/room：エージェントの Room",
	)
	add(koUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room으로 에이전트 Room을 시작 · /agent <이름>으로 시트 추가 · Alt+B 보드",
		"/room: a Room of agents · /agent <name> adds a seat", "/room: 에이전트 Room · /agent <이름>으로 시트 추가",
		"/room: a Room of agents", "/room: 에이전트 Room",
	)
	add(deUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room schaltet einen Room mit Agenten ein · /agent <Name> fügt einen Seat hinzu · Alt+B Board",
		"/room: a Room of agents · /agent <name> adds a seat", "/room: ein Room mit Agenten · /agent <Name> fügt einen Seat hinzu",
		"/room: a Room of agents", "/room: ein Room mit Agenten",
	)
	add(esUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room activa un Room de agentes · /agent <nombre> añade un asiento · Alt+B tablero",
		"/room: a Room of agents · /agent <name> adds a seat", "/room: un Room de agentes · /agent <nombre> añade un asiento",
		"/room: a Room of agents", "/room: un Room de agentes",
	)
	add(frUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room active un Room d'agents · /agent <nom> ajoute un siège · Alt+B tableau",
		"/room: a Room of agents · /agent <name> adds a seat", "/room : un Room d'agents · /agent <nom> ajoute un siège",
		"/room: a Room of agents", "/room : un Room d'agents",
	)
	add(ptUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room ativa um Room de agentes · /agent <nome> adiciona um assento · Alt+B quadro",
		"/room: a Room of agents · /agent <name> adds a seat", "/room: um Room de agentes · /agent <nome> adiciona um assento",
		"/room: a Room of agents", "/room: um Room de agentes",
	)
	add(ruUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room включает Room с агентами · /agent <имя> добавляет место · Alt+B доска",
		"/room: a Room of agents · /agent <name> adds a seat", "/room: Room с агентами · /agent <имя> добавляет место",
		"/room: a Room of agents", "/room: Room с агентами",
	)
	add(viUIStrings,
		"/room turns on a Room of agents · /agent <name> adds a seat · Alt+B board", "/room bật Room nhiều agent · /agent <tên> thêm một seat · Alt+B bảng",
		"/room: a Room of agents · /agent <name> adds a seat", "/room: Room nhiều agent · /agent <tên> thêm seat",
		"/room: a Room of agents", "/room: Room nhiều agent",
	)
}
