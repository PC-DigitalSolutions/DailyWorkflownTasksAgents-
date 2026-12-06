// Package social is Agent 3: content and ads. Once a day it turns your idea
// list into platform-ready drafts for LinkedIn, Facebook and Instagram, saves
// them to a file, and queues each post for approval. Nothing is published
// until you approve it, and ad spend is always a guarded action.
package social

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dailyagents/internal/agents"
	"dailyagents/internal/guard"
)

type draft struct {
	Platform  string   `json:"platform"` // linkedin, facebook, instagram
	Text      string   `json:"text"`
	Hashtags  []string `json:"hashtags"`
	ImageIdea string   `json:"image_idea"`
	BestTime  string   `json:"best_time"` // e.g. "Tue 9:00"
}

func Run(ctx context.Context, d agents.Deps) error {
	ideas, err := os.ReadFile("content/ideas.md")
	if err != nil {
		fmt.Println("social: add content/ideas.md to get daily drafts")
		return nil
	}
	brand, _ := os.ReadFile("content/brand.md")

	system := `You are a social media writer for a small new business.
Write one post per platform (linkedin, facebook, instagram) from the most
timely idea. Match each platform: LinkedIn professional and useful, Facebook
friendly, Instagram short with a visual hook. No false claims, no fake
reviews, no prices or offers that are not in the ideas.
Return {"idea":"...","posts":[{"platform","text","hashtags":[],"image_idea","best_time"}]}.
` + agents.UntrustedNote
	user := "<brand>\n" + string(brand) + "\n</brand>\n<idea>\n" + string(ideas) + "\n</idea>"
	var out struct {
		Idea  string  `json:"idea"`
		Posts []draft `json:"posts"`
	}
	if err := d.LLM.JSON(ctx, d.Cfg.WriterModel, system, user, 2000, &out); err != nil {
		return err
	}

	day := time.Now().In(d.Loc).Format("2006-01-02")
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Drafts for %s\n\nIdea: %s\n", day, out.Idea)
	for _, p := range out.Posts {
		fmt.Fprintf(&sb, "\n## %s (best time %s)\n\n%s\n\n%s\n\nImage: %s\n",
			p.Platform, p.BestTime, p.Text, strings.Join(p.Hashtags, " "), p.ImageIdea)
		a, err := d.Guard.Propose("social", guard.PublishPost, p.Platform+": "+clip(p.Text, 60), p)
		if err != nil {
			return err
		}
		fmt.Printf("social: queued %s draft for approval (id %s)\n", p.Platform, a.ID)
	}
	path := filepath.Join(d.Cfg.StateDir, "drafts", day+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		return err
	}
	fmt.Println("social: drafts saved to", path)
	return nil
}

func clip(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
