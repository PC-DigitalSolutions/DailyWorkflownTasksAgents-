<p align="center"><img src="assets/daily-agents-logo-512.png" alt="PCDS Daily Agents logo" width="160"></p>

# Daily Workflow Agents

Three AI agents for busy people (recent graduates, solo founders) that run for free on GitHub
Actions every 30 minutes, using Gemini's free tier (or Claude) for the thinking and Google APIs for the doing.

| Agent | What it does | Writes without asking | Always needs your approval |
|---|---|---|---|
| **Email** | Scores new mail 1-5 for urgency, labels it, turns "you need to do X" into Google Tasks | Gmail labels, Tasks | Sending, archiving, deleting |
| **Calendar** | Daily agenda, prep tasks before meetings, follow-ups after, deadline reminders | Tasks | Creating events or inviting people |
| **Social** | Daily LinkedIn, Facebook and Instagram drafts from `content/ideas.md` | Draft files | Publishing, ad spend |

Safety: `DRY_RUN=true` is the default; agent prompts treat email and calendar text as untrusted;
irreversible actions go through `internal/guard` and only run after `agents approve <id>`.

Cost: $0. GitHub Actions free tier + Gemini API free tier (Claude optional).

## Quick start

See [docs/SETUP.md](docs/SETUP.md). Short version:

```powershell
Copy-Item .env.example .env   # fill in keys
go run ./cmd/agents auth      # one-time Google sign-in
go run ./cmd/agents run -force
```

## Layout

```
cmd/agents/          CLI: run, auth, approvals, approve, reject
internal/agents/     email, calendar, social agents
internal/guard/      human-approval queue for irreversible actions
internal/llm/        Gemini / Claude client with per-run token budget
internal/gws/        Google OAuth + Tasks helper
internal/config/     .env / environment settings
internal/state/      last-run times and de-duplication
content/             your post ideas and brand voice
.github/workflows/   the 30-minute schedule
```

## Roadmap

- Phase 0 (this): scaffolding, email triage, calendar tasks, social drafts, guardrails
- Phase 1: approve from your phone (done: AI Approvals list in Google Tasks), reply drafts in Gmail
- Phase 2: LinkedIn, Facebook Page and Instagram publishing after approval
- Phase 3: weekly summary, ad ideas with spend approval
