package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/uilang"
	"golang.org/x/term"
)

// The line-oriented setup wizard for terminals without a screen frontend
// (TERM=dumb, --plain): numbered menus read line by line, no cursor control,
// no alt screen (tui2-retirement Phase 0 B3, S6#87 - these paths used to
// launch the Bubble Tea wizard, which cannot render there).

// plainOnboardLanguage is one selectable interface language.
type plainOnboardLanguage struct {
	code string
	name string
}

var plainOnboardLanguages = []plainOnboardLanguage{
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

var plainOnboardProtocols = []string{"openai", "anthropic", "ollama"}

var plainOnboardModes = []string{"supervised - ask before risky actions", "bypass - run without prompts"}

// plainOnboardMaxModels bounds the numbered model list the wizard prints.
const plainOnboardMaxModels = 40

// plainOnboardCancelled is returned when the user answers "q" to a prompt.
var plainOnboardCancelled = fmt.Errorf("onboarding cancelled")

// The process streams, as variables so tests can feed the wizard a script.
var (
	plainOnboardStdin  io.Reader = os.Stdin
	plainOnboardStdout io.Writer = os.Stdout
)

// runPlainOnboard drives the wizard: language, vendor, endpoint, API key,
// model, permission mode, A2A - the steps the Bubble Tea wizard has, minus
// the IM adapters (they are configured later through the config file or the
// default frontend). in is consumed one line per question; Enter keeps the
// default shown in brackets, q cancels.
func runPlainOnboard(cfg *config.Config, in *bufio.Reader, out io.Writer) (*onboardOutcome, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is nil")
	}
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "ggcode setup - answer each question; Enter keeps the [default], q cancels.")
	fmt.Fprintln(out, "")

	st := &plainOnboardState{cfg: cfg, in: in, out: out, outcome: &onboardOutcome{A2A: true, Mode: "supervised"}}
	steps := []func() error{st.language, st.provider}
	if custom, err := st.run(steps); err != nil {
		return nil, err
	} else if custom {
		steps = []func() error{st.mode}
	} else {
		steps = []func() error{st.model, st.mode, st.a2a}
	}
	if _, err := st.run(steps); err != nil {
		return nil, err
	}
	return st.outcome, nil
}

// plainOnboardState is the wizard's progress: the questions run in order and
// fill the outcome.
type plainOnboardState struct {
	cfg     *config.Config
	in      *bufio.Reader
	out     io.Writer
	outcome *onboardOutcome
	picked  *plainOnboardProvider
	custom  bool
}

// run executes the steps and reports whether the custom-provider branch was
// taken (it skips the endpoint/model questions the presets have).
func (st *plainOnboardState) run(steps []func() error) (custom bool, err error) {
	for _, step := range steps {
		if err = step(); err != nil {
			return false, err
		}
	}
	return st.custom, nil
}

func (st *plainOnboardState) language() error {
	lang, ok, err := plainOnboardChooseLanguage(st.cfg, st.in, st.out)
	if err != nil || !ok {
		return plainOnboardErr(err)
	}
	st.outcome.Language = lang
	return nil
}

func (st *plainOnboardState) provider() error {
	preset, custom, err := plainOnboardPickProvider(st.cfg, st.in, st.out)
	if err != nil {
		return err
	}
	if custom != nil {
		st.custom = true
		st.outcome.CustomProvider = custom
		return nil
	}
	st.picked = preset
	st.outcome.VendorID = preset.vendor.ID
	st.outcome.EndpointID = preset.endpoint.ID
	st.outcome.APIKey = preset.apiKey
	return nil
}

func (st *plainOnboardState) model() error {
	model, err := plainOnboardPickModel(st.cfg, st.picked, st.in, st.out)
	if err != nil {
		return err
	}
	st.outcome.Model = model
	return nil
}

func (st *plainOnboardState) mode() error {
	mode, err := plainOnboardPickMode(st.in, st.out)
	if err != nil {
		return err
	}
	st.outcome.Mode = mode
	return nil
}

func (st *plainOnboardState) a2a() error {
	enabled, err := plainOnboardPickA2A(st.in, st.out)
	if err != nil {
		return err
	}
	st.outcome.A2A = enabled
	return nil
}

// plainOnboardProvider is the vendor/endpoint/key the user picked.
type plainOnboardProvider struct {
	vendor   config.VendorPreset
	endpoint config.EndpointPreset
	apiKey   string
}

