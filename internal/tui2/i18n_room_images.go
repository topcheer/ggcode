package tui2

// Keys added for image attachments on Room messages (owner request
// 2027-01-02): the Room composer's paste-to-attach strip (room_view_images.go)
// and the fleet's post-time notices (internal/peers/images.go, shown through
// the host's Translate = this catalog), plus the host's notice for a slash
// command typed with pasted images (cmd/ggcode/fleet_ui.go). Registered in
// init() into every language map so TestCatalogKeyParity sees one key set.

func init() {
	add := func(m map[string]string, kv ...string) {
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
	}
	add(zhUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "%d 张图片已附加 · Enter 发送 · Backspace 移除",
		"Removed %s", "已移除 %s",
		"At most %d images per message · %d not attached", "每条消息最多 %d 张图片 · %d 张未附加",
		"Image not attached: larger than %d MB", "图片未附加：超过 %d MB",
		"Image not attached: not an image file", "图片未附加：不是图片文件",
		"Image not attached: %v", "图片未附加：%v",
		"%d image(s) were not attached: a message carries at most %d", "%d 张图片未附加：一条消息最多 %d 张",
		"%d image(s) were not attached: the file could not be read", "%d 张图片未附加：文件无法读取",
		"Images are not attached to a command · it ran without them", "图片不会附带到命令上 · 命令已执行，未带图片",
	)
	add(zhTWUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "%d 張圖片已附加 · Enter 傳送 · Backspace 移除",
		"Removed %s", "已移除 %s",
		"At most %d images per message · %d not attached", "每則訊息最多 %d 張圖片 · %d 張未附加",
		"Image not attached: larger than %d MB", "圖片未附加：超過 %d MB",
		"Image not attached: not an image file", "圖片未附加：不是圖片檔案",
		"Image not attached: %v", "圖片未附加：%v",
		"%d image(s) were not attached: a message carries at most %d", "%d 張圖片未附加：一則訊息最多 %d 張",
		"%d image(s) were not attached: the file could not be read", "%d 張圖片未附加：檔案無法讀取",
		"Images are not attached to a command · it ran without them", "圖片不會附加到命令上 · 命令已執行，未帶圖片",
	)
	add(jaUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "%d 枚の画像を添付済み · Enter で送信 · Backspace で削除",
		"Removed %s", "%s を削除しました",
		"At most %d images per message · %d not attached", "1 メッセージにつき最大 %d 枚 · %d 枚は添付されませんでした",
		"Image not attached: larger than %d MB", "画像を添付できません：%d MB を超えています",
		"Image not attached: not an image file", "画像を添付できません：画像ファイルではありません",
		"Image not attached: %v", "画像を添付できません：%v",
		"%d image(s) were not attached: a message carries at most %d", "%d 枚の画像は添付されませんでした：1 メッセージにつき最大 %d 枚です",
		"%d image(s) were not attached: the file could not be read", "%d 枚の画像は添付されませんでした：ファイルを読み込めません",
		"Images are not attached to a command · it ran without them", "画像はコマンドには添付されません · 画像なしで実行しました",
	)
	add(koUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "%d개 이미지 첨부됨 · Enter로 전송 · Backspace로 제거",
		"Removed %s", "%s 제거됨",
		"At most %d images per message · %d not attached", "메시지당 최대 %d개 이미지 · %d개 첨부 안 됨",
		"Image not attached: larger than %d MB", "이미지 첨부 안 됨: %d MB 초과",
		"Image not attached: not an image file", "이미지 첨부 안 됨: 이미지 파일이 아닙니다",
		"Image not attached: %v", "이미지 첨부 안 됨: %v",
		"%d image(s) were not attached: a message carries at most %d", "%d개 이미지 첨부 안 됨: 메시지당 최대 %d개",
		"%d image(s) were not attached: the file could not be read", "%d개 이미지 첨부 안 됨: 파일을 읽을 수 없습니다",
		"Images are not attached to a command · it ran without them", "이미지는 명령에 첨부되지 않습니다 · 이미지 없이 실행했습니다",
	)
	add(deUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "%d Bild(er) angehängt · Enter sendet · Backspace entfernt",
		"Removed %s", "%s entfernt",
		"At most %d images per message · %d not attached", "Höchstens %d Bilder pro Nachricht · %d nicht angehängt",
		"Image not attached: larger than %d MB", "Bild nicht angehängt: größer als %d MB",
		"Image not attached: not an image file", "Bild nicht angehängt: keine Bilddatei",
		"Image not attached: %v", "Bild nicht angehängt: %v",
		"%d image(s) were not attached: a message carries at most %d", "%d Bild(er) nicht angehängt: eine Nachricht trägt höchstens %d",
		"%d image(s) were not attached: the file could not be read", "%d Bild(er) nicht angehängt: die Datei konnte nicht gelesen werden",
		"Images are not attached to a command · it ran without them", "Bilder werden nicht an einen Befehl angehängt · er lief ohne sie",
	)
	add(esUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "%d imagen(es) adjunta(s) · Enter envía · Backspace quita",
		"Removed %s", "Quitado %s",
		"At most %d images per message · %d not attached", "Máximo %d imágenes por mensaje · %d sin adjuntar",
		"Image not attached: larger than %d MB", "Imagen sin adjuntar: pesa más de %d MB",
		"Image not attached: not an image file", "Imagen sin adjuntar: no es un archivo de imagen",
		"Image not attached: %v", "Imagen sin adjuntar: %v",
		"%d image(s) were not attached: a message carries at most %d", "%d imagen(es) sin adjuntar: un mensaje lleva como máximo %d",
		"%d image(s) were not attached: the file could not be read", "%d imagen(es) sin adjuntar: no se pudo leer el archivo",
		"Images are not attached to a command · it ran without them", "Las imágenes no se adjuntan a un comando · se ejecutó sin ellas",
	)
	add(frUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "%d image(s) jointe(s) · Enter envoie · Backspace retire",
		"Removed %s", "%s retirée",
		"At most %d images per message · %d not attached", "%d images maximum par message · %d non jointe(s)",
		"Image not attached: larger than %d MB", "Image non jointe : plus de %d Mo",
		"Image not attached: not an image file", "Image non jointe : ce n'est pas un fichier image",
		"Image not attached: %v", "Image non jointe : %v",
		"%d image(s) were not attached: a message carries at most %d", "%d image(s) non jointe(s) : un message en porte au plus %d",
		"%d image(s) were not attached: the file could not be read", "%d image(s) non jointe(s) : le fichier n'a pas pu être lu",
		"Images are not attached to a command · it ran without them", "Les images ne s'attachent pas à une commande · elle a été exécutée sans elles",
	)
	add(ruUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "%d изображений приложено · Enter отправляет · Backspace убирает",
		"Removed %s", "Убрано: %s",
		"At most %d images per message · %d not attached", "Не более %d изображений в сообщении · %d не приложено",
		"Image not attached: larger than %d MB", "Изображение не приложено: больше %d МБ",
		"Image not attached: not an image file", "Изображение не приложено: это не файл изображения",
		"Image not attached: %v", "Изображение не приложено: %v",
		"%d image(s) were not attached: a message carries at most %d", "%d изображений не приложено: сообщение несёт не более %d",
		"%d image(s) were not attached: the file could not be read", "%d изображений не приложено: файл не читается",
		"Images are not attached to a command · it ran without them", "Изображения не прикрепляются к команде · команда выполнена без них",
	)
	add(ptUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "%d imagem(ns) anexada(s) · Enter envia · Backspace remove",
		"Removed %s", "%s removida",
		"At most %d images per message · %d not attached", "No máximo %d imagens por mensagem · %d não anexada(s)",
		"Image not attached: larger than %d MB", "Imagem não anexada: maior que %d MB",
		"Image not attached: not an image file", "Imagem não anexada: não é um arquivo de imagem",
		"Image not attached: %v", "Imagem não anexada: %v",
		"%d image(s) were not attached: a message carries at most %d", "%d imagem(ns) não anexada(s): uma mensagem leva no máximo %d",
		"%d image(s) were not attached: the file could not be read", "%d imagem(ns) não anexada(s): não foi possível ler o arquivo",
		"Images are not attached to a command · it ran without them", "Imagens não são anexadas a um comando · ele rodou sem elas",
	)
	add(viUIStrings,
		"%d image(s) attached · Enter sends · Backspace removes", "Đã đính kèm %d ảnh · Enter gửi · Backspace gỡ",
		"Removed %s", "Đã gỡ %s",
		"At most %d images per message · %d not attached", "Tối đa %d ảnh mỗi tin nhắn · %d ảnh chưa đính kèm",
		"Image not attached: larger than %d MB", "Không đính kèm ảnh: lớn hơn %d MB",
		"Image not attached: not an image file", "Không đính kèm ảnh: không phải tệp ảnh",
		"Image not attached: %v", "Không đính kèm ảnh: %v",
		"%d image(s) were not attached: a message carries at most %d", "%d ảnh chưa đính kèm: một tin nhắn tối đa %d ảnh",
		"%d image(s) were not attached: the file could not be read", "%d ảnh chưa đính kèm: không đọc được tệp",
		"Images are not attached to a command · it ran without them", "Ảnh không được đính kèm vào lệnh · lệnh đã chạy mà không có ảnh",
	)
}
