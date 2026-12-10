package email

// The backlog sorter handles tens of thousands of old unread emails while
// staying inside the free AI tier:
//
//  1. Rules first, no AI: mail Gmail already put in the Promotions, Social or
//     Forums tab is labeled and marked read in bulk (1000 per request).
//  2. Everything else is grouped by SENDER. The AI is asked once per sender
//     (with a few sample subjects), not once per email, and the answer is
//     cached in state/senders.json so a sender is never asked about twice.
//  3. Every email it finishes gets the AI-Triaged marker, so the next run
//     skips it. Stop it any time and run it again to continue.
//
// Old mail gets labels and is marked read. Urgent old mail is labeled
// AI-Urgent, and starred only if it is from the last 30 days. No tasks are
// created for old mail.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	netmail "net/mail"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"

	"dailyagents/internal/agents"
)

const backlogQuery = "in:inbox is:unread older_than:3d -label:" + labelTriaged

type verdict struct {
	Category string `json:"category"`
	Urgency  int    `json:"urgency"`
}

type senderCache struct {
	path string
	mu   sync.Mutex
	m    map[string]verdict
}

func loadSenders(dir string) *senderCache {
	c := &senderCache{path: filepath.Join(dir, "senders.json"), m: map[string]verdict{}}
	if b, err := os.ReadFile(c.path); err == nil {
		json.Unmarshal(b, &c.m)
	}
	return c
}

func (c *senderCache) save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	os.MkdirAll(filepath.Dir(c.path), 0o755)
	b, _ := json.MarshalIndent(c.m, "", " ")
	return os.WriteFile(c.path, b, 0o644)
}

// RunBacklog sorts up to max old unread emails per account (0 = no limit).
func RunBacklog(ctx context.Context, d agents.Deps, max int) error {
	cache := loadSenders(d.Cfg.StateDir)
	rep := &report{}
	defer rep.write(filepath.Join(d.Cfg.StateDir, "important-emails.md"))
	for _, a := range d.Accounts {
		start := time.Now()
		n, err := backlogAccount(ctx, d, a, cache, max, rep)
		fmt.Printf("%s: %d old emails sorted and marked read in %s\n", a.Email, n, time.Since(start).Round(time.Second))
		if err != nil {
			fmt.Printf("%s: stopped early: %v (run backlog again to continue)\n", a.Email, err)
		}
		if errors.Is(err, context.Canceled) {
			return err
		}
	}
	return cache.save()
}

func backlogAccount(ctx context.Context, d agents.Deps, a agents.Account, cache *senderCache, max int, rep *report) (int, error) {
	svc, err := gmail.NewService(ctx, option.WithHTTPClient(a.HTTP))
	if err != nil {
		return 0, err
	}
	labels, err := ensureLabels(svc, d.Cfg.DryRun, allLabelNames()...)
	if err != nil {
		return 0, err
	}
	done := 0

	// 1. Rules: Gmail's own tabs. No AI needed.
	for _, r := range []struct{ tab, label string }{
		{"promotions", "AI-Promotions"}, {"social", "AI-Social"}, {"forums", "AI-Newsletters"},
	} {
		ids, err := listIDs(ctx, svc, backlogQuery+" category:"+r.tab, 0)
		if err != nil {
			return done, err
		}
		v := verdict{Category: strings.TrimPrefix(r.label, "AI-"), Urgency: 1}
		if err := apply(svc, d, labels, ids, v, false); err != nil {
			return done, err
		}
		done += len(ids)
		fmt.Printf("  %s: %d from the %s tab\n", a.Email, len(ids), r.tab)
	}

	// 2. The rest: read sender and subject, then decide per sender.
	ids, err := listIDs(ctx, svc, backlogQuery, max)
	if err != nil || len(ids) == 0 {
		return done, err
	}
	fmt.Printf("  %s: reading %d more emails (about %s)\n", a.Email, len(ids), (time.Duration(len(ids)) * 25 * time.Millisecond).Round(time.Second))
	metas, err := fetchMeta(ctx, svc, ids)
	if err != nil {
		return done, err
	}
	bySender := map[string][]meta{}
	for _, m := range metas {
		bySender[m.sender] = append(bySender[m.sender], m)
	}

	// Ask the AI only about senders we have never seen.
	var unknown []string
	for s := range bySender {
		if _, ok := cache.m[s]; !ok {
			unknown = append(unknown, s)
		}
	}
	sort.Strings(unknown)
	fmt.Printf("  %s: %d senders, %d new to classify\n", a.Email, len(bySender), len(unknown))
	if err := classifySenders(ctx, d, cache, unknown, bySender); err != nil {
		fmt.Printf("  %s: AI stopped: %v; sorting what is known\n", a.Email, err)
	}

	// Apply: newest-30-days urgent mail also gets a star.
	recent := time.Now().Add(-30 * 24 * time.Hour)
	for s, ms := range bySender {
		v, ok := cache.m[s]
		if !ok {
			continue // not classified yet; next run will retry
		}
		var starIDs, plainIDs []string
		for _, m := range ms {
			rep.add(a.Email, m, v)
			if v.Urgency >= 4 && m.date.After(recent) {
				starIDs = append(starIDs, m.id)
			} else {
				plainIDs = append(plainIDs, m.id)
			}
		}
		if err := apply(svc, d, labels, plainIDs, v, false); err != nil {
			return done, err
		}
		if err := apply(svc, d, labels, starIDs, v, true); err != nil {
			return done, err
		}
		done += len(ms)
	}
	return done, nil
}