// plainOnboardPickProvider runs the vendor, endpoint and API-key questions.
// Exactly one of the returns is non-nil: the preset choice, or a custom
// provider.
func plainOnboardPickProvider(cfg *config.Config, in *bufio.Reader, out io.Writer) (*plainOnboardProvider, *onboardCustomProvider, error) {
	presets := config.VendorPresets()
	titles := make([]string, 0, len(presets)+1)
	for _, p := range presets {
		titles = append(titles, p.DisplayName)
	}
	titles = append(titles, "Custom provider (OpenAI / Anthropic / Ollama compatible)")
	defVendor := 0
	for i := range presets {
		if presets[i].ID == cfg.Vendor {
			defVendor = i
			break
		}
	}
	idx, ok, err := plainOnboardChoose(in, out, "Provider", titles, defVendor)
	if err != nil || !ok {
		return nil, nil, plainOnboardErr(err)
	}
	if idx == len(presets) {
		custom, err := plainOnboardCustom(in, out)
		return nil, custom, err
	}
	preset := presets[idx]
	endpoint, err := plainOnboardPickEndpoint(cfg, preset, in, out)
	if err != nil {
		return nil, nil, err
	}
	apiKey := ""
	if preset.NeedsAPIKey {
		// APIKeyEnvHint is whatever the vendor's key field holds - for a vendor
		// shipped with a literal key that is the key itself, so only a name
		// that looks like an env var is ever shown.
		hint := ""
		if h := config.PreferredVendorAPIKeyEnvVar(preset.ID); plainOnboardLooksLikeEnvName(h) {
			hint = h
		}
		if apiKey, err = plainOnboardReadSecret(in, out, plainOnboardSecretNote(hint), "api key"); err != nil {
			return nil, nil, err
		}
	}
	return &plainOnboardProvider{vendor: preset, endpoint: endpoint, apiKey: apiKey}, nil, nil
}

func plainOnboardPickEndpoint(cfg *config.Config, preset config.VendorPreset, in *bufio.Reader, out io.Writer) (config.EndpointPreset, error) {
	if len(preset.Endpoints) == 0 {
		return config.EndpointPreset{}, fmt.Errorf("vendor %s has no endpoints", preset.ID)
	}
	chosen := preset.Endpoints[0]
	for _, ep := range preset.Endpoints {
		if ep.ID == preset.DefaultEndpoint {
			chosen = ep
		}
	}
	if len(preset.Endpoints) == 1 {
		return chosen, nil
	}
	names := make([]string, len(preset.Endpoints))
	def := 0
	for i, ep := range preset.Endpoints {
		names[i] = ep.DisplayName + " - " + ep.ID
		if ep.ID == chosen.ID {
			def = i
		}
	}
	idx, ok, err := plainOnboardChoose(in, out, "Endpoint", names, def)
	if err != nil || !ok {
		return config.EndpointPreset{}, plainOnboardErr(err)
	}
	return preset.Endpoints[idx], nil
}

// plainOnboardPickModel lists the preset's models, or the ones discovered
// with the key just entered, and lets the user pick one or type an id.
func plainOnboardPickModel(cfg *config.Config, p *plainOnboardProvider, in *bufio.Reader, out io.Writer) (string, error) {
	ep := p.endpoint
	models := ep.Models
	if len(models) == 0 && ep.DefaultModel != "" {
		models = []string{ep.DefaultModel}
	}
	if p.apiKey != "" {
		resolved := &config.ResolvedEndpoint{
			VendorID: p.vendor.ID, VendorName: p.vendor.DisplayName,
			EndpointID: ep.ID, EndpointName: ep.DisplayName,
			Protocol: ep.Protocol, AuthType: "api_key", BaseURL: ep.BaseURL,
			APIKey: p.apiKey, Model: ep.DefaultModel,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		discovered, err := provider.DiscoverModels(ctx, resolved)
		cancel()
		switch {
		case err != nil:
			fmt.Fprintf(out, "Model discovery failed (%v); pick from the preset list or type a model id.\n", err)
			debug.Log("onboard", "plain wizard: model discovery failed: %v", err)
		case len(discovered) > 0:
			models = discovered
		}
	}
	if len(models) == 0 {
		model, err := plainOnboardRead(in, out, "Model id", "")
		if err != nil {
			return "", err
		}
		if model == "" {
			return "", fmt.Errorf("a model is required")
		}
		return model, nil
	}
	shown := models
	if len(shown) > plainOnboardMaxModels {
		shown = shown[:plainOnboardMaxModels]
	}
	def := 0
	for i, m := range shown {
		if m == cfg.Model {
			def = i
			break
		}
	}
	fmt.Fprintln(out, "Model (number, or type any model id):")
	for i, m := range shown {
		mark := "  "
		if i == def {
			mark = "->"
		}
		fmt.Fprintf(out, "%s %2d. %s\n", mark, i+1, m)
	}
	for {
		line, err := plainOnboardRead(in, out, "Choose", shown[def])
		if err != nil {
			return "", err
		}
		if n, err := strconv.Atoi(line); err == nil {
			if n >= 1 && n <= len(shown) {
				return shown[n-1], nil
			}
			fmt.Fprintf(out, "Enter a number between 1 and %d, or a model id.\n", len(shown))
			continue
		}
		if len(strings.Fields(line)) != 1 {
			fmt.Fprintln(out, "Enter a number from the list or a single model id.")
			continue
		}
		return line, nil
	}
}

// plainOnboardLooksLikeEnvName reports whether s can be an environment
// variable name (and so is safe to print as a hint).
func plainOnboardLooksLikeEnvName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
		default:
			return false
		}
	}
	return true
}

