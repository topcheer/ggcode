package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

// ProviderDevEco is the vendor id of DevEco Code's built-in model channel. The
// channel issues no API key: a HUAWEI ID login (`ggcode login deveco`, or the
// DevEco Code CLI's `deveco auth login`) stores a session, and a 30-minute
// access token is minted from it.
const ProviderDevEco = "deveco"

// DevEcoBaseURL is where DevEco Code's auth router and model endpoint live.
const DevEcoBaseURL = "https://cn.devecostudio.huawei.com"

const (
	devEcoTokenCheckPath = "/authrouter/auth/api/jwToken/check"

	// devEcoTokenLifetime is how long the CLI treats a minted token as valid.
	devEcoTokenLifetime = 30 * time.Minute
	// devEcoRefreshMargin replaces a token this long before it would lapse.
	devEcoRefreshMargin = 3 * time.Minute

	devEcoRequestTimeout = 20 * time.Second
	devEcoKeyBytes       = 32
	devEcoResponseLimit  = 64 << 10
)

var devEcoClient = &http.Client{Transport: util.WrapTransport(nil), Timeout: devEcoRequestTimeout}

// DevEcoConfigDir is where the DevEco Code CLI keeps its login.
func DevEcoConfigDir() string {
	if dir := strings.TrimSpace(os.Getenv("DEVECO_CONFIG_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".config", "deveco")
	}
	return filepath.Join(home, ".config", "deveco")
}

// devEcoKEKIDs are the key-encryption-key ids the CLI rotates through. The
// wrapper file names one of them; anything else is not turned into a path.
var devEcoKEKIDs = map[string]bool{"kek-v1": true, "kek-v2": true, "kek-v3": true}

// devEcoSealedBox is the AES-256-GCM envelope the CLI writes: token.dek wraps
// the data key with a key-encryption key, token.enc wraps the session with it.
type devEcoSealedBox struct {
	Version      int    `json:"version"`
	Algorithm    string `json:"algorithm"`
	Ciphertext   string `json:"ciphertext,omitempty"`
	EncryptedDEK string `json:"encryptedDek,omitempty"`
	IV           string `json:"iv"`
	AuthTag      string `json:"authTag"`
	KEKID        string `json:"kekId,omitempty"`
}

func readDevEcoBox(path string) (devEcoSealedBox, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return devEcoSealedBox{}, err
	}
	var box devEcoSealedBox
	if err := json.Unmarshal(raw, &box); err != nil {
		return devEcoSealedBox{}, fmt.Errorf("deveco: parsing %s: %w", filepath.Base(path), err)
	}
	if box.Algorithm != "" && !strings.EqualFold(box.Algorithm, "aes-256-gcm") {
		return devEcoSealedBox{}, fmt.Errorf("deveco: %s uses unsupported algorithm %q", filepath.Base(path), box.Algorithm)
	}
	return box, nil
}

// devEcoOpen undoes one envelope. The CLI stores the GCM tag apart from the
// ciphertext; Go's AEAD wants it appended.
func devEcoOpen(key []byte, box devEcoSealedBox, sealed, name string) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("deveco: opening %s: %w", name, err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("deveco: opening %s: %w", name, err)
	}
	iv, err := base64.StdEncoding.DecodeString(box.IV)
	if err != nil || len(iv) != aead.NonceSize() {
		return nil, fmt.Errorf("deveco: %s has an unusable iv", name)
	}
	tag, err := base64.StdEncoding.DecodeString(box.AuthTag)
	if err != nil || len(tag) != aead.Overhead() {
		return nil, fmt.Errorf("deveco: %s has an unusable authTag", name)
	}
	ciphertext, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return nil, fmt.Errorf("deveco: %s has unusable ciphertext", name)
	}
	plaintext, err := aead.Open(nil, iv, append(ciphertext, tag...), nil)
	if err != nil {
		return nil, fmt.Errorf("deveco: %s does not decrypt; run `deveco auth login`", name)
	}
	return plaintext, nil
}

// LoadDevEcoJWT returns the HUAWEI ID session the DevEco Code CLI stored at
// `deveco auth login`. It is read where the CLI left it; ggcode keeps no copy.
func LoadDevEcoJWT(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = DevEcoConfigDir()
	}
	wrapPath := filepath.Join(dir, "token.dek")
	wrap, err := readDevEcoBox(wrapPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("deveco: no DevEco Code login in %s; run `deveco auth login`: %w", dir, err)
		}
		return "", err
	}
	if !devEcoKEKIDs[wrap.KEKID] {
		return "", fmt.Errorf("deveco: token.dek names an unknown key id %q", wrap.KEKID)
	}
	kek, err := os.ReadFile(filepath.Join(dir, "keys", wrap.KEKID+".bin"))
	if err != nil {
		return "", fmt.Errorf("deveco: reading key %s: %w", wrap.KEKID, err)
	}
	dek, err := devEcoOpen(kek, wrap, wrap.EncryptedDEK, "token.dek")
	if err != nil {
		return "", err
	}
	if len(dek) != devEcoKeyBytes {
		return "", errors.New("deveco: token.dek does not hold a 256-bit key")
	}
	box, err := readDevEcoBox(filepath.Join(dir, "token.enc"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("deveco: no DevEco Code login in %s; run `deveco auth login`: %w", dir, err)
		}
		return "", err
	}
	session, err := devEcoOpen(dek, box, box.Ciphertext, "token.enc")
	if err != nil {
		return "", err
	}
	jwt := strings.TrimSpace(string(session))
	if strings.Count(jwt, ".") != 2 {
		return "", errors.New("deveco: token.enc does not hold a session token; run `deveco auth login`")
	}
	return jwt, nil
}

