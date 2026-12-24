package main

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/sync/singleflight"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const liteLLMCatalogURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
const liteLLMSourceURL = "https://models.litellm.ai/"

type modelPriceQuote struct {
	Provider string    `json:"provider"`
	Updated  time.Time `json:"updated_at"`
	Stale    bool      `json:"stale"`
	Model    string    `json:"model"`
	Source   string    `json:"source"`
	Input    string    `json:"input,omitempty"`
	Output   string    `json:"output,omitempty"`
	Write5m  string    `json:"cache_write,omitempty"`
	Write1h  string    `json:"cache_write_1h,omitempty"`
	Read     string    `json:"cache_read,omitempty"`
}

type liteLLMModelPrice struct {
	Provider string   `json:"litellm_provider"`
	Source   string   `json:"source"`
	Retired  string   `json:"deprecation_date"`
	Input    *float64 `json:"input_cost_per_token"`
	Output   *float64 `json:"output_cost_per_token"`
	Write    *float64 `json:"cache_creation_input_token_cost"`
	Write1h  *float64 `json:"cache_creation_input_token_cost_above_1hr"`
	Read     *float64 `json:"cache_read_input_token_cost"`
	ReadHit  *float64 `json:"input_cost_per_token_cache_hit"`
}

type quoteCache struct {
	group   singleflight.Group
	updated time.Time
	sync.Mutex
	models     map[string]liteLLMModelPrice
	refreshAt  time.Time
	refreshErr error
}

