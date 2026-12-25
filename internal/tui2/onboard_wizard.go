package tui2

import (
	"fmt"
	"strings"
	"sync"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"

	"github.com/topcheer/ggcode/internal/config"
)

// OnboardCustomProvider is the custom endpoint entered in the native onboarding
// wizard. The cmd layer applies it to ggcode's config in the same way as the
// legacy Bubble Tea wizard.
type OnboardCustomProvider struct {
	Name     string
	Protocol string
	BaseURL  string
	APIKey   string
	Model    string
}

// OnboardSelection is the outcome of the native opentui onboarding wizard.
type OnboardSelection struct {
	Language       string
	VendorID       string
	EndpointID     string
	APIKey         string
	Model          string
	Mode           string
	CustomProvider *OnboardCustomProvider
}

type owStep int

const (
	owLanguage owStep = iota
	owVendor
	owCustomName
	owCustomProtocol
	owCustomURL
	owCustomKey
	owCustomModel
	owEndpoint
	owAPIKey
	owModel
	owModelCustom
	owMode
	owSummary
)

// onboardLanguages lists the codes the wizard offers, under their native
// names: every catalog language (L2). Each offered code has a tui2 catalog, so
// the choice renders - the tui2-retirement audit S5#66 defect was a wizard
// choice that rendered as English. zh-CN stays the stored Simplified code
// (the wizard persists l.code; CanonicalLanguage maps it to zh). The wizard's
// own copy follows the selected language too (L2b f3, option A): every step
// title, prompt, hint and label is a catalog key that tr looks up first, and
// the language picked on the first step applies from the next step on.
var onboardLanguages = []struct {
	code string
	name string
}{
	{"en", "English"},
	{"zh-CN", "简体中文"},
	{"zh-TW", "繁體中文"},
	{"ja", "日本語"},
	{"ko", "한국어"},
	{"es", "Español"},
	{"fr", "Français"},
	{"de", "Deutsch"},
	{"ru", "Русский"},
	{"pt", "Português"},
	{"vi", "Tiếng Việt"},
}

var onboardProtocols = []string{"openai", "anthropic", "ollama"}

// rootPadding frames the step card: one blank row above and below it, two
// columns on each side. onboardCardWidth reads the horizontal part.
var rootPadding = core.Symmetric(1, 2)

// onboardModes lists the permission modes with the label and the description
// the picker and the review show. Label and description are catalog keys
// ("Supervised" / "Bypass" are the shell's mode names too), the zh text the
// inline fallback.
var onboardModes = []struct {
	value   string
	label   string
	labelZh string
	desc    string
	descZh  string
}{
	{"supervised", "Supervised", "监督模式", "Ask before risky tools", "高风险工具执行前询问"},
	{"bypass", "Bypass", "绕过模式", "Auto-approve safe edits, warn on dangerous", "自动批准安全编辑，危险操作仍警告"},
}

type onboardWizard struct {
	app     *opentui.App
	cfg     *config.Config
	theme   Theme
	step    owStep
	history []owStep

	lang           string
	presets        []config.VendorPreset
	vendor         config.VendorPreset
	custom         OnboardCustomProvider
	customProtocol string
	endpoint       config.EndpointPreset
	apiKey         string
	model          string
	mode           string

	// screenW is the terminal width the app's resize hook last reported; the
	// step card's width derives from it (cardWidth).
	screenW int

	mu     sync.Mutex
	result *OnboardSelection
	done   bool
}

// normalizeWizardLang maps a configured language onto a wizard row: a code
// CanonicalLanguage accepts lands on its row (pt-BR -> pt, zh-Hant -> zh-TW,
// chinese -> zh-CN), anything else on English.
func normalizeWizardLang(lang string) string {
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return "en"
	}
	canon, ok := CanonicalLanguage(lang)
	if !ok {
		return "en"
	}
	if canon == "zh" {
		return "zh-CN"
	}
	return canon
}