// apply labels a group of emails the same way and marks them read, 1000 at a time.
func apply(svc *gmail.Service, d agents.Deps, labels map[string]string, ids []string, v verdict, star bool) error {
	if len(ids) == 0 || d.Cfg.DryRun {
		return nil
	}
	base := changes(labels, triage{Category: v.Category, Urgency: min(v.Urgency, 3)}, d.Cfg.MarkRead)
	add := base.AddLabelIds
	if v.Urgency >= 4 {
		add = append(add, labels[labelUrgent])
	}
	if star {
		add = append(add, "STARRED")
	}
	for start := 0; start < len(ids); start += 1000 {
		req := &gmail.BatchModifyMessagesRequest{
			Ids:            ids[start:min(start+1000, len(ids))],
			AddLabelIds:    add,
			RemoveLabelIds: base.RemoveLabelIds,
		}
		if err := svc.Users.Messages.BatchModify("me", req).Do(); err != nil {
			return err
		}
	}
	return nil
}

func listIDs(ctx context.Context, svc *gmail.Service, q string, max int) ([]string, error) {
	var ids []string
	errEnough := errors.New("enough")
	err := svc.Users.Messages.List("me").Q(q).MaxResults(500).Pages(ctx, func(p *gmail.ListMessagesResponse) error {
		for _, m := range p.Messages {
			ids = append(ids, m.Id)
		}
		if max > 0 && len(ids) >= max {
			return errEnough
		}
		return nil
	})
	if errors.Is(err, errEnough) {
		err = nil
	}
	if max > 0 && len(ids) > max {
		ids = ids[:max]
	}
	return ids, err
}

type meta struct {
	id, sender, name, subject string
	date                      time.Time
}

// fetchMeta reads From and Subject for each email, 8 at a time, about 40 per
// second, which stays under Gmail's per-user speed limit.
func fetchMeta(ctx context.Context, svc *gmail.Service, ids []string) ([]meta, error) {
	out := make([]meta, len(ids))
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	jobs := make(chan int)
	var wg sync.WaitGroup
	var firstErr error
	var mu sync.Mutex
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				m, err := getMeta(svc, ids[i])
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					continue
				}
				out[i] = m
			}
		}()
	}
	for i := range ids {
		select {
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return nil, ctx.Err()
		case <-tick.C:
			jobs <- i
		}
		if (i+1)%2000 == 0 {
			fmt.Printf("    read %d / %d\n", i+1, len(ids))
		}
	}
	close(jobs)
	wg.Wait()

	// Keep the ones we could read; a few failures should not stop everything.
	var ok []meta
	for _, m := range out {
		if m.id != "" {
			ok = append(ok, m)
		}
	}
	if len(ok) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return ok, nil
}

func getMeta(svc *gmail.Service, id string) (meta, error) {
	var msg *gmail.Message
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		msg, err = svc.Users.Messages.Get("me", id).Format("metadata").MetadataHeaders("From", "Subject").
			Fields("id,internalDate,payload/headers").Do()
		if err == nil {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second) // rate limited: back off
	}
	if err != nil {
		return meta{}, err
	}
	m := meta{id: msg.Id, date: time.UnixMilli(msg.InternalDate)}
	for _, h := range msg.Payload.Headers {
		switch h.Name {
		case "From":
			m.name = h.Value
			if addr, err := netmail.ParseAddress(h.Value); err == nil {
				m.sender = strings.ToLower(addr.Address)
			} else {
				m.sender = strings.ToLower(strings.TrimSpace(h.Value))
			}
		case "Subject":
			m.subject = h.Value
		}
	}
	return m, nil
}

