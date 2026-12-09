# Phase 0 setup (about 30 minutes, $0)

Shortcut: `powershell -ExecutionPolicy Bypass -File scripts\setup.ps1` walks you through steps 2 to 5.

Everything below runs in PowerShell from the project folder (`C:\CyberLab\Daily Agents`).

## 1. Tools

```powershell
winget install --id GoLang.Go -e
winget install --id GitHub.cli -e
```

Close and reopen PowerShell, then check `go version`.

## 2. Gemini API key (free, no card)

1. Go to https://aistudio.google.com/apikey and sign in with your Google account.
2. Click **Create API key** and copy it.
3. Do **not** turn on billing. Without billing you stay on the free tier and can never be charged;
   if you hit a free limit the agent just waits and tries again next run.

Free-tier notes: Google may use free-tier prompts to improve its products, so the email agent only
sends sender, subject and the short preview line, never full email bodies. Limits are per project
and reset at midnight Pacific; this app makes about 70 calls a day. You can see your usage at
https://aistudio.google.com/rate-limit

To switch to Claude later, set `LLM_PROVIDER=anthropic` and `ANTHROPIC_API_KEY` in `.env`.

## 3. Google OAuth client (free)

1. Open https://console.cloud.google.com and create a project named `daily-agents`.
2. **APIs & Services > Library**: enable **Gmail API**, **Google Calendar API** and **Google Tasks API**.
3. **Google Auth Platform > Branding / Audience**: choose **External**, fill in the app name and your email,
   and add **every** Gmail the agents will manage under **Test users** (up to 100).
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

Paste `GEMINI_API_KEY`, `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET`. Then sign in once:

```powershell
go run ./cmd/agents auth
```

A browser opens. Sign in with the Gmail account the agents should manage, and paste the printed
line into `.env`. Repeat the sign-in once per Gmail account; `scripts\setup.ps1` does this in a loop and keeps them all in `GOOGLE_ACCOUNTS`. All inboxes are triaged together in one AI call, and every to-do and approval goes to the Google Tasks of `PRIMARY_ACCOUNT`.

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
gh secret set GEMINI_API_KEY
gh secret set GOOGLE_CLIENT_ID
gh secret set GOOGLE_CLIENT_SECRET
gh secret set GOOGLE_ACCOUNTS     # paste the GOOGLE_ACCOUNTS value from .env
gh variable set PRIMARY_ACCOUNT --body "you@gmail.com"
gh variable set TIME_ZONE --body "America/New_York"
gh variable set DRY_RUN --body "true"
```

Then trigger a test run with `gh workflow run daily-agents` and watch it with `gh run watch`.
When you trust it, `gh variable set DRY_RUN --body "false"`.

Minutes: a private repo gets 2,000 free Actions minutes a month (3,000 with GitHub Pro from the
Student Pack). This job uses about 1,500. If you go over, make the repo public (secrets stay
secret) or change the cron to every hour.

## Approvals from your phone

Anything that cannot be undone (send email, delete, publish, spend, invite) is only ever *proposed*.
Each proposal shows up as a task due today in the **AI Approvals** list in Google Tasks, which you
see in the Google Tasks app, Gmail and Calendar on your phone.

- **Tick the task** to approve it.
- **Delete the task** to reject it.

The next run (within 30 minutes on GitHub Actions) picks up your choice. Your own to-dos from the
email and calendar agents go to the **AI Agents** list, also due on the day they matter.

On the PC you can still use `go run ./cmd/agents approvals`, `approve <id>` and `reject <id>`.