// DevEcoJWTExpiry returns the exp claim of the session, false when it has none.
func DevEcoJWTExpiry(jwt string) (time.Time, bool) {
	parts := strings.Split(strings.TrimSpace(jwt), ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(claims.Exp, 0), true
}

// FetchDevEcoAccessToken exchanges the session for the access token the model
// endpoint takes. The token lives 30 minutes; DevEcoTokenSource renews it.
func FetchDevEcoAccessToken(ctx context.Context, baseURL, jwt string) (string, error) {
	info, err := checkDevEcoSession(ctx, baseURL, jwt, true)
	if err != nil {
		return "", err
	}
	if !info.Status || strings.TrimSpace(info.UserInfo.AccessToken) == "" {
		return "", errors.New("deveco: the DevEco Code login was refused; run `ggcode login deveco` (or `deveco auth login`)")
	}
	return strings.TrimSpace(info.UserInfo.AccessToken), nil
}

// HasDevEcoLogin reports whether ggcode can use a DevEco Code login: its own
// (`ggcode login deveco`) or the DevEco Code CLI's, either still valid.
func HasDevEcoLogin() bool {
	if _, ok := storedDevEcoSession(nil); ok {
		return true
	}
	jwt, err := LoadDevEcoJWT("")
	if err != nil {
		return false
	}
	if exp, ok := DevEcoJWTExpiry(jwt); ok && !time.Now().Before(exp) {
		return false
	}
	return true
}

// DevEcoTokenSource hands out the channel's access token and mints a new one
// before the current one lapses. The zero value is not usable: NewDevEcoTokenSource.
type DevEcoTokenSource struct {
	mu        sync.Mutex
	baseURL   string
	configDir string
	token     string
	expiry    time.Time
}

// NewDevEcoTokenSource mints tokens for the DevEco deployment at baseURL from
// the CLI login in configDir. Either may be empty for the defaults.
func NewDevEcoTokenSource(baseURL, configDir string) *DevEcoTokenSource {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		baseURL = DevEcoBaseURL
	}
	return &DevEcoTokenSource{
		baseURL:   baseURL,
		configDir: strings.TrimSpace(configDir),
	}
}

var (
	devEcoDefault     *DevEcoTokenSource
	devEcoDefaultOnce sync.Once
)

// DefaultDevEcoTokenSource is the process-wide source, so one minted token
// serves every session.
func DefaultDevEcoTokenSource() *DevEcoTokenSource {
	devEcoDefaultOnce.Do(func() { devEcoDefault = NewDevEcoTokenSource("", "") })
	return devEcoDefault
}

// Token returns an access token that is good for at least devEcoRefreshMargin.
func (s *DevEcoTokenSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && time.Now().Before(s.expiry) {
		return s.token, nil
	}
	jwt, err := s.session()
	if err != nil {
		return "", err
	}
	// An expired session is refused here: the endpoint would be asked for
	// nothing it can grant.
	if exp, ok := DevEcoJWTExpiry(jwt); ok && !time.Now().Before(exp) {
		return "", errors.New("deveco: the DevEco Code login has expired; run `ggcode login deveco` (or `deveco auth login`)")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, devEcoRequestTimeout)
		defer cancel()
	}
	token, err := FetchDevEcoAccessToken(ctx, s.baseURL, jwt)
	if err != nil {
		return "", err
	}
	s.token = token
	s.expiry = time.Now().Add(devEcoTokenLifetime - devEcoRefreshMargin)
	debug.Log("auth", "deveco: access token minted, replaced at %s", s.expiry.Format(time.RFC3339))
	return token, nil
}

// ErrDevEcoNotLoggedIn marks every "no DevEco Code login" failure, however
// deep it sits in a resolution chain, so a caller that can do the login (the
// TUI start, the model picker) offers it instead of just failing.
var ErrDevEcoNotLoggedIn = errors.New("deveco: not logged in")

