package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/topcheer/ggcode/internal/auth"
)

func newLoginCmd(cfgFile *string) *cobra.Command {
	var logout bool
	cmd := &cobra.Command{
		Use:   "login <vendor> [--logout]",
		Short: "Log in to a vendor via OAuth and store the credential (--logout drops it)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			vendor := strings.ToLower(strings.TrimSpace(args[0]))
			if logout {
				return runLogout(vendor)
			}
			switch vendor {
			case "opencode":
				return runOpenCodeLogin(cmd.Context())
			case "deveco":
				return runDevEcoLogin(cmd.Context())
			default:
				return fmt.Errorf("unsupported vendor %q (supported: opencode, deveco)", vendor)
			}
		},
	}
	cmd.Flags().BoolVar(&logout, "logout", false, "drop the stored credential of the vendor instead of logging in")
	return cmd
}

// runLogout drops ggcode's stored credential for a vendor. The DevEco Code
// CLI's own login, if any, is not ggcode's to remove.
func runLogout(vendor string) error {
	switch vendor {
	case "opencode":
		if err := auth.DefaultStore().Delete("opencode"); err != nil {
			return fmt.Errorf("dropping opencode credential: %w", err)
		}
	case "deveco":
		if err := devEcoLogout(); err != nil {
			return fmt.Errorf("dropping deveco credential: %w", err)
		}
	default:
		return fmt.Errorf("unsupported vendor %q (supported: opencode, deveco)", vendor)
	}
	fmt.Fprintf(os.Stdout, "Logged out of %s. Credential removed.\n", vendor)
	return nil
}

// runDevEcoLogin performs DevEco Code's HUAWEI ID browser login itself: the
// page opens in the browser, ggcode's local callback receives the answer,
// and the session lands in ggcode's credential store. The DevEco Code CLI
// is not needed for it.
func runDevEcoLogin(ctx context.Context) error {
	_, err := devEcoLogin(ctx, nil)
	return err
}

// devEcoLogout drops ggcode's own DevEco Code session from its credential
// store; the DevEco Code CLI's login, if any, is not ggcode's to remove.
func devEcoLogout() error {
	return auth.ForgetDevEcoSession(nil)
}

// devEcoLogin is runDevEcoLogin for a host that shows the login itself (the
// TUI): report, when not nil, gets the page URL and the browser error (nil
// when the browser opened) instead of stdout, and no progress is printed. It
// returns the account that signed in.
func devEcoLogin(ctx context.Context, report func(url string, openErr error)) (string, error) {
	w := os.Stdout
	login, err := auth.StartDevEcoLogin(ctx, "")
	if err != nil {
		return "", err
	}
	defer login.Close()
	openErr := login.OpenBrowser()
	if report != nil {
		report(login.URL, openErr)
	} else {
		fmt.Fprintf(w, "DevEco Code login (HUAWEI ID)\n")
		fmt.Fprintf(w, "  Open in browser: %s\n", login.URL)
		if openErr != nil {
			fmt.Fprintf(w, "  (the browser did not open by itself: %v)\n", openErr)
		}
		fmt.Fprintf(w, "  Waiting for the login (up to %s, Ctrl-C to stop)...\n", login.Timeout)
	}
	sess, err := login.Wait(ctx)
	if err != nil {
		if errors.Is(err, auth.ErrDevEcoLoginCancelled) {
			return "", fmt.Errorf("deveco login cancelled")
		}
		return "", err
	}
	if err := auth.SaveDevEcoSession(sess, nil); err != nil {
		return "", fmt.Errorf("storing deveco credential: %w", err)
	}
	who := sess.UserName
	if who == "" {
		who = sess.UserID
	}
	if report == nil {
		fmt.Fprintf(w, "Logged in to DevEco Code%s. Credential stored for vendor deveco", devEcoWho(who))
		if !sess.ExpiresAt.IsZero() {
			fmt.Fprintf(w, " (session expires %s)", sess.ExpiresAt.Format(time.RFC3339))
		}
		fmt.Fprintln(w)
	}
	return who, nil
}

// devEcoLoginNeeded reports whether err is the "DevEco Code is not logged
// in" failure of a provider resolution, which the interactive start can
// clear by doing the login instead of exiting.
func devEcoLoginNeeded(err error) bool {
	return err != nil && errors.Is(err, auth.ErrDevEcoNotLoggedIn)
}

func devEcoWho(who string) string {
	if who == "" {
		return ""
	}
	return " as " + who
}

func runOpenCodeLogin(ctx context.Context) error {
	w := os.Stdout
	consoleURL := os.Getenv("OPENCODE_CONSOLE_URL")
	if consoleURL == "" {
		consoleURL = auth.OpenCodeConsoleURL
	}

	dev, err := auth.StartOpenCodeDeviceFlow(ctx, consoleURL)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "OpenCode login\n")
	fmt.Fprintf(w, "  Open in browser: %s\n", dev.VerificationURL(consoleURL))
	fmt.Fprintf(w, "  Enter code:      %s\n", dev.UserCode)
	fmt.Fprintf(w, "  Waiting for authorization (code expires in %s)...\n", time.Duration(dev.ExpiresIn)*time.Second)

	token, err := pollOpenCodeToken(ctx, consoleURL, dev)
	if err != nil {
		return err
	}
	return storeOpenCodeToken(token)
}

func pollOpenCodeToken(ctx context.Context, consoleURL string, dev *auth.OpenCodeDeviceAuth) (*auth.OpenCodeToken, error) {
	interval := time.Duration(dev.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	deadline := time.Now().Add(time.Duration(dev.ExpiresIn) * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(interval)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		token, err := auth.ExchangeOpenCodeDeviceToken(ctx, consoleURL, dev.DeviceCode)
		if err == nil {
			return token, nil
		}
		if errors.Is(err, auth.ErrOpenCodeSlowDown) {

			interval += 5 * time.Second
			continue
		}
		if !errors.Is(err, auth.ErrOpenCodePending) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("opencode login: device code expired before authorization")
}

func storeOpenCodeToken(token *auth.OpenCodeToken) error {
	info := &auth.Info{
		ProviderID:   "opencode",
		Type:         "oauth",
		AccessToken:  token.AccessToken,
		RefreshToken: token.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(token.ExpiresIn) * time.Second),
	}
	if err := auth.DefaultStore().Save(info); err != nil {
		return fmt.Errorf("storing opencode credential: %w", err)
	}
	fmt.Fprintf(os.Stdout, "Logged in to OpenCode. Credential stored for vendor opencode.\n")
	if token.RefreshToken != "" {
		fmt.Fprintf(os.Stdout, "Session expires in %s.\n", time.Duration(token.ExpiresIn)*time.Second)
	}
	return nil
}