func plainOnboardPickMode(in *bufio.Reader, out io.Writer) (string, error) {
	idx, ok, err := plainOnboardChoose(in, out, "Permission mode", plainOnboardModes, 0)
	if err != nil || !ok {
		return "", plainOnboardErr(err)
	}
	if idx == 1 {
		return "bypass", nil
	}
	return "supervised", nil
}

func plainOnboardPickA2A(in *bufio.Reader, out io.Writer) (bool, error) {
	answer, err := plainOnboardRead(in, out, "Enable A2A (other local agents can send tasks to this one)?", "Y/n")
	if err != nil {
		return false, err
	}
	return !strings.EqualFold(answer, "n") && !strings.EqualFold(answer, "no"), nil
}

// plainOnboardCustom asks for an OpenAI / Anthropic / Ollama compatible
// endpoint and returns the outcome shape applyOnboardingOutcome expects.
func plainOnboardCustom(in *bufio.Reader, out io.Writer) (*onboardCustomProvider, error) {
	pIdx, ok, err := plainOnboardChoose(in, out, "Protocol", plainOnboardProtocols, 0)
	if err != nil || !ok {
		return nil, plainOnboardErr(err)
	}
	name, err := plainOnboardRead(in, out, "Provider name (used as the vendor id)", "custom")
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = "custom"
	}
	baseURL, err := plainOnboardRead(in, out, "Base URL (e.g. https://api.example.com/v1)", "")
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		return nil, fmt.Errorf("a base URL is required for a custom provider")
	}
	apiKey, err := plainOnboardReadSecret(in, out, plainOnboardCustomSecretNote(), "api key")
	if err != nil {
		return nil, err
	}
	model, err := plainOnboardRead(in, out, "Model id", "")
	if err != nil {
		return nil, err
	}
	if model == "" {
		return nil, fmt.Errorf("a model is required")
	}
	return &onboardCustomProvider{Name: name, Protocol: plainOnboardProtocols[pIdx], BaseURL: baseURL, APIKey: apiKey, Model: model}, nil
}

func plainOnboardChooseLanguage(cfg *config.Config, in *bufio.Reader, out io.Writer) (string, bool, error) {
	names := make([]string, len(plainOnboardLanguages))
	for i, l := range plainOnboardLanguages {
		names[i] = l.name + " - " + l.code
	}
	def := 0
	current := string(uilang.NormalizeLanguage(cfg.Language))
	for i, l := range plainOnboardLanguages {
		if l.code == current {
			def = i
			break
		}
	}
	idx, ok, err := plainOnboardChoose(in, out, "Language", names, def)
	if err != nil || !ok {
		return "", false, err
	}
	return plainOnboardLanguages[idx].code, true, nil
}

