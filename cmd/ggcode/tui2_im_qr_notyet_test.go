package main

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/tui2"
)

// The host's OnIMQR hands the resolver's "not yet" answer through unwrapped:
// a WhatsApp adapter that has not emitted its login QR yet reaches the
// post-create auto-open typed (tui2.IsIMQRNotYet), so the loop retries instead
// of reporting a failure (#6221 follow-up). Without a runtime the answer is
// the plain error, never a typed "not yet".
func TestIMQROpenTUIReportsWhatsAppNotYetTyped(t *testing.T) {
	cfg, _ := loadIMSaveTestConfig(t)
	if err := cfg.AddIMAdapter("wa-main", config.IMAdapterConfig{Enabled: true, Platform: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	mgr := newTestIMManager(t)
	_, err := imQROpenTUI(cfg, mgr, "/tmp/ws", "wa-main")
	if err == nil || !tui2.IsIMQRNotYet(err) {
		t.Fatalf("err = %v, want the typed not-yet answer", err)
	}
	if want := "wa-main is waiting for WhatsApp to emit the login QR - press q again in a moment"; err.Error() != want {
		t.Fatalf("not-yet text = %q, want %q", err.Error(), want)
	}
	_, err = imQROpenTUI(cfg, nil, "/tmp/ws", "wa-main")
	if err == nil || tui2.IsIMQRNotYet(err) || !strings.Contains(err.Error(), "IM runtime unavailable") {
		t.Fatalf("without a runtime: err = %v, want the plain unavailable error", err)
	}
}
