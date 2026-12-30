package im

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
)

type AdapterController struct {
	cancel context.CancelFunc
}

// ErrUnsupportedPlatform is returned by the factory for an adapter whose
// platform is not a canonical registry ID (no start case). Startup logs and
// skips such an adapter; an explicit start (the IM form, /im start) reports
// it instead of reading as a success that starts nothing.
var ErrUnsupportedPlatform = errors.New("unsupported IM platform")

type startableSink interface {
	Sink
	Start(context.Context)
}

func (c *AdapterController) Stop() {
	if c == nil || c.cancel == nil {
		return
	}
	c.cancel()
}

func StartCurrentBindingAdapter(parent context.Context, cfg config.IMConfig, mgr *Manager) (*AdapterController, error) {
	if mgr == nil {
		return nil, fmt.Errorf("IM manager is nil")
	}
	ctx, cancel := context.WithCancel(parent)
	controller := &AdapterController{cancel: cancel}

	bindings := mgr.CurrentBindings()
	if len(bindings) == 0 {
		return controller, nil
	}

	for _, binding := range bindings {
		if strings.TrimSpace(binding.Adapter) == "" {
			continue
		}

		if binding.Muted {
			debug.Log("im", "StartCurrentBindingAdapter: skipping muted adapter %q", binding.Adapter)
			continue
		}

		// Owned by a session this process runs - the home's or a Room
		// agent's; unclaimed starts too; anything else is another session's,
		// dead or live.
		if binding.LastSessionID != "" && !mgr.SessionRunHere(binding.LastSessionID) {
			debug.Log("im", "StartCurrentBindingAdapter: skipping adapter %q — owned by session %s, not run here",
				binding.Adapter, binding.LastSessionID)
			continue
		}
		bindingCfg := mgr.AdapterConfigFor(binding.Adapter, cfg)

		if binding.Adapter == "_pc_builtin" || strings.EqualFold(binding.Adapter, string(PlatformPrivateClaw)) {
			if binding.Adapter == "_pc_builtin" {
				startPCAdapter(ctx, cfg, mgr)
			} else {

				adapterCfg, ok := bindingCfg.Adapters[binding.Adapter]
				if ok && adapterCfg.Enabled {
					if err := startConfiguredAdapter(ctx, bindingCfg, binding.Adapter, adapterCfg, mgr); err != nil {
						debug.Log("im", "binding adapter %q: %v", binding.Adapter, err)
					}
				}
			}
			continue
		}

		adapterCfg, ok := bindingCfg.Adapters[binding.Adapter]
		if !ok || !adapterCfg.Enabled {
			continue
		}
		if err := startConfiguredAdapter(ctx, bindingCfg, binding.Adapter, adapterCfg, mgr); err != nil {
			if errors.Is(err, ErrUnsupportedPlatform) {
				// A recipe-less platform bound in im.yaml: keep the other
				// bindings running, as before the factory reported this.
				debug.Log("im", "binding adapter %q: %v", binding.Adapter, err)
				continue
			}
			cancel()
			return nil, err
		}
	}
	return controller, nil
}

func StartNamedAdapter(parent context.Context, cfg config.IMConfig, name string, mgr *Manager) error {
	if mgr == nil {
		return fmt.Errorf("IM manager is nil")
	}

	if mgr.IsMuted(name) {
		debug.Log("im", "StartNamedAdapter: refusing to start muted adapter %q", name)
		return fmt.Errorf("adapter %q is muted — unmute it first", name)
	}
	// The binding's workspace config wins: a Room agent's adapter carries
	// that workspace's tokens, not the home's.
	cfg = mgr.AdapterConfigFor(name, cfg)
	adapterCfg, ok := cfg.Adapters[name]
	if !ok {
		return fmt.Errorf("IM adapter %q is not configured", name)
	}
	return startConfiguredAdapter(parent, cfg, name, adapterCfg, mgr)
}