// tr renders a wizard string for the selected language. The catalogs come
// first (L2b f3, option A): the English text is the catalog key, so es / ja /
// ko / ... read their catalog and zh-TW reads Traditional copy. The inline zh
// pair - the Simplified copy the wizard shipped with - stays as the fallback
// for a key a catalog does not carry, then English. zh-CN is the wizard's
// stored code for Simplified; the registry keys that catalog zh.
func (w *onboardWizard) tr(en, zh string) string {
	if t := trUILang(wizardCatalogLang(w.lang), en); t != en {
		return t
	}
	if strings.HasPrefix(strings.ToLower(w.lang), "zh") {
		return zh
	}
	return en
}

// wizardCatalogLang is the catalog key for a wizard language code: the
// canonical code, except that the stored Simplified "zh-CN" reads the zh
// catalog. English and unknown codes stay as they are (a nil-catalog lookup
// renders the key verbatim).
func wizardCatalogLang(lang string) string {
	if canon, ok := CanonicalLanguage(lang); ok {
		return canon
	}
	return lang
}

func (w *onboardWizard) push(next owStep) {
	w.history = append(w.history, w.step)
	w.step = next
	w.render()
}

func (w *onboardWizard) back() {
	if len(w.history) == 0 {
		w.cancel()
		return
	}
	w.step = w.history[len(w.history)-1]
	w.history = w.history[:len(w.history)-1]
	w.render()
}

func (w *onboardWizard) cancel() {
	w.finish(nil)
}

func (w *onboardWizard) finish(sel *OnboardSelection) {
	w.mu.Lock()
	w.result = sel
	w.done = true
	w.mu.Unlock()
	w.app.Quit()
}

func (w *onboardWizard) outcome() (*OnboardSelection, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.result, w.done
}

func newOnboardWizard(cfg *config.Config, screen tcell.Screen) (*opentui.App, *onboardWizard) {
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	theme, _ := ThemeByName(cfg.UI.Theme)
	w := &onboardWizard{
		cfg:            cfg,
		theme:          theme,
		step:           owLanguage,
		lang:           normalizeWizardLang(cfg.Language),
		presets:        config.VendorPresets(),
		customProtocol: "openai",
		mode:           normalizeWizardMode(cfg.DefaultMode),
	}
	w.app = opentui.New(opentui.Options{Screen: screen, Mouse: true, Title: "ggcode setup"})
	km := w.app.Keymap()
	km.Bind("esc", "onboard.back")
	km.On("onboard.back", w.back)
	// The card's width follows the terminal width (cardWidth). The hook runs
	// before the first frame with the real size and again on every resize,
	// where App.Size would still report the previous frame's buffer.
	w.app.OnResize(func(width, _ int) {
		w.screenW = width
		w.render()
	})
	w.render()
	return w.app, w
}

// onboardCardDesignWidth is the step card's width on a terminal that fits it;
// a narrower terminal gets 96% of the root's inner width instead.
const onboardCardDesignWidth = 84

// cardWidth is the width render() gives the step card: onboardCardWidth of
// the terminal width the resize hook reported, or of App.Size before the
// first report. The explicit width takes the place of the MaxWidth clamp:
// go-opentui measures a node's children at its explicit Width minus its
// padding (layout/flex.go measure: outerW - Padding.Horizontal()) and clamps
// the outer size afterwards, so an 84-wide card clamped to 72 on an 80-column
// terminal was measured at 80 columns but drawn at 68. Only the 2 + 2 padding
// comes off: the border is drawn in the outermost padding cells and is not
// part of the layout (render()'s Padding assignment replaces the border bump
// NewBox adds to the padding). A subtitle that fit 80 but wrapped at 68 then
// drew a line the card had not reserved and the hint row landed on the bottom
// border (L2b F1 N4). The en API-key prompt (exactly 80 columns by
// uniseg.StringWidth - textutil.Width, what the text node measures with;
// go-runewidth gives the same) and the ko one (71) are that case: both fit
// the 80-column measure and wrap at the 68-column draw. The ja prompt is 88
// - it wrapped at measure and draw alike. With
// the clamped width set up front, measure and draw see the same column count
// at every width; MaxWidth stays as the guard for a width that has not
// caught up with a resize yet.
func (w *onboardWizard) cardWidth() int {
	screenW := w.screenW
	if screenW <= 0 {
		screenW, _ = w.app.Size()
	}
	return onboardCardWidth(screenW)
}

