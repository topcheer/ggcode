package cost

import (
	"encoding/json"
	"strings"
	"sync"
)

type PricingType string

const (
	PricingUnknown      PricingType = ""
	PricingPerToken     PricingType = "per_token"
	PricingSubscription PricingType = "subscription"
	PricingBundled      PricingType = "bundled"
	PricingFree         PricingType = "free"
)

type ModelRate struct {
	InputPerM      float64     `json:"input_per_m,omitempty"`
	OutputPerM     float64     `json:"output_per_m,omitempty"`
	CacheReadPerM  float64     `json:"cache_read_per_m,omitempty"`
	CacheWritePerM float64     `json:"cache_write_per_m,omitempty"`
	Type           PricingType `json:"type,omitempty"`
	Plan           string      `json:"plan,omitempty"`

	CacheReadSet  bool `json:"-"`
	CacheWriteSet bool `json:"-"`
}

// UnmarshalJSON is invoked by encoding/json through reflection - deadcode
// cannot see the caller, so it must not be pruned as unreachable.
func (r *ModelRate) UnmarshalJSON(data []byte) error {
	type rawModelRate ModelRate
	var raw rawModelRate
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*r = ModelRate(raw)
	var probe struct {
		CacheReadPerM  *float64 `json:"cache_read_per_m"`
		CacheWritePerM *float64 `json:"cache_write_per_m"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	r.CacheReadSet = probe.CacheReadPerM != nil
	r.CacheWriteSet = probe.CacheWritePerM != nil
	return nil
}

func (r ModelRate) IsMetered() bool {
	return r.Type == PricingPerToken
}

func (r ModelRate) IsKnown() bool {
	return r.Type != PricingUnknown || r.InputPerM > 0 || r.OutputPerM > 0
}

// CostUSD prices a usage at this rate. The second result is false when the
// rate is unknown or not metered (a subscription or a free tier): such usage
// has no per-token price to add up. inputTokens is what was billed as fresh
// input, cache reads excluded.
func (r ModelRate) CostUSD(inputTokens, outputTokens, cacheRead, cacheWrite int) (float64, bool) {
	if !r.IsKnown() || !r.IsMetered() {
		return 0, false
	}
	return (float64(inputTokens)*r.InputPerM +
		float64(outputTokens)*r.OutputPerM +
		float64(cacheRead)*r.CacheReadPerM +
		float64(cacheWrite)*r.CacheWritePerM) / 1e6, true
}

type PricingTable map[string]map[string]ModelRate

func (t PricingTable) Get(provider, model string) (ModelRate, bool) {
	models, ok := t[provider]
	if !ok {
		models, ok = t[strings.ToLower(provider)]
		if !ok {
			return ModelRate{}, false
		}
	}

	rate, ok := models[model]
	if ok {
		return rate, true
	}

	lowerModel := strings.ToLower(model)
	for k, v := range models {
		if strings.ToLower(k) == lowerModel {
			return v, true
		}
	}

	bestKey := ""
	var bestRate ModelRate
	for k, v := range models {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lowerModel, lk) {
			if len(lk) > len(bestKey) {
				bestKey = lk
				bestRate = v
			}
		}
	}
	if bestKey != "" {
		return bestRate, true
	}

	bestKey = ""
	for k, v := range models {
		lk := strings.ToLower(k)
		if strings.HasSuffix(lowerModel, lk) {
			remaining := strings.TrimSuffix(lowerModel, lk)
			if remaining != "" && !strings.HasSuffix(remaining, "/") {
				continue
			}
			if len(lk) > len(bestKey) {
				bestKey = lk
				bestRate = v
			}
		}
	}
	if bestKey != "" {
		return bestRate, true
	}

	return ModelRate{}, false
}

func IsCodingPlanEndpoint(endpoint string) bool {
	if endpoint == "" {
		return false
	}
	lower := strings.ToLower(endpoint)
	return strings.Contains(lower, "coding") ||
		strings.Contains(lower, "token-plan") ||
		strings.Contains(lower, "token_plan")
}

var subscriptionVendors = map[string]string{
	"aliyun":         "Aliyun Bailian Coding Plan",
	"kimi":           "Kimi Coding Plan",
	"ark":            "Volcengine Ark Coding Plan",
	"minimax":        "MiniMax Token Plan",
	"xiaomi-mimo":    "Xiaomi MiMo Token Plan",
	"github-copilot": "GitHub Copilot",
}

var defaultPricingTable = sync.OnceValue(func() PricingTable {
	return PricingTable{
		"zai": {},

		"github-copilot": {
			"claude-haiku-4.5":       {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"claude-opus-4.5":        {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"claude-opus-4.7":        {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"claude-sonnet-4.5":      {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"claude-sonnet-4.6":      {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"gemini-2.5-pro":         {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"gemini-3-flash-preview": {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"gemini-3.1-pro-preview": {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"gpt-3.5-turbo":          {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"gpt-4":                  {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"gpt-4-0125-preview":     {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"gpt-4.1":                {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"gpt-4o":                 {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"gpt-4o-mini":            {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"o1":                     {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"o3":                     {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"o3-mini":                {Type: PricingSubscription, Plan: "GitHub Copilot"},
			"o4-mini":                {Type: PricingSubscription, Plan: "GitHub Copilot"},
		},

		"zhipu": {
			"glm-4.5-air": {Type: PricingFree, Plan: "Zhipu Free Tier"},
		},
	}
})

func DefaultPricingTable() PricingTable {
	return defaultPricingTable()
}

func IsSubscriptionVendor(vendor string) string {
	if plan, ok := subscriptionVendors[strings.ToLower(vendor)]; ok {
		return plan
	}
	return ""
}

// ResolveRate is the rate a model is billed at on an endpoint: the pricing
// table's entry for the model, else the plan its endpoint or vendor belongs
// to. A model nobody priced on a metered endpoint yields the zero rate, which
// IsKnown reports as unknown.
func ResolveRate(vendor, endpoint, model string) ModelRate {
	if rate, ok := DefaultPricingTable().Get(vendor, model); ok {
		return rate
	}
	if IsCodingPlanEndpoint(endpoint) {
		return ModelRate{Type: PricingSubscription, Plan: "Coding Plan"}
	}
	if plan := IsSubscriptionVendor(vendor); plan != "" {
		return ModelRate{Type: PricingSubscription, Plan: plan}
	}
	return ModelRate{}
}
