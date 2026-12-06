// Package llm is a tiny Claude Messages API client with a per-run token budget.
// It uses plain net/http so there is no SDK to keep in sync.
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

type Client struct {
	key    string
	http   *http.Client
	budget int

	mu   sync.Mutex
	used int
}

func New(apiKey string, tokenBudget int) *Client {
	return &Client{key: apiKey, http: &http.Client{Timeout: 90 * time.Second}, budget: tokenBudget}
}

func (c *Client) Used() int { c.mu.Lock(); defer c.mu.Unlock(); return c.used }

type msg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type request struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens"`
	System    string `json:"system,omitempty"`
	Messages  []msg  `json:"messages"`
}

type response struct {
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

// Text sends one prompt and returns the reply text.
func (c *Client) Text(ctx context.Context, model, system, user string, maxTokens int) (string, error) {
	if c.key == "" {
		return "", errors.New("ANTHROPIC_API_KEY is not set")
	}
	c.mu.Lock()
	if c.used >= c.budget {
		c.mu.Unlock()
		return "", ErrBudget
	}
	c.mu.Unlock()

	body, _ := json.Marshal(request{Model: model, MaxTokens: maxTokens, System: system,
		Messages: []msg{{Role: "user", Content: user}}})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.anthropic.com/v1/messages", bytes.NewReader(body))
	req.Header.Set("x-api-key", c.key)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", fmt.Errorf("claude: bad response (%d): %s", resp.StatusCode, truncate(string(raw), 300))
	}
	if resp.StatusCode != http.StatusOK {
		m := string(raw)
		if r.Error != nil {
			m = r.Error.Message
		}
		return "", fmt.Errorf("claude: %d %s", resp.StatusCode, m)
	}
	c.mu.Lock()
	c.used += r.Usage.InputTokens + r.Usage.OutputTokens
	c.mu.Unlock()

	var sb strings.Builder
	for _, b := range r.Content {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String(), nil
}

// JSON asks for a JSON reply and decodes it into out.
func (c *Client) JSON(ctx context.Context, model, system, user string, maxTokens int, out any) error {
	txt, err := c.Text(ctx, model, system+"\n\nReply with JSON only. No prose, no code fences.", user, maxTokens)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(extractJSON(txt)), out); err != nil {
		return fmt.Errorf("claude returned invalid JSON: %w: %s", err, truncate(txt, 300))
	}
	return nil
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