// onboardCardWidth is the step card's width on a screenW-column terminal: the
// design width, or 96% of the root's inner width (the root pads two columns
// on each side) - the value MaxWidth clamps the card to - whichever is smaller.
func onboardCardWidth(screenW int) int {
	if screenW <= 0 {
		return onboardCardDesignWidth
	}
	inner := max(1, screenW-rootPadding.Horizontal())
	w := int(float64(inner) * 96 / 100)
	if w > onboardCardDesignWidth {
		w = onboardCardDesignWidth
	}
	return max(1, w)
}

func normalizeWizardMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "bypass", "autopilot":
		return "bypass"
	default:
		return "supervised"
	}
}

func (w *onboardWizard) title() string {
	switch w.step {
	case owLanguage:
		return w.tr("Choose language", "选择语言")
	case owVendor:
		return w.tr("Choose provider", "选择服务商")
	case owCustomName:
		return w.tr("Custom provider name", "自定义服务商名称")
	case owCustomProtocol:
		return w.tr("Custom provider protocol", "自定义服务商协议")
	case owCustomURL:
		return w.tr("Custom provider base URL", "自定义服务商 Base URL")
	case owCustomKey:
		return w.tr("Custom provider API key", "自定义服务商 API Key")
	case owCustomModel:
		return w.tr("Custom provider model", "自定义服务商模型")
	case owEndpoint:
		return w.tr("Choose endpoint", "选择端点")
	case owAPIKey:
		return w.tr("API key", "API Key")
	case owModel:
		return w.tr("Choose model", "选择模型")
	case owModelCustom:
		return w.tr("Enter model name", "输入模型名称")
	case owMode:
		return w.tr("Permission mode", "权限模式")
	case owSummary:
		return w.tr("Review and save", "检查并保存")
	}
	return w.tr("Setup", "初始化")
}

func (w *onboardWizard) subtitle() string {
	switch w.step {
	case owLanguage:
		return w.tr("Pick the interface language. You can change it later with /lang.", "选择界面语言，之后可用 /lang 修改。")
	case owVendor:
		return w.tr("Pick a built-in provider or configure a custom endpoint.", "选择内置服务商，或配置自定义端点。")
	case owCustomName:
		return w.tr("A display name for the custom provider.", "给自定义服务商起个名字。")
	case owCustomProtocol:
		return w.tr("Wire protocol used by the endpoint.", "端点使用的协议。")
	case owCustomURL:
		return w.tr("Base URL, for example https://api.example.com/v1", "Base URL，例如 https://api.example.com/v1")
	case owCustomKey:
		return w.tr("Paste the API key. Leave empty to use an environment variable.", "粘贴 API Key；留空则使用环境变量。")
	case owCustomModel:
		return w.tr("Default model for the custom endpoint.", "自定义端点的默认模型。")
	case owEndpoint:
		return w.tr("Choose the endpoint under this provider.", "选择该服务商下的端点。")
	case owAPIKey:
		return w.tr("Paste the API key. Leave empty to keep the existing key or environment variable.", "粘贴 API Key；留空则保留现有 Key 或环境变量。")
	case owModel:
		return w.tr("Pick a model or enter a custom model name.", "选择模型，或输入自定义模型名称。")
	case owModelCustom:
		return w.tr("Type the exact model id.", "输入完整的模型 ID。")
	case owMode:
		return w.tr("Choose how tool approvals work. Change it any time with Shift+Tab.", "选择工具审批模式，随时可用 Shift+Tab 修改。")
	case owSummary:
		return w.tr("Review the setup before saving and restarting.", "保存并重启前检查配置。")
	}
	return ""
}