const senderPrompt = `You sort a backlog of OLD unread email (older than 3 days) for a recent
graduate who runs a small business (PC Digital Solutions). Each <sender> shows
who sent mail, how many emails, and a few subjects.
For each sender decide:
- category: exactly one of %s.
  Business = PC Digital Solutions clients and company mail; Work = jobs, gigs, employers.
- urgency 1-5 for this old mail: 4-5 only for bills, failed payments, debt,
  legal, government, or account security that may still need action.
  Marketing and newsletters are 1.
Return {"results":[{"id","category","urgency"}]} with one result per sender id.
`

func classifySenders(ctx context.Context, d agents.Deps, cache *senderCache, senders []string, by map[string][]meta) error {
	prompt := fmt.Sprintf(senderPrompt, strings.Join(categories, ", ")) + agents.UntrustedNote
	const batch = 40
	for start := 0; start < len(senders); start += batch {
		group := senders[start:min(start+batch, len(senders))]
		var sb strings.Builder
		for i, s := range group {
			ms := by[s]
			var subj []string
			for j := 0; j < len(ms) && j < 5; j++ {
				subj = append(subj, clip(ms[j].subject, 80))
			}
			fmt.Fprintf(&sb, "<sender id=\"s%d\" from=%q count=\"%d\">Subjects: %s</sender>\n",
				i, clip(ms[0].name, 80), len(ms), strings.Join(subj, " | "))
		}
		var out struct {
			Results []struct {
				ID       string `json:"id"`
				Category string `json:"category"`
				Urgency  int    `json:"urgency"`
			} `json:"results"`
		}
		if err := d.LLM.JSON(ctx, d.Cfg.TriageModel, prompt, sb.String(), 8000, &out); err != nil {
			return err
		}
		cache.mu.Lock()
		for _, r := range out.Results {
			var i int
			if _, err := fmt.Sscanf(r.ID, "s%d", &i); err != nil || i < 0 || i >= len(group) {
				continue
			}
			cache.m[group[i]] = verdict{Category: r.Category, Urgency: r.Urgency}
		}
		cache.mu.Unlock()
		cache.save() // save as we go, so a stop loses nothing
		fmt.Printf("    classified senders %d-%d of %d\n", start+1, start+len(group), len(senders))
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// report collects old emails worth a look: anything urgent, plus business,
// personal and school mail of normal importance. Written newest first.
type report struct {
	mu    sync.Mutex
	items []reportItem
}

type reportItem struct {
	account string
	m       meta
	v       verdict
}

func (r *report) add(account string, m meta, v verdict) {
	cat := strings.ToLower(v.Category)
	if v.Urgency >= 4 || (v.Urgency >= 3 && (cat == "business" || cat == "personal" || cat == "school")) {
		r.mu.Lock()
		r.items = append(r.items, reportItem{account, m, v})
		r.mu.Unlock()
	}
}

func (r *report) write(path string) {
	if len(r.items) == 0 {
		return
	}
	// Each run appends its own section, newest first.
	sort.Slice(r.items, func(i, j int) bool { return r.items[i].m.date.After(r.items[j].m.date) })
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Important emails found in your old unread mail\n\n%d emails, newest first. Urgent ones are labeled AI-Urgent in Gmail.\n\n", len(r.items))
	sb.WriteString("| Date | Urgency | Category | Inbox | From | Subject |\n|---|---|---|---|---|---|\n")
	for _, it := range r.items {
		link := "https://mail.google.com/mail/?authuser=" + it.account + "#all/" + it.m.id
		fmt.Fprintf(&sb, "| %s | %d | %s | %s | %s | [%s](%s) |\n", it.m.date.Format("2006-01-02"), it.v.Urgency, it.v.Category,
			it.account, mdSafe(clip(it.m.name, 50)), mdSafe(clip(it.m.subject, 90)), link)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(sb.String() + "\n")
	fmt.Printf("\nImportant old emails: %d, listed in %s\n", len(r.items), path)
}

func mdSafe(s string) string {
	return strings.NewReplacer("|", "/", "\n", " ", "[", "(", "]", ")").Replace(s)
}
