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
	Provider     string // gemini (free tier, default) or anthropic
	GeminiKey    string
	AnthropicKey string
	TriageModel  string // cheap, fast model for classification
	WriterModel  string // model for social copy

	GoogleClientID     string
	GoogleClientSecret string
	Accounts           []Account // every Gmail the agents manage
	PrimaryAccount     string    // the account whose Google Tasks get the to-dos and approvals

	DryRun          bool // when true, nothing is written anywhere except local state
	MaxEmailsPerRun int
	MaxTokensPerRun int // hard budget cap for one run (input+output)
	TimeZone        string
	StateDir        string
	TaskListName    string
	ApprovalList    string // Google Tasks list you tick on your phone to approve
	MarkRead        bool   // mark triaged mail as read (urgent mail is starred)
	Verbose         bool   // print email subjects and agenda (turn off where logs are public)
}

// Load reads .env (if present) and then the environment. Real env vars win.
func Load() Config {
	loadDotEnv(".env")
	provider := strings.ToLower(get("LLM_PROVIDER", "gemini"))
	defModel := "gemini-3.5-flash-lite" // free tier
	if provider == "anthropic" {
		defModel = "claude-haiku-5-5"
	}
	// Ignore a model name left over from the other provider (e.g. an old .env).
	model := func(k string) string {
		m := get(k, defModel)
		if (provider == "gemini") != strings.HasPrefix(m, "gemini") {
			return defModel
		}
		return m
	}
	return Config{
		Provider:           provider,
		GeminiKey:          os.Getenv("GEMINI_API_KEY"),
		AnthropicKey:       os.Getenv("ANTHROPIC_API_KEY"),
		TriageModel:        model("TRIAGE_MODEL"),
		WriterModel:        model("WRITER_MODEL"),
		GoogleClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		Accounts:           parseAccounts(os.Getenv("GOOGLE_ACCOUNTS"), os.Getenv("GOOGLE_REFRESH_TOKEN")),
		PrimaryAccount:     strings.ToLower(os.Getenv("PRIMARY_ACCOUNT")),
		DryRun:             getBool("DRY_RUN", true), // safe by default
		MaxEmailsPerRun:    getInt("MAX_EMAILS_PER_RUN", 60),
		MaxTokensPerRun:    getInt("MAX_TOKENS_PER_RUN", 150000),
		TimeZone:           get("TIME_ZONE", "America/New_York"),
		StateDir:           get("STATE_DIR", "state"),
		TaskListName:       get("TASK_LIST_NAME", "AI Agents"),
		ApprovalList:       get("APPROVAL_LIST_NAME", "AI Approvals"),
		MarkRead:           getBool("MARK_READ", true),
		Verbose:            getBool("VERBOSE", true),
	}
}

// LLMKey returns the API key for the chosen provider.
func (c Config) LLMKey() string {
	if c.Provider == "anthropic" {
		return c.AnthropicKey
	}
	return c.GeminiKey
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
	if len(c.Accounts) == 0 {
		missing = append(missing, "GOOGLE_ACCOUNTS (run: go run ./cmd/agents auth)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing settings: %s", strings.Join(missing, ", "))
	}
	return nil
}

// Account is one connected Gmail and its long-lived sign-in token.
type Account struct {
	Email        string
	RefreshToken string
}

// Primary returns the account that holds the Google Tasks lists.
func (c Config) Primary() Account {
	for _, a := range c.Accounts {
		if a.Email == c.PrimaryAccount {
			return a
		}
	}
	return c.Accounts[0]
}

// parseAccounts reads "email=token email=token ..." (spaces or new lines).
// A single legacy GOOGLE_REFRESH_TOKEN still works as one unnamed account.
func parseAccounts(list, legacy string) []Account {
	var out []Account
	for _, f := range strings.Fields(list) {
		email, tok, ok := strings.Cut(f, "=")
		if ok && email != "" && tok != "" {
			out = append(out, Account{Email: strings.ToLower(email), RefreshToken: tok})
		}
	}
	if len(out) == 0 && legacy != "" {
		out = append(out, Account{Email: "me", RefreshToken: legacy})
	}
	return out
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