func (w *onboardWizard) hint() string {
	switch w.step {
	case owSummary:
		return w.tr("↑↓ move · enter save · esc back", "↑↓ 移动 · Enter 保存 · Esc 返回")
	case owVendor, owEndpoint, owModel, owMode, owLanguage, owCustomProtocol:
		return w.tr("↑↓ move · enter select · esc back", "↑↓ 移动 · Enter 选择 · Esc 返回")
	default:
		return w.tr("type value · enter next · esc back", "输入内容 · Enter 下一步 · Esc 返回")
	}
}

func (w *onboardWizard) render() {
	th := w.theme
	root := w.app.Root()
	root.ClearChildren()
	root.Style.Direction = core.Column
	root.Style.Width = core.Percent(100)
	root.Style.Height = core.Percent(100)
	root.Style.Justify = core.JustifyCenter
	root.Style.AlignItems = core.AlignCenter
	root.Style.Padding = rootPadding
	root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}

	card := widgets.NewBox("onboard.card", widgets.BoxOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		Border:      true,
		BorderStyle: core.Style{Fg: th.Accent},
	})
	card.Style.Width = core.Px(w.cardWidth())
	card.Style.MaxWidth = core.Percent(96)
	card.Style.Direction = core.Column
	card.Style.Padding = core.Symmetric(1, 2)
	card.Style.Gap = 1

	card.AddChild(widgets.NewText("onboard.title", widgets.TextOptions{
		Text:  "ggcode \u00b7 " + w.tr("Setup", "初始化") + " \u2014 " + w.title(),
		Style: core.Style{Fg: th.Accent, Bold: true},
		Wrap:  textutil.NoWrap,
	}).Node)
	card.AddChild(widgets.NewText("onboard.subtitle", widgets.TextOptions{
		Text:  w.subtitle(),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.WrapWord,
	}).Node)

	switch w.step {
	case owLanguage:
		w.addSelect(card, w.languageItems(), w.languageIndex(), func(item widgets.SelectItem) {
			w.lang = item.ID
			w.push(owVendor)
		})
	case owVendor:
		w.addSelect(card, w.vendorItems(), 0, func(item widgets.SelectItem) {
			if item.ID == "__custom__" {
				w.custom = OnboardCustomProvider{Protocol: w.customProtocol}
				// Drop any built-in vendor picked earlier on this path so the
				// summary/selection reflect only the custom provider.
				w.vendor = config.VendorPreset{}
				w.endpoint = config.EndpointPreset{}
				w.apiKey = ""
				w.model = ""
				w.push(owCustomName)
				return
			}
			for _, p := range w.presets {
				if p.ID != item.ID {
					continue
				}
				w.vendor = p
				w.endpoint = p.Endpoints[0]
				for _, ep := range p.Endpoints {
					if ep.ID == p.DefaultEndpoint {
						w.endpoint = ep
						break
					}
				}
				w.model = w.endpoint.DefaultModel
				w.apiKey = ""
				// A custom provider started earlier and abandoned via Esc must not
				// win in selection()/summaryText() (both prefer custom when its
				// name and base URL are set), otherwise the saved selection had an
				// empty VendorID/APIKey and the review showed the stale provider.
				w.custom = OnboardCustomProvider{}
				w.push(owEndpoint)
				return
			}
		})
	case owCustomName:
		w.addInput(card, "custom.provider.name", "My provider", w.custom.Name, false, func(v string) {
			v = strings.TrimSpace(v)
			if v == "" {
				return
			}
			w.custom.Name = v
			w.push(owCustomProtocol)
		})
	case owCustomProtocol:
		items := make([]widgets.SelectItem, 0, len(onboardProtocols))
		for _, p := range onboardProtocols {
			items = append(items, widgets.SelectItem{ID: p, Label: p})
		}
		idx := 0
		for i, p := range onboardProtocols {
			if p == w.customProtocol {
				idx = i
			}
		}
		w.addSelect(card, items, idx, func(item widgets.SelectItem) {
			w.customProtocol = item.ID
			w.custom.Protocol = item.ID
			w.push(owCustomURL)
		})
	case owCustomURL:
		w.addInput(card, "custom.provider.url", "https://api.example.com/v1", w.custom.BaseURL, false, func(v string) {
			v = strings.TrimSpace(v)
			if v == "" {
				return
			}
			w.custom.BaseURL = v
			w.push(owCustomKey)
		})
	case owCustomKey:
		w.addInput(card, "custom.provider.key", w.tr("API key (optional)", "API Key（可选）"), w.custom.APIKey, true, func(v string) {
			w.custom.APIKey = strings.TrimSpace(v)
			w.push(owCustomModel)
		})
	case owCustomModel:
		w.addInput(card, "custom.provider.model", "model-id", w.custom.Model, false, func(v string) {
			v = strings.TrimSpace(v)
			if v == "" {
				return
			}
			w.custom.Model = v
			w.push(owMode)
		})
	case owEndpoint:
		items := make([]widgets.SelectItem, 0, len(w.vendor.Endpoints))
		idx := 0
		for i, ep := range w.vendor.Endpoints {
			label := ep.DisplayName
			if strings.TrimSpace(label) == "" {
				label = ep.ID
			}
			items = append(items, widgets.SelectItem{ID: ep.ID, Label: label, Description: ep.Protocol + " \u00b7 " + ep.BaseURL})
			if ep.ID == w.endpoint.ID {
				idx = i
			}
		}
		w.addSelect(card, items, idx, func(item widgets.SelectItem) {
			for _, ep := range w.vendor.Endpoints {
				if ep.ID == item.ID {
					w.endpoint = ep
					w.model = ep.DefaultModel
					if w.model == "" && len(ep.Models) > 0 {
						w.model = ep.Models[0]
					}
					w.push(owAPIKey)
					return
				}
			}
		})
	case owAPIKey:
		placeholder := w.tr("paste API key (optional)", "粘贴 API Key（可选）")
		if w.vendor.APIKeyEnvHint != "" {
			placeholder = "${" + w.vendor.APIKeyEnvHint + "}"
		}
		w.addInput(card, "onboard.apikey", placeholder, w.apiKey, true, func(v string) {
			w.apiKey = strings.TrimSpace(v)
			w.push(owModel)
		})
	case owModel:
		items, idx := w.modelItems()
		w.addSelect(card, items, idx, func(item widgets.SelectItem) {
			if item.ID == "__custom__" {
				w.push(owModelCustom)
				return
			}
			w.model = item.ID
			w.push(owMode)
		})
	case owModelCustom:
		w.addInput(card, "onboard.model.custom", w.tr("model id", "模型 ID"), w.model, false, func(v string) {
			v = strings.TrimSpace(v)
			if v == "" {
				return
			}
			w.model = v
			w.push(owMode)
		})
	case owMode:
		items := make([]widgets.SelectItem, 0, len(onboardModes))
		idx := 0
		for i, m := range onboardModes {
			items = append(items, widgets.SelectItem{ID: m.value, Label: w.tr(m.label, m.labelZh), Description: w.tr(m.desc, m.descZh)})
			if m.value == w.mode {
				idx = i
			}
		}
		w.addSelect(card, items, idx, func(item widgets.SelectItem) {
			w.mode = item.ID
			w.push(owSummary)
		})
	case owSummary:
		card.AddChild(widgets.NewText("onboard.summary", widgets.TextOptions{
			Text:  w.summaryText(),
			Style: core.Style{Fg: th.Text},
			Wrap:  textutil.WrapWord,
		}).Node)
		w.addSelect(card, []widgets.SelectItem{
			{ID: "save", Label: w.tr("Save and continue", "保存并继续")},
			{ID: "back", Label: w.tr("Back", "返回上一步")},
			{ID: "cancel", Label: w.tr("Cancel", "取消")},
		}, 0, func(item widgets.SelectItem) {
			switch item.ID {
			case "save":
				w.finish(w.selection())
			case "back":
				w.back()
			default:
				w.cancel()
			}
		})
	}

	card.AddChild(widgets.NewText("onboard.hint", widgets.TextOptions{
		Text:  w.hint(),
		Style: core.Style{Fg: th.Muted, Dim: true},
		Wrap:  textutil.NoWrap,
	}).Node)
	root.AddChild(card)
	w.app.RequestRender()
}

