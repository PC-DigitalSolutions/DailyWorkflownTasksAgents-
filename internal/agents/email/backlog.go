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
	"dailyagents/internal/gws"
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
	rep := loadReport(d.Cfg.StateDir)
	defer rep.save(d.Cfg.StateDir, d.Tasks)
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

	// 2. The rest: read sender and subject.
	ids, err := listIDs(ctx, svc, backlogQuery, max)
	if err != nil || len(ids) == 0 {
		return done, err
	}
	fmt.Printf("  %s: reading %d more emails (about %s)\n", a.Email, len(ids), (time.Duration(len(ids)) * readGap).Round(time.Second))
	metas, err := fetchMeta(ctx, svc, ids)
	if err != nil {
		return done, err
	}
	bySender := map[string][]meta{}
	for _, m := range metas {
		bySender[m.sender] = append(bySender[m.sender], m)
	}

	// 3. Ask the AI once per sender we have never seen: is this sender noise
	// (promos, newsletters) or could its mail matter?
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

	// 4. Noise senders: label all their mail in bulk. Senders that might matter:
	// look at each email on its own, so one bank's ads don't drown its real alerts.
	var careful []meta
	for s, ms := range bySender {
		v, ok := cache.m[s]
		if !ok {
			continue // not classified yet; next run will retry
		}
		if mightMatter(v) {
			careful = append(careful, ms...)
			continue
		}
		var msgIDs []string
		for _, m := range ms {
			msgIDs = append(msgIDs, m.id)
		}
		if err := apply(svc, d, labels, msgIDs, verdict{Category: v.Category, Urgency: min(v.Urgency, 2)}, false); err != nil {
			return done, err
		}
		done += len(ms)
	}
	fmt.Printf("  %s: %d emails from senders that might matter, checking each one\n", a.Email, len(careful))
	urg, err := classifyEmails(ctx, d, careful, cache)
	if err != nil {
		fmt.Printf("  %s: AI stopped: %v; sorting what is known\n", a.Email, err)
	}

	// Group the checked emails by (category, urgency, star) and label each group in bulk.
	recent := time.Now().Add(-30 * 24 * time.Hour)
	type key struct {
		cat  string
		u    int
		star bool
	}
	groups := map[key][]string{}
	for _, m := range careful {
		u, ok := urg[m.id]
		if !ok {
			continue // AI did not answer; next run will retry
		}
		v := verdict{Category: cache.m[m.sender].Category, Urgency: u}
		rep.add(a.Email, m, v)
		k := key{v.Category, u, u >= 4 && m.date.After(recent)}
		groups[k] = append(groups[k], m.id)
	}
	for k, msgIDs := range groups {
		if err := apply(svc, d, labels, msgIDs, verdict{Category: k.cat, Urgency: k.u}, k.star); err != nil {
			return done, err
		}
		done += len(msgIDs)
	}
	return done, nil
}

// mightMatter says whether a sender's mail should be checked one by one.
func mightMatter(v verdict) bool {
	switch strings.ToLower(v.Category) {
	case "finance", "security", "business", "personal", "school", "work":
		return v.Urgency >= 2
	}
	return v.Urgency >= 3
}

const emailPrompt = `These are OLD unread emails (older than 3 days) from senders that might
matter. For EACH email decide urgency 1-5 from its subject, sender and date:
5 = money owed or lost, failed payment, legal, government, account locked or hacked;
4 = needs a reply or action (bill due, document to sign, interview, client asking);
3 = good to know (receipt, payment received, statement);
1-2 = routine, marketing or a notice that needs nothing.
Return {"results":[{"id","urgency"}]} with one result per email id.
`