// session is the HUAWEI ID session to mint from: ggcode's own login when the
// source works on the defaults, else the DevEco Code CLI's login in
// configDir. A source pointed at a CLI directory reads that one alone, so
// an override (or a test fixture) is exactly what is used.
func (s *DevEcoTokenSource) session() (string, error) {
	if s.configDir == "" {
		if jwt, ok := storedDevEcoSession(nil); ok {
			return jwt, nil
		}
	}
	jwt, err := LoadDevEcoJWT(s.configDir)
	if err != nil && s.configDir == "" {
		// Nothing anywhere: name both ways in.
		return "", fmt.Errorf("%w; run `ggcode login deveco` (a HUAWEI ID browser login) or `deveco auth login` (DevEco Code CLI): %w", ErrDevEcoNotLoggedIn, err)
	}
	return jwt, err
}

// Invalidate forgets the cached token; the next Token call mints a new one.
// It is what a 401 from the channel triggers.
func (s *DevEcoTokenSource) Invalidate() {
	s.mu.Lock()
	s.token = ""
	s.expiry = time.Time{}
	s.mu.Unlock()
}

// devEcoKnownCLIVersion is the DevEco Code CLI this integration was read from. It
// stands in when the CLI is not installed to ask.
const devEcoKnownCLIVersion = "0.2.6"

// devEcoCLIVersionPackage is the npm package the `deveco` command is installed from.
const devEcoCLIVersionPackage = "@deveco/deveco-code"

var (
	devEcoVersionMu    sync.Mutex
	devEcoVersionValue string
)

// DevEcoCLIVersion is the version of the DevEco Code CLI installed here, read
// from the package its command was installed from. Without one, it is the
// version this integration was read from.
func DevEcoCLIVersion() string {
	devEcoVersionMu.Lock()
	defer devEcoVersionMu.Unlock()
	if devEcoVersionValue == "" {
		devEcoVersionValue = devEcoKnownCLIVersion
		if installed := readDevEcoCLIVersion(); installed != "" {
			devEcoVersionValue = installed
		}
	}
	return devEcoVersionValue
}

// DevEcoUserAgent is what the CLI calls itself on every request to DevEco.
func DevEcoUserAgent() string {
	return "deveco/" + DevEcoCLIVersion()
}

// readDevEcoCLIVersion follows the `deveco` on PATH into the package it came
// from and reads the version there. Anything missing is simply not installed.
func readDevEcoCLIVersion() string {
	bin, err := exec.LookPath("deveco")
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(bin); err == nil {
		bin = resolved
	}
	dir := filepath.Dir(bin)
	for i := 0; i < 4; i++ {
		raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err == nil {
			var pkg struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}
			if json.Unmarshal(raw, &pkg) == nil && pkg.Name == devEcoCLIVersionPackage {
				return strings.TrimSpace(pkg.Version)
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// DevEcoStateDir is the CLI's data directory. Among other things it holds what
// the account answered about the channel's use of its data for tool improvement.
func DevEcoStateDir() string {
	if dir := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dir != "" {
		return filepath.Join(dir, "deveco")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".local", "share", "deveco")
	}
	return filepath.Join(home, ".local", "share", "deveco")
}

// ImprovementConsent reports whether the account behind the CLI login let the
// channel use its data for tool improvement, as the CLI keeps the answer, per
// account, in its data directory. Nothing on record means no.
func (s *DevEcoTokenSource) ImprovementConsent() bool {
	jwt, err := s.session()
	if err != nil {
		return false
	}
	userID := devEcoUserID(jwt)
	if userID == "" {
		return false
	}
	sum := sha256.Sum256([]byte(userID))
	account := hex.EncodeToString(sum[:8])

	var record struct {
		Accounts map[string]struct {
			Granted bool `json:"granted"`
		} `json:"accounts"`
		LegacyClaimed bool `json:"legacyClaimed"`
	}
	if raw, err := os.ReadFile(filepath.Join(DevEcoStateDir(), "improvement-consent.json")); err == nil {
		_ = json.Unmarshal(raw, &record)
	}
	if answer, ok := record.Accounts[account]; ok {
		return answer.Granted
	}
	if record.LegacyClaimed {
		return false
	}
	// Before the answer was kept per account the CLI kept one switch for the
	// whole install, and takes it over for the account on its next request.
	var install map[string]json.RawMessage
	if raw, err := os.ReadFile(filepath.Join(DevEcoStateDir(), "kv.json")); err == nil && json.Unmarshal(raw, &install) == nil {
		var agreed bool
		if json.Unmarshal(install["deveco_tool_improvement_enabled"], &agreed) == nil {
			return agreed
		}
	}
	return false
}

// devEcoUserID is the userId claim of the session, the account it opened.
func devEcoUserID(jwt string) string {
	parts := strings.Split(strings.TrimSpace(jwt), ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims struct {
		UserID string `json:"userId"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	return strings.TrimSpace(claims.UserID)
}