func (w *onboardWizard) languageItems() []widgets.SelectItem {
	items := make([]widgets.SelectItem, 0, len(onboardLanguages))
	for _, l := range onboardLanguages {
		items = append(items, widgets.SelectItem{ID: l.code, Label: l.name})
	}
	return items
}

func (w *onboardWizard) languageIndex() int {
	for i, l := range onboardLanguages {
		if l.code == w.lang {
			return i
		}
	}
	return 0
}

func (w *onboardWizard) vendorItems() []widgets.SelectItem {
	items := make([]widgets.SelectItem, 0, len(w.presets)+1)
	for _, p := range w.presets {
		items = append(items, widgets.SelectItem{ID: p.ID, Label: p.DisplayName, Description: p.ID})
	}
	items = append(items, widgets.SelectItem{ID: "__custom__", Label: w.tr("Custom provider…", "自定义服务商…"), Description: w.tr("OpenAI/Anthropic/Ollama URL", "OpenAI/Anthropic/Ollama 地址")})
	return items
}

func (w *onboardWizard) modelItems() ([]widgets.SelectItem, int) {
	models := append([]string(nil), w.endpoint.Models...)
	if w.endpoint.DefaultModel != "" && !containsString(models, w.endpoint.DefaultModel) {
		models = append([]string{w.endpoint.DefaultModel}, models...)
	}
	if len(models) == 0 {
		return []widgets.SelectItem{{ID: "__custom__", Label: w.tr("Enter model name…", "输入模型名称…")}}, 0
	}
	items := make([]widgets.SelectItem, 0, len(models)+1)
	idx := 0
	for i, m := range models {
		items = append(items, widgets.SelectItem{ID: m, Label: m})
		if m == w.model {
			idx = i
		}
	}
	items = append(items, widgets.SelectItem{ID: "__custom__", Label: w.tr("Custom model…", "自定义模型…")})
	return items, idx
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func (w *onboardWizard) summaryText() string {
	var b strings.Builder
	if w.custom.Name != "" && w.custom.BaseURL != "" {
		fmt.Fprintf(&b, "%s: %s (%s)\n", w.tr("Provider", "服务商"), w.custom.Name, w.custom.Protocol)
		fmt.Fprintf(&b, "%s: %s\n", w.tr("Base URL", "Base URL"), w.custom.BaseURL)
		fmt.Fprintf(&b, "%s: %s\n", w.tr("Model", "模型"), w.custom.Model)
	} else {
		vendorName := w.vendor.DisplayName
		if vendorName == "" {
			vendorName = w.vendor.ID
		}
		fmt.Fprintf(&b, "%s: %s\n", w.tr("Provider", "服务商"), vendorName)
		fmt.Fprintf(&b, "%s: %s\n", w.tr("Endpoint", "端点"), w.endpoint.ID)
		fmt.Fprintf(&b, "%s: %s\n", w.tr("Model", "模型"), w.model)
	}
	key := w.tr("(unchanged)", "（保持不变）")
	if strings.TrimSpace(w.apiKey) != "" {
		key = w.tr("(new key)", "（新 Key）")
	} else if strings.TrimSpace(w.custom.APIKey) != "" {
		key = w.tr("(new key)", "（新 Key）")
	}
	fmt.Fprintf(&b, "%s: %s\n", w.tr("API key", "API Key"), key)
	fmt.Fprintf(&b, "%s: %s\n", w.tr("Mode", "权限模式"), w.modeLabel())
	fmt.Fprintf(&b, "%s: %s\n", w.tr("Language", "语言"), onboardLanguageName(w.lang))
	return strings.TrimRight(b.String(), "\n")
}

// modeLabel is the review's name for the chosen permission mode: the catalog
// label the picker shows ("Supervised" / "监督模式" ...), the stored value
// itself for a mode the wizard does not list.
func (w *onboardWizard) modeLabel() string {
	for _, m := range onboardModes {
		if m.value == w.mode {
			return w.tr(m.label, m.labelZh)
		}
	}
	return w.mode
}

// onboardLanguageName is the native name the language picker shows for a
// wizard language code (English, 简体中文, ...), the code itself if it is not
// one of the offered rows. Native names are deliberately untranslated.
func onboardLanguageName(code string) string {
	for _, l := range onboardLanguages {
		if l.code == code {
			return l.name
		}
	}
	return code
}

func (w *onboardWizard) selection() *OnboardSelection {
	sel := &OnboardSelection{
		Language: w.lang,
		Mode:     normalizeWizardMode(w.mode),
	}
	if w.custom.Name != "" && w.custom.BaseURL != "" {
		cp := w.custom
		if cp.Protocol == "" {
			cp.Protocol = w.customProtocol
		}
		sel.CustomProvider = &cp
		sel.Model = cp.Model
		return sel
	}
	sel.VendorID = w.vendor.ID
	sel.EndpointID = w.endpoint.ID
	sel.APIKey = w.apiKey
	sel.Model = strings.TrimSpace(w.model)
	if sel.Model == "" {
		sel.Model = w.endpoint.DefaultModel
	}
	if sel.Model == "" && len(w.endpoint.Models) > 0 {
		sel.Model = w.endpoint.Models[0]
	}
	return sel
}

func (w *onboardWizard) addSelect(parent *core.Node, items []widgets.SelectItem, selected int, onSelect func(widgets.SelectItem)) {
	th := w.theme
	sel := widgets.NewSelect("onboard.select", widgets.SelectOptions{
		Items:         items,
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Fg: th.Accent, Bold: true},
		HoverStyle:    core.Style{Fg: th.Accent},
		Description:   core.Style{Fg: th.Muted},
		Padding:       core.Symmetric(0, 1),
		MaxVisible:    12,
		OnSelect:      func(item widgets.SelectItem, _ int) { onSelect(item) },
	})
	sel.Node.Style.Width = core.Percent(100)
	if selected > 0 && selected < len(items) {
		sel.SetSelected(selected)
	}
	parent.AddChild(sel.Node)
	w.app.Focus(sel.Node)
}

