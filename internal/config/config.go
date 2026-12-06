// Package config loads settings from environment variables, with an optional
// .env file for local runs. On GitHub Actions the values come from repo secrets.
package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	AnthropicKey string
	TriageModel  string // cheap, fast model for classification
	WriterModel  string // better model for social copy

	GoogleClientID     string
	GoogleClientSecret string
	GoogleRefreshToken string

	DryRun          bool // when true, nothing is written anywhere except local state
	MaxEmailsPerRun int
	MaxTokensPerRun int // hard budget cap for one run (input+output)
	TimeZone        string
	StateDir        string
	TaskListName    string
}

// Load reads .env (if present) and then the environment. Real env vars win.
func Load() Config {
	loadDotEnv(".env")
	return Config{
		AnthropicKey:       os.Getenv("ANTHROPIC_API_KEY"),
		TriageModel:        get("TRIAGE_MODEL", "claude-haiku-5-5"),
		WriterModel:        get("WRITER_MODEL", "claude-haiku-5-5"),
		GoogleClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		GoogleRefreshToken: os.Getenv("GOOGLE_REFRESH_TOKEN"),
		DryRun:             getBool("DRY_RUN", true), // safe by default
		MaxEmailsPerRun:    getInt("MAX_EMAILS_PER_RUN", 25),
		MaxTokensPerRun:    getInt("MAX_TOKENS_PER_RUN", 40000),
		TimeZone:           get("TIME_ZONE", "America/New_York"),
		StateDir:           get("STATE_DIR", "state"),
		TaskListName:       get("TASK_LIST_NAME", "AI Agents"),
	}
}

// RequireGoogle returns an error naming any missing Google setting.
func (c Config) RequireGoogle() error {
	var missing []string
	if c.GoogleClientID == "" {
		missing = append(missing, "GOOGLE_CLIENT_ID")
	}
	if c.GoogleClientSecret == "" {
		missing = append(missing, "GOOGLE_CLIENT_SECRET")
	}
	if c.GoogleRefreshToken == "" {
		missing = append(missing, "GOOGLE_REFRESH_TOKEN (run: go run ./cmd/agents auth)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing settings: %s", strings.Join(missing, ", "))
	}
	return nil
}

func get(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func getBool(k string, def bool) bool {
	v, err := strconv.ParseBool(get(k, strconv.FormatBool(def)))
	if err != nil {
		return def
	}
	return v
}

func getInt(k string, def int) int {
	v, err := strconv.Atoi(get(k, strconv.Itoa(def)))
	if err != nil {
		return def
	}
	return v
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
}
