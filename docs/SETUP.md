# Phase 0 setup (about 30 minutes, $0)

Everything below runs in PowerShell from the project folder (`C:\CyberLab\Daily Agents`).

## 1. Tools

```powershell
winget install --id GoLang.Go -e
winget install --id GitHub.cli -e
```

Close and reopen PowerShell, then check `go version`.

## 2. Claude API key (the only paid part, about $3-8 a month)

1. Go to https://console.anthropic.com, add a small credit amount ($5 is plenty to start).
2. In **Settings > Limits**, set a monthly spend limit (for example $10). This is your hard budget cap.
3. Create an API key and keep it for step 4.

The code also caps each run at `MAX_TOKENS_PER_RUN` (40,000 tokens by default), and only calls Claude when there is new mail.

## 3. Google OAuth client (free)

1. Open https://console.cloud.google.com and create a project named `daily-agents`.
2. **APIs & Services > Library**: enable **Gmail API**, **Google Calendar API** and **Google Tasks API**.
3. **Google Auth Platform > Branding / Audience**: choose **External**, fill in the app name and your email,
   and add your own Gmail address under **Test users**.
4. **Data access**: add the scopes `gmail.modify`, `calendar.readonly` and `tasks`.
5. **Clients > Create client**: type **Desktop app**. Copy the client ID and client secret.

> Important: while the app is in **Testing**, Google expires the refresh token after 7 days.
> Once things work, go to **Audience** and click **Publish app** (you can stay unverified for
> personal use; you will just see a warning screen when you sign in). Published apps keep the token.

## 4. Local config

```powershell
Copy-Item .env.example .env
notepad .env
```

Paste `ANTHROPIC_API_KEY`, `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET`. Then sign in once:

```powershell
go run ./cmd/agents auth
```

A browser opens. Sign in with the Gmail account the agents should manage, and paste the printed
`GOOGLE_REFRESH_TOKEN=...` line into `.env`.

## 5. First run (safe, read-only)

```powershell
go test ./...
go run ./cmd/agents run -force
```

`DRY_RUN=true` is the default, so this only prints what the agents would do. When the output looks
right, set `DRY_RUN=false` in `.env` and run again: you will see `AI-Triaged` / `AI-Urgent` labels in
Gmail and a new **AI Agents** list in Google Tasks.

## 6. Run it every 30 minutes on GitHub Actions (free)

```powershell
gh auth login
gh secret set ANTHROPIC_API_KEY
gh secret set GOOGLE_CLIENT_ID
gh secret set GOOGLE_CLIENT_SECRET
gh secret set GOOGLE_REFRESH_TOKEN
gh variable set TIME_ZONE --body "America/New_York"
gh variable set DRY_RUN --body "true"
```

Then trigger a test run with `gh workflow run daily-agents` and watch it with `gh run watch`.
When you trust it, `gh variable set DRY_RUN --body "false"`.

Minutes: a private repo gets 2,000 free Actions minutes a month (3,000 with GitHub Pro from the
Student Pack). This job uses about 1,500. If you go over, make the repo public (secrets stay
secret) or change the cron to every hour.

## Approvals

Anything that cannot be undone (send email, delete, publish, spend, invite) is only ever *proposed*.

```powershell
go run ./cmd/agents approvals
go run ./cmd/agents approve <id>
go run ./cmd/agents reject <id>
```

Phase 0 note: these commands act on your local `state` folder. Approving from your phone for the
GitHub Actions runs is part of phase 1 (the queue will move into a Google Tasks list).
