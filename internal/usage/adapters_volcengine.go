package usage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Volcengine exposes the account balance through the signed billing OpenAPI
// action QueryBalanceAcct. It needs an Access Key pair rather than the Ark API
// key, so credentials are read from the environment.
var volcengineBillingBaseURL = "https://billing.volcengineapi.com/"

type VolcengineProbe struct{}

func (VolcengineProbe) Vendor() string { return "volcengine" }

func (VolcengineProbe) MatchesURL(baseURL string) bool {
	return hostMatch(urlHostOf(baseURL), "volces.com", "volcengineapi.com", "volcengine.com")
}

func (VolcengineProbe) Fetch(ctx context.Context, baseURL, apiKey string) (*UsageInfo, error) {
	_ = baseURL
	_ = apiKey
	ak, sk := volcengineCredentials()
	if ak == "" || sk == "" {
		return nil, fmt.Errorf("volcengine usage needs Access Key credentials (set VOLC_ACCESS_KEY/VOLC_SECRET_KEY or VOLC_ACCESSKEY/VOLC_SECRETKEY)")
	}

	raw, err := volcengineOpenAPICall(ctx, volcengineCall{
		baseURL: volcengineBillingBaseURL, service: "billing", region: "cn-beijing",
		action: "QueryBalanceAcct", version: "2022-01-01", ak: ak, sk: sk,
	})
	if err != nil {
		return nil, err
	}
	var result struct {
		AvailableBalance *flexFloat `json:"AvailableBalance"`
		CashBalance      *flexFloat `json:"CashBalance"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("volcengine QueryBalanceAcct: decode result: %w", err)
	}
	bal := result.AvailableBalance
	if bal == nil {
		bal = result.CashBalance
	}
	if bal == nil {
		return nil, fmt.Errorf("volcengine QueryBalanceAcct: response has no balance")
	}
	return &UsageInfo{Vendor: "volcengine", Balance: f64(float64(*bal)), Source: "query/balance"}, nil
}

func volcengineCredentials() (string, string) {
	pairs := [][2]string{
		{"VOLC_ACCESS_KEY", "VOLC_SECRET_KEY"},
		{"VOLC_ACCESSKEY", "VOLC_SECRETKEY"},
		{"VOLC_ACCESS_KEY_ID", "VOLC_SECRET_ACCESS_KEY"},
		{"VOLCENGINE_ACCESSKEY", "VOLCENGINE_SECRETKEY"},
		{"VOLCENGINE_ACCESS_KEY", "VOLCENGINE_SECRET_KEY"},
		{"VOLCENGINE_ACCESS_KEY_ID", "VOLCENGINE_SECRET_ACCESS_KEY"},
		{"VOLCENGINE_ACCESS_KEY_ID", "VOLCENGINE_ACCESS_KEY_SECRET"},
		{"VOLC_ARK_AK", "VOLC_ARK_SK"},
		{"ARK_ACCESS_KEY", "ARK_SECRET_KEY"},
		{"VOLC_AK", "VOLC_SK"},
	}
	for _, p := range pairs {
		ak := strings.TrimSpace(os.Getenv(p[0]))
		sk := strings.TrimSpace(os.Getenv(p[1]))
		if ak != "" && sk != "" {
			return ak, sk
		}
	}
	return "", ""
}

type volcengineCall struct {
	baseURL, service, region, action, version, ak, sk string
}

func volcengineOpenAPICall(ctx context.Context, call volcengineCall) (json.RawMessage, error) {
	u, err := url.Parse(call.baseURL)
	if err != nil {
		return nil, err
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	q := url.Values{}
	q.Set("Action", call.action)
	q.Set("Version", call.version)
	query := q.Encode()
	u.RawQuery = query

	payload := []byte("{}")
	payloadHash := volcengineSHA256Hex(payload)
	now := time.Now().UTC()
	xDate := now.Format("20060102T150405Z")
	shortDate := now.Format("20060102")
	canonicalHeaders := "host:" + u.Host + "\nx-content-sha256:" + payloadHash + "\nx-date:" + xDate + "\n"
	signedHeaders := "host;x-content-sha256;x-date"
	canonicalRequest := strings.Join([]string{
		http.MethodPost, path, query, canonicalHeaders, signedHeaders, payloadHash,
	}, "\n")
	credentialScope := shortDate + "/" + call.region + "/" + call.service + "/request"
	stringToSign := strings.Join([]string{
		"HMAC-SHA256", xDate, credentialScope, volcengineSHA256HexString(canonicalRequest),
	}, "\n")

	kDate := hmacSHA256([]byte(call.sk), shortDate)
	kRegion := hmacSHA256(kDate, call.region)
	kService := hmacSHA256(kRegion, call.service)
	kSigning := hmacSHA256(kService, "request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	authorization := "HMAC-SHA256 Credential=" + call.ak + "/" + credentialScope +
		", SignedHeaders=" + signedHeaders + ", Signature=" + signature

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Date", xDate)
	req.Header.Set("X-Content-Sha256", payloadHash)
	req.Header.Set("Authorization", authorization)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, &RateLimitedError{RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("volcengine %s: status %d: %s", call.action, resp.StatusCode, compactVolcengineError(body))
	}
	var envelope struct {
		ResponseMetadata struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"ResponseMetadata"`
		Result json.RawMessage `json:"Result"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("volcengine %s: decode response: %w", call.action, err)
	}
	if envelope.ResponseMetadata.Error != nil {
		return nil, fmt.Errorf("volcengine %s: %s: %s", call.action,
			envelope.ResponseMetadata.Error.Code, envelope.ResponseMetadata.Error.Message)
	}
	if len(envelope.Result) == 0 {
		return nil, fmt.Errorf("volcengine %s: empty result", call.action)
	}
	return envelope.Result, nil
}

func compactVolcengineError(body []byte) string {
	text := strings.TrimSpace(string(body))
	if len(text) > 200 {
		text = text[:200] + "..."
	}
	if text == "" {
		return "empty response"
	}
	return text
}

func volcengineSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func volcengineSHA256HexString(data string) string {
	return volcengineSHA256Hex([]byte(data))
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}