// plainOnboardChoose prints a numbered menu and returns the chosen index.
// Enter selects def; a number selects that entry (1-based); text that equals
// an option's text before " - " selects it too; q cancels (ok = false).
func plainOnboardChoose(in *bufio.Reader, out io.Writer, title string, options []string, def int) (int, bool, error) {
	if len(options) == 0 {
		return 0, false, fmt.Errorf("%s: nothing to choose from", title)
	}
	if def < 0 || def >= len(options) {
		def = 0
	}
	fmt.Fprintf(out, "%s:\n", title)
	for i, opt := range options {
		mark := "  "
		if i == def {
			mark = "->"
		}
		fmt.Fprintf(out, "%s %2d. %s\n", mark, i+1, opt)
	}
	for {
		line, err := plainOnboardRead(in, out, "Choose", strconv.Itoa(def+1))
		if err != nil {
			return 0, false, err
		}
		if n, err := strconv.Atoi(line); err == nil {
			if n >= 1 && n <= len(options) {
				return n - 1, true, nil
			}
			fmt.Fprintf(out, "Enter a number between 1 and %d.\n", len(options))
			continue
		}
		for i, opt := range options {
			if strings.EqualFold(line, strings.TrimSpace(strings.SplitN(opt, " - ", 2)[0])) {
				return i, true, nil
			}
		}
		fmt.Fprintln(out, "Not an option - enter its number or the exact name.")
	}
}

// plainOnboardRead prints one prompt and returns the trimmed answer, or the
// default when the line is empty. EOF is an error unless the default is
// usable, so a closed stdin cannot spin.
func plainOnboardRead(in *bufio.Reader, out io.Writer, label, def string) (string, error) {
	prompt := label
	if def != "" {
		prompt += " [" + def + "]"
	}
	fmt.Fprintf(out, "%s: ", prompt)
	line, err := in.ReadString('\n')
	return plainOnboardLine(label, def, line, err)
}

// plainOnboardReadSecret reads the API key. On a terminal the input is taken
// with echo switched off (x/term ReadPassword), as the Bubble Tea wizard
// masks the field with bullets: a pty line discipline would otherwise echo
// the typed key into the terminal transcript. Pipes and closed stdin (tests,
// scripts) keep the plain line reader - nothing is echoed there. `name` is
// the short label used in errors, `label` the full prompt.
func plainOnboardReadSecret(in *bufio.Reader, out io.Writer, label, name string) (string, error) {
	fmt.Fprintf(out, "%s: ", label)
	if f, ok := plainOnboardStdin.(*os.File); ok && in.Buffered() == 0 && term.IsTerminal(int(f.Fd())) {
		raw, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(out)
		return plainOnboardLine(name, "", string(raw), err)
	}
	line, err := in.ReadString('\n')
	return plainOnboardLine(name, "", line, err)
}

// plainOnboardSecretNote is the key prompt; whether the input is hidden
// depends on stdin being a terminal.
func plainOnboardSecretNote(hint string) string {
	keeps := "the existing key"
	if hint != "" {
		keeps = hint
	}
	if f, ok := plainOnboardStdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return "API key (input hidden; empty keeps " + keeps + ")"
	}
	return "API key (input is echoed on this terminal; empty keeps " + keeps + ")"
}

func plainOnboardLine(name, def, line string, err error) (string, error) {
	trimmed := strings.TrimSpace(line)
	if err != nil {
		if trimmed == "" {
			if def != "" {
				return def, nil
			}
			return "", fmt.Errorf("reading %s: %w", strings.ToLower(name), err)
		}
	}
	if trimmed == "" {
		return def, nil
	}
	if trimmed == "q" || trimmed == "Q" {
		return "", plainOnboardCancelled
	}
	return trimmed, nil
}

// plainOnboardErr maps the sentinel to the error the caller returns.
func plainOnboardErr(err error) error {
	if err == nil {
		err = plainOnboardCancelled
	}
	return err
}

// runPlainOnboardAndRestart is the plain-terminal variant of the first-run
// handoff: the wizard, then the same apply/persist/re-exec path.
func runPlainOnboardAndRestart(cfg *config.Config, reexec bool) error {
	result, err := runPlainOnboard(cfg, bufio.NewReader(plainOnboardStdin), plainOnboardStdout)
	if err != nil {
		return err
	}
	return finishOnboarding(cfg, result, reexec)
}

// plainOnboardCustomSecretNote is the key prompt of the custom-provider
// branch (no existing key to keep; empty means a local server).
func plainOnboardCustomSecretNote() string {
	if f, ok := plainOnboardStdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return "API key (input hidden; empty for a local server)"
	}
	return "API key (input is echoed on this terminal; empty for a local server)"
}