func startConfiguredAdapter(ctx context.Context, cfg config.IMConfig, name string, adapterCfg config.IMAdapterConfig, mgr *Manager) error {
	if !adapterCfg.Enabled {
		return nil
	}

	adapterCtx, adapterCancel := context.WithCancel(ctx)
	mgr.RegisterAdapterCancel(name, adapterCancel)

	start := func(adapter startableSink) {
		mgr.RegisterSink(adapter)
		adapter.Start(adapterCtx)
	}

	switch Platform(strings.TrimSpace(adapterCfg.Platform)) {
	case PlatformQQ:
		adapter, err := newQQAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformTelegram:
		adapter, err := newTGAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformPrivateClaw:
		sessionStore := newDefaultPCSessionStore()
		adapter, err := newPCAdapter(name, cfg, adapterCfg, mgr, sessionStore)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformDiscord:
		adapter, err := newDiscordAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformFeishu:
		adapter, err := newFeishuAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformDingTalk:
		adapter, err := newDingtalkAdapter(name, mgr, adapterCfg)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformSlack:
		adapter, err := newSlackAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformDummy:
		adapter := newDummyAdapter(name, cfg, adapterCfg, mgr)
		start(adapter)
	case PlatformWechat:
		adapter, err := newWechatAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformWeCom:
		adapter, err := newWeComAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformMattermost:
		adapter, err := newMattermostAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformMatrix:
		adapter, err := newMatrixAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformSignal:
		adapter, err := newSignalAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformIRC:
		adapter, err := newIRCAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformNostr:
		adapter, err := newNostrAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformTwitch:
		adapter, err := newTwitchAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	case PlatformWhatsApp:
		adapter, err := newWhatsAppAdapter(name, cfg, adapterCfg, mgr)
		if err != nil {
			adapterCancel()
			return err
		}
		start(adapter)
	default:
		adapterCancel()
		return fmt.Errorf("%w: adapter %q has platform %q (expected a canonical registry ID such as \"telegram\")", ErrUnsupportedPlatform, name, adapterCfg.Platform)
	}
	return nil
}

func StartPCAdapterOnly(parent context.Context, cfg config.IMConfig, mgr *Manager) (*AdapterController, error) {
	if mgr == nil {
		return nil, fmt.Errorf("IM manager is nil")
	}
	ctx, cancel := context.WithCancel(parent)
	startPCAdapter(ctx, cfg, mgr)
	return &AdapterController{cancel: cancel}, nil
}

func newDefaultPCSessionStore() PCSessionStore {
	storePath, err := DefaultPCSessionStorePath()
	if err != nil {
		debug.Log("pc", "resolve session store path: %v", err)
		return NewMemoryPCSessionStore()
	}
	store, err := NewJSONFilePCSessionStore(storePath)
	if err != nil {
		debug.Log("pc", "create session store: %v", err)
		return NewMemoryPCSessionStore()
	}
	return store
}

func startPCAdapter(ctx context.Context, cfg config.IMConfig, mgr *Manager) {

	for name, adapterCfg := range cfg.Adapters {
		if adapterCfg.Enabled && strings.EqualFold(adapterCfg.Platform, string(PlatformPrivateClaw)) {
			debug.Log("pc", "skip auto-start: explicit config %q already present", name)
			return
		}
	}

	defaultCfg := config.IMAdapterConfig{
		Enabled:  true,
		Platform: string(PlatformPrivateClaw),
	}
	sessionStore := newDefaultPCSessionStore()
	adapter, err := newPCAdapter("_pc_builtin", cfg, defaultCfg, mgr, sessionStore)
	if err != nil {
		debug.Log("pc", "auto-start failed: %v", err)
		return
	}
	adapterCtx, adapterCancel := context.WithCancel(ctx)
	mgr.RegisterAdapterCancel("_pc_builtin", adapterCancel)
	mgr.RegisterSink(adapter)
	adapter.Start(adapterCtx)
	debug.Log("pc", "auto-started _pc_builtin, sinks=%d", len(mgr.Snapshot().Adapters))
}

func SupportedPlatforms() []string {
	return []string{
		string(PlatformQQ),
		string(PlatformTelegram),
		string(PlatformPrivateClaw),
		string(PlatformDiscord),
		string(PlatformFeishu),
		string(PlatformDingTalk),
		string(PlatformSlack),
		string(PlatformDummy),
		string(PlatformWechat),
		string(PlatformWeCom),
		string(PlatformMattermost),
		string(PlatformMatrix),
		string(PlatformSignal),
		string(PlatformIRC),
		string(PlatformNostr),
		string(PlatformTwitch),
		string(PlatformWhatsApp),
	}
}
