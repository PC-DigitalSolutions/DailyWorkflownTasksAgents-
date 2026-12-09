// Package llm is a tiny model client with a per-run token budget. It talks to
// Google Gemini (free tier, the default) or Anthropic Claude over plain
// net/http, so there is no SDK to keep in sync.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

var ErrBudget = errors.New("token budget for this run is used up")

type Provider string

const (
	Gemini    Provider = "gemini"
	Anthropic Provider = "anthropic"
)

type Client struct {
	provider Provider
	key      string
	http     *http.Client
	budget   int

	mu   sync.Mutex
	used int
}

func New(p Provider, apiKey string, tokenBudget int) *Client {
	return &Client{provider: p, key: apiKey, http: &http.Client{Timeout: 90 * time.Second}, budget: tokenBudget}
}

func (c *Client) Used() int { c.mu.Lock(); defer c.mu.Unlock(); return c.used }

// Text sends one prompt and returns the reply text.
func (c *Client) Text(ctx context.Context, model, system, user string, maxTokens int) (string, error) {
	if c.key == "" {
		return "", fmt.Errorf("no API key set for provider %q", c.provider)
	}
	c.mu.Lock()
	if c.used >= c.budget {
		c.mu.Unlock()
		return "", ErrBudget
	}
	c.mu.Unlock()

	var (
		txt  string
		used int
		err  error
	)
	for attempt := 0; attempt < 3; attempt++ {
		if c.provider == Anthropic {
			txt, used, err = c.anthropic(ctx, model, system, user, maxTokens)
		} else {
			txt, used, err = c.gemini(ctx, model, system, user, maxTokens)
		}
		var rl *rateLimitErr
		if !errors.As(err, &rl) {
			break
		}
		// Free-tier per-minute limit: wait and retry.
		select {
		case <-time.After(time.Duration(20*(attempt+1)) * time.Second):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.used += used
	c.mu.Unlock()
	return txt, nil
}

// JSON asks for a JSON reply and decodes it into out.
func (c *Client) JSON(ctx context.Context, model, system, user string, maxTokens int, out any) error {
	txt, err := c.Text(ctx, model, system+"\n\nReply with JSON only. No prose, no code fences.", user, maxTokens)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(extractJSON(txt)), out); err != nil {
		return fmt.Errorf("model returned invalid JSON: %w: %s", err, truncate(txt, 300))
	}
	return nil
}

type rateLimitErr struct{ msg string }

func (e *rateLimitErr) Error() string { return "rate limited: " + e.msg }

// ---------- Gemini ----------

type gPart struct {
	Text string `json:"text"`
}
type gContent struct {
	Role  string  `json:"role,omitempty"`
	Parts []gPart `json:"parts"`
}

func (c *Client) gemini(ctx context.Context, model, system, user string, maxTokens int) (string, int, error) {
	body, _ := json.Marshal(map[string]any{
		"systemInstruction": gContent{Parts: []gPart{{Text: system}}},
		"contents":          []gContent{{Role: "user", Parts: []gPart{{Text: user}}}},
		"generationConfig":  map[string]any{"maxOutputTokens": maxTokens, "temperature": 0.3},
	})
	url := "https://generativelanguage.googleapis.com/v1beta/models/" + model + ":generateContent"
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("x-goog-api-key", c.key)
	req.Header.Set("content-type", "application/json")

	raw, status, err := c.do(req)
	if err != nil {
		return "", 0, err
	}
	var r struct {
		Candidates []struct {
			Content      gContent `json:"content"`
			FinishReason string   `json:"finishReason"`
		} `json:"candidates"`
		UsageMetadata struct {
			TotalTokenCount int `json:"totalTokenCount"`
		} `json:"usageMetadata"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	json.Unmarshal(raw, &r)
	if status == http.StatusTooManyRequests {
		return "", 0, &rateLimitErr{msg: errMsg(r.Error, raw)}
	}
	if status != http.StatusOK {
		return "", 0, fmt.Errorf("gemini: %d %s", status, errMsg(r.Error, raw))
	}
	if len(r.Candidates) == 0 {
		return "", 0, fmt.Errorf("gemini: empty answer: %s", truncate(string(raw), 300))
	}
	cand := r.Candidates[0]
	if cand.FinishReason == "MAX_TOKENS" {
		return "", r.UsageMetadata.TotalTokenCount, errors.New("gemini: answer was cut off (max tokens); use a smaller batch")
	}
	var sb strings.Builder
	for _, p := range cand.Content.Parts {
		sb.WriteString(p.Text)
	}
	return sb.String(), r.UsageMetadata.TotalTokenCount, nil
}

// ---------- Anthropic ----------

func (c *Client) anthropic(ctx context.Context, model, system, user string, maxTokens int) (string, int, error) {
	body, _ := json.Marshal(map[string]any{
		"model": model, "max_tokens": maxTokens, "system": system,
		"messages": []map[string]string{{"role": "user", "content": user}},
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.anthropic.com/v1/messages", bytes.NewReader(body))
	req.Header.Set("x-api-key", c.key)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")

	raw, status, err := c.do(req)
	if err != nil {
		return "", 0, err
	}
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	json.Unmarshal(raw, &r)
	if status == http.StatusTooManyRequests {
		return "", 0, &rateLimitErr{msg: errMsg(r.Error, raw)}
	}
	if status != http.StatusOK {
		return "", 0, fmt.Errorf("claude: %d %s", status, errMsg(r.Error, raw))
	}
	var sb strings.Builder
	for _, b := range r.Content {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String(), r.Usage.InputTokens + r.Usage.OutputTokens, nil
}

// ---------- helpers ----------

func (c *Client) do(req *http.Request) ([]byte, int, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return raw, resp.StatusCode, err
}

func errMsg(e *struct {
	Message string `json:"message"`
}, raw []byte) string {
	if e != nil && e.Message != "" {
		return e.Message
	}
	return truncate(string(raw), 300)
}

// extractJSON trims code fences or stray text around the first JSON value.
func extractJSON(s string) string {
	s = strings.TrimSpace(s)
	start := strings.IndexAny(s, "{[")
	if start < 0 {
		return s
	}
	end := strings.LastIndexAny(s, "}]")
	if end < start {
		return s[start:]
	}
	return s[start : end+1]
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
