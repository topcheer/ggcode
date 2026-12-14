package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

// ProviderDevEco is the vendor id of DevEco Code's built-in model channel. The
// channel issues no API key: `deveco auth login` (the DevEco Code CLI) stores a
// HUAWEI ID session, and a 30-minute access token is minted from it.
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
	if strings.TrimSpace(jwt) == "" {
		return "", errors.New("deveco: no session token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+devEcoTokenCheckPath, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("refresh", "true")
	req.Header.Set("jwtToken", jwt)
	resp, err := devEcoClient.Do(req)
	if err != nil {
		// The URL carries no secret, the error may still: say only this much.
		return "", fmt.Errorf("deveco: token request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, devEcoResponseLimit))
	if err != nil {
		return "", fmt.Errorf("deveco: reading token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// The body is not echoed: it would carry the session back.
		return "", fmt.Errorf("deveco: token request answered HTTP %d", resp.StatusCode)
	}
	var out struct {
		Status   bool `json:"status"`
		UserInfo struct {
			AccessToken string `json:"accessToken"`
		} `json:"userInfo"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("deveco: token response is not JSON: %w", err)
	}
	if !out.Status || strings.TrimSpace(out.UserInfo.AccessToken) == "" {
		return "", errors.New("deveco: the DevEco Code login was refused; run `deveco auth login`")
	}
	return strings.TrimSpace(out.UserInfo.AccessToken), nil
}

// HasDevEcoLogin reports whether the DevEco Code CLI holds a login ggcode can use.
func HasDevEcoLogin() bool {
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
	jwt, err := LoadDevEcoJWT(s.configDir)
	if err != nil {
		return "", err
	}
	// An expired session is refused here: the endpoint would be asked for
	// nothing it can grant.
	if exp, ok := DevEcoJWTExpiry(jwt); ok && !time.Now().Before(exp) {
		return "", errors.New("deveco: the DevEco Code login has expired; run `deveco auth login`")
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

// Invalidate forgets the cached token; the next Token call mints a new one.
// It is what a 401 from the channel triggers.
func (s *DevEcoTokenSource) Invalidate() {
	s.mu.Lock()
	s.token = ""
	s.expiry = time.Time{}
	s.mu.Unlock()
}