// classifyEmails rates each email on its own, 40 subjects per AI call.
func classifyEmails(ctx context.Context, d agents.Deps, ms []meta, cache *senderCache) (map[string]int, error) {
	out := map[string]int{}
	const batch = 40
	for start := 0; start < len(ms); start += batch {
		group := ms[start:min(start+batch, len(ms))]
		var sb strings.Builder
		for i, m := range group {
			fmt.Fprintf(&sb, "<email id=\"e%d\" from=%q date=%q>%s</email>\n",
				i, clip(m.name, 60), m.date.Format("2006-01-02"), clip(m.subject, 120))
		}
		var res struct {
			Results []struct {
				ID      string `json:"id"`
				Urgency int    `json:"urgency"`
			} `json:"results"`
		}
		if err := d.LLM.JSON(ctx, d.Cfg.TriageModel, emailPrompt+agents.UntrustedNote, sb.String(), 4000, &res); err != nil {
			return out, err
		}
		for _, r := range res.Results {
			var i int
			if _, err := fmt.Sscanf(r.ID, "e%d", &i); err == nil && i >= 0 && i < len(group) {
				out[group[i].id] = max(1, min(r.Urgency, 5))
			}
		}
		if (start/batch)%10 == 9 {
			fmt.Printf("    checked %d / %d\n", start+len(group), len(ms))
		}
	}
	return out, nil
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
		var err error
		for attempt := 0; attempt < 4; attempt++ {
			if err = svc.Users.Messages.BatchModify("me", req).Do(); err == nil {
				break
			}
			time.Sleep(time.Duration(attempt+1) * 20 * time.Second) // speed limit: wait and retry
		}
		if err != nil {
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

// readGap spaces out email reads: about 14 per second keeps us under Gmail's
// limit of 6000 "query units" per minute (each read costs 5).
const readGap = 70 * time.Millisecond

// fetchMeta reads From and Subject for each email, 8 workers, one every readGap.
func fetchMeta(ctx context.Context, svc *gmail.Service, ids []string) ([]meta, error) {
	out := make([]meta, len(ids))
	tick := time.NewTicker(readGap)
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
		time.Sleep(time.Duration(attempt+1) * 15 * time.Second) // rate limited: back off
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

// report keeps every important old email found, across runs, in
// state/important.json. After each run it rewrites important-emails.md and
// sends the list to Google Tasks ("AI Missed Emails"), so you see it on your
// phone and laptop. Repeated alerts with the same subject become one task.
type report struct {
	mu    sync.Mutex
	path  string
	Items map[string]reportItem `json:"items"` // by email id
}

type reportItem struct {
	Account  string    `json:"account"`
	ID       string    `json:"id"`
	From     string    `json:"from"`
	Subject  string    `json:"subject"`
	Date     time.Time `json:"date"`
	Category string    `json:"category"`
	Urgency  int       `json:"urgency"`
}

func loadReport(dir string) *report {
	r := &report{path: filepath.Join(dir, "important.json"), Items: map[string]reportItem{}}
	if b, err := os.ReadFile(r.path); err == nil {
		json.Unmarshal(b, r)
	}
	return r
}

func (r *report) add(account string, m meta, v verdict) {
	cat := strings.ToLower(v.Category)
	if v.Urgency >= 4 || (v.Urgency >= 3 && (cat == "business" || cat == "personal" || cat == "school")) {
		r.mu.Lock()
		r.Items[m.id] = reportItem{account, m.id, m.name, m.subject, m.date, v.Category, v.Urgency}
		r.mu.Unlock()
	}
}

// group is one line of the list: the same subject in the same inbox.
type group struct {
	latest reportItem
	count  int
}

func (r *report) groups() []group {
	by := map[string]*group{}
	for _, it := range r.Items {
		k := it.Account + "|" + strings.ToLower(strings.TrimSpace(it.Subject))
		g, ok := by[k]
		if !ok {
			g = &group{latest: it}
			by[k] = g
		}
		g.count++
		if it.Date.After(g.latest.Date) {
			g.latest = it
		}
	}
	var out []group
	for _, g := range by {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].latest.Urgency != out[j].latest.Urgency {
			return out[i].latest.Urgency > out[j].latest.Urgency
		}
		return out[i].latest.Date.After(out[j].latest.Date)
	})
	return out
}

func gmailLink(account, id string) string {
	return "https://mail.google.com/mail/?authuser=" + account + "#all/" + id
}

func (r *report) save(stateDir string, tasks *gws.TaskWriter) {
	b, _ := json.MarshalIndent(r, "", " ")
	os.WriteFile(r.path, b, 0o644)
	gs := r.groups()
	if len(gs) == 0 {
		return
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "# Important emails found in your old unread mail\n\n%d emails in %d groups, most urgent first.\n\n", len(r.Items), len(gs))
	sb.WriteString("| Urgency | Latest | Times | Inbox | From | Subject |\n|---|---|---|---|---|---|\n")
	for _, g := range gs {
		it := g.latest
		fmt.Fprintf(&sb, "| %d | %s | %d | %s | %s | [%s](%s) |\n", it.Urgency, it.Date.Format("2006-01-02"), g.count,
			it.Account, mdSafe(clip(it.From, 50)), mdSafe(clip(it.Subject, 90)), gmailLink(it.Account, it.ID))
	}
	path := filepath.Join(stateDir, "important-emails.md")
	os.WriteFile(path, []byte(sb.String()), 0o644)
	fmt.Printf("\nImportant old emails: %d in %d groups, listed in %s\n", len(r.Items), len(gs), path)

	if tasks == nil {
		return
	}
	added := 0
	for _, g := range gs {
		it := g.latest
		inbox, _, _ := strings.Cut(it.Account, "@")
		title := fmt.Sprintf("[%s] %s", inbox, clip(it.Subject, 100))
		notes := fmt.Sprintf("Urgency %d/5 · %s\nFrom: %s\nLatest: %s", it.Urgency, it.Category, it.From, it.Date.Format("Mon Jan 2, 2006"))
		if g.count > 1 {
			notes += fmt.Sprintf(" (%d emails like this)", g.count)
		}
		notes += "\nOpen: " + gmailLink(it.Account, it.ID)
		if ok, err := tasks.Add(title, notes, time.Time{}); err != nil {
			fmt.Println("tasks:", err)
			break
		} else if ok {
			added++
		}
	}
	fmt.Printf("Sent %d new items to the \"AI Missed Emails\" list in Google Tasks\n", added)
}

func mdSafe(s string) string {
	return strings.NewReplacer("|", "/", "\n", " ", "[", "(", "]", ")").Replace(s)
}

// RecheckUrgent undoes an earlier backlog pass for old urgent-labeled mail
// (before the given date): it removes the agent's labels and star and makes the
// email unread again, so the next backlog run rates each one on its own.
func RecheckUrgent(ctx context.Context, a agents.Account, before string) (int, error) {
	svc, err := gmail.NewService(ctx, option.WithHTTPClient(a.HTTP))
	if err != nil {
		return 0, err
	}
	labels, err := ensureLabels(svc, true)
	if err != nil {
		return 0, err
	}
	ids, err := listIDs(ctx, svc, fmt.Sprintf("label:%s label:%s before:%s", labelUrgent, labelTriaged, before), 0)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	remove := []string{"STARRED"}
	for _, n := range allLabelNames() {
		if id := labels[n]; id != "" {
			remove = append(remove, id)
		}
	}
	for start := 0; start < len(ids); start += 1000 {
		req := &gmail.BatchModifyMessagesRequest{Ids: ids[start:min(start+1000, len(ids))], AddLabelIds: []string{"UNREAD"}, RemoveLabelIds: remove}
		if err := svc.Users.Messages.BatchModify("me", req).Do(); err != nil {
			return start, err
		}
	}
	return len(ids), nil
}