func (w *onboardWizard) addInput(parent *core.Node, id, placeholder, value string, mask bool, onSubmit func(string)) {
	th := w.theme
	in := widgets.NewInput(id, widgets.InputOptions{
		Style:       core.Style{Fg: th.Text, Bg: th.Bg},
		FocusStyle:  core.Style{Fg: th.Text, Bg: th.Bg},
		CursorStyle: core.Style{Fg: th.Bg, Bg: th.Accent},
		Placeholder: placeholder,
		Value:       value,
		OnSubmit:    onSubmit,
		OnCancel:    w.back,
	})
	if mask {
		in.Mask = '\u2022'
	}
	in.Node.Style.Width = core.Percent(100)
	parent.AddChild(in.Node)
	w.app.Focus(in.Node)
}

// RunOnboardingWizard runs the native opentui first-run setup and returns the
// chosen provider/endpoint/key/model/mode. Cancellation returns an error so the
// caller can exit without writing a partial config.
func RunOnboardingWizard(cfg *config.Config) (*OnboardSelection, error) {
	app, w := newOnboardWizard(cfg, nil)
	if err := app.Run(); err != nil {
		return nil, err
	}
	sel, done := w.outcome()
	if !done || sel == nil {
		return nil, fmt.Errorf("onboard cancelled")
	}
	return sel, nil
}