func fetchLiteLLMPrices(ctx context.Context) (map[string]liteLLMModelPrice, error) {
	const maxCatalogSize = 16 << 20
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, liteLLMCatalogURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 12 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("LiteLLM catalog returned HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxCatalogSize+1))
	if err != nil || len(body) > maxCatalogSize {
		return nil, fmt.Errorf("could not read complete LiteLLM price catalog")
	}

	// Other fields and the schema example can contain non-price values.
	var records map[string]json.RawMessage
	if err := json.Unmarshal(body, &records); err != nil {
		return nil, err
	}
	prices := make(map[string]liteLLMModelPrice, len(records))
	for id, raw := range records {
		var entry liteLLMModelPrice
		if json.Unmarshal(raw, &entry) == nil && (entry.Input != nil || entry.Output != nil) {
			prices[strings.ToLower(id)] = entry
		}
	}
	if len(prices) == 0 {
		return nil, fmt.Errorf("LiteLLM catalog had no token prices")
	}
	return prices, nil
}

var liteLLMPrices quoteCache

func (c *quoteCache) load(ctx context.Context, fetch func(context.Context) (map[string]liteLLMModelPrice, error)) (map[string]liteLLMModelPrice, time.Time, bool) {
	result := c.group.DoChan("prices", func() (any, error) {
		c.Lock()
		defer c.Unlock()
		if time.Now().Before(c.refreshAt) {
			return nil, nil
		}
		// One cancelled editor must not cancel other callers' catalog refresh.
		timeout, cancel := context.WithTimeout(context.Background(), 14*time.Second)
		defer cancel()
		models, err := fetch(timeout)
		c.refreshErr = err
		if err == nil {
			c.models = models
			c.updated = time.Now().UTC()
			c.refreshAt = c.updated.Add(time.Hour)
		} else {
			c.refreshAt = time.Now().Add(time.Minute)
		}
		return nil, nil
	})
	select {
	case <-ctx.Done():
		return nil, time.Time{}, false
	case <-result:
		c.Lock()
		defer c.Unlock()
		return c.models, c.updated, c.refreshErr != nil
	}
}
func liteLLMProvider(model string) string {
	switch model {
	case "hy3", "hy4-preview":
		return "tencent"
	}
	for _, family := range []struct{ prefix, provider string }{
		{"gpt-", "openai"}, {"claude-", "anthropic"}, {"gemini-", "gemini"},
		{"text-embedding-", "gemini"}, {"deepseek-", "deepseek"}, {"grok-", "xai"},
		{"glm-", "zai"}, {"kimi-", "moonshot"}, {"jev-", "typesafe"},
		{"mistral-", "mistral"}, {"codestral-", "mistral"}, {"command-", "cohere"},
		{"minimax-", "minimax"}, {"qwen-", "dashscope"}, {"qwen2", "dashscope"}, {"qwen3", "dashscope"},
	} {
		if strings.HasPrefix(model, family.prefix) {
			// OpenAI uses text-embedding-3-* and text-embedding-ada-*.
			if strings.HasPrefix(model, "text-embedding-3-") || strings.HasPrefix(model, "text-embedding-ada-") {
				return "openai"
			}
			return family.provider
		}
	}
	return ""
}

func liteLLMPricePerMillion(tokens *float64) string {
	if tokens == nil {
		return ""
	}
	rate := *tokens * 1_000_000
	if math.IsNaN(rate) || rate < 0 || rate > 1e9 {
		return ""
	}
	// Keep the same microdollar precision as saved rules.
	rounded := math.Round(rate*1_000_000) / 1_000_000
	if rounded == 0 && rate > 0 {
		return ""
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

func quoteFromLiteLLM(models map[string]liteLLMModelPrice, raw string, now time.Time) modelPriceQuote {
	model := strings.ToLower(strings.TrimSpace(raw))
	// Resolve known namespace spellings for first-party APIs. Explicit
	// marketplace paths stay qualified so their rates cannot replace base rates.
	if strings.HasPrefix(model, "google/") {
		model = "gemini/" + strings.TrimPrefix(model, "google/")
	} else {
		model = strings.TrimPrefix(model, "models/")
	}

	provider, name, qualified := strings.Cut(model, "/")
	candidates := []string{model}
	if qualified {
		if provider == liteLLMProvider(name) {
			candidates = append(candidates, name)
		}
	} else if provider = liteLLMProvider(model); provider != "" {
		candidates = []string{provider + "/" + model, model}
	}
	if provider == "deepseek" {
		if id := deepSeekPriceID(raw); id != "" && id != strings.TrimPrefix(model, "deepseek/") {
			candidates = append(candidates, "deepseek/"+id, id)
		}
	}
	if provider == "gemini" {
		geminiModel := strings.TrimPrefix(model, "gemini/")
		// The console exposes these two models without the preview suffix.
		switch geminiModel {
		case "gemini-3.1-pro":
			candidates = append(candidates, "gemini/gemini-3.1-pro-preview")
		case "gemini-2.5-flash-tts":
			candidates = append(candidates, "gemini/gemini-2.5-flash-preview-tts")
		}
	}
	today := now.UTC().Format(time.DateOnly)
	for _, id := range candidates {
		entry, ok := models[id]
		if !ok || (provider != "" && entry.Provider != provider) || (entry.Retired != "" && entry.Retired <= today) {
			continue
		}
		quote := modelPriceQuote{
			Model: id, Provider: entry.Provider, Source: liteLLMSourceURL,
			Input: liteLLMPricePerMillion(entry.Input), Output: liteLLMPricePerMillion(entry.Output),
			Write5m: liteLLMPricePerMillion(entry.Write), Write1h: liteLLMPricePerMillion(entry.Write1h),
			Read: liteLLMPricePerMillion(entry.Read),
		}
		if entry.Read == nil {
			quote.Read = liteLLMPricePerMillion(entry.ReadHit)
		}
		if source, err := url.Parse(entry.Source); err == nil && source.Scheme == "https" && source.Host != "" && source.User == nil {
			quote.Source = source.String()
		}
		if quote.Input != "" || quote.Output != "" {
			return quote
		}
	}
	return modelPriceQuote{}
}

func deepSeekPriceID(raw string) string {
	model := strings.ToLower(strings.TrimSpace(raw))
	model = strings.TrimPrefix(strings.TrimPrefix(model, "models/"), "deepseek/")
	switch model {
	case "deepseek-flash", "deepseek-v4.1-flash", "deepseek-v4.1-flash-1017", "deepseek-v4.1-flash-1214",
		"deepseek-v4-flash", "deepseek-v4-flash-vision-exp":
		return "deepseek-flash"
	case "deepseek-v4-pro", "deepseek-v4-pro-0813":
		return "deepseek-v4-pro"
	default:
		return ""
	}
}

func (s *Service) liteQuote(w http.ResponseWriter, r *http.Request) {
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	if !catalogModelValid(model) {
		http.Error(w, "invalid model", 400)
		return
	}
	models, updated, stale := liteLLMPrices.load(r.Context(), fetchLiteLLMPrices)
	if models == nil {
		http.Error(w, "catalog unavailable", 502)
		return
	}
	quote := quoteFromLiteLLM(models, model, time.Now())
	if quote.Model == "" {
		http.Error(w, "no token rate", 404)
		return
	}
	quote.Updated, quote.Stale = updated, stale
	writeJSON(w, 200, quote)
}
