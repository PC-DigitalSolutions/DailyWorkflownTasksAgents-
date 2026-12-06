# Guided phase 0 setup. Run from the project folder:
#   powershell -ExecutionPolicy Bypass -File scripts\setup.ps1
# Keys you paste are written only to .env, which git ignores.

$ErrorActionPreference = "Stop"
Set-Location (Split-Path $PSScriptRoot -Parent)
$env:Path = "C:\Program Files\Go\bin;$env:Path"
$Host.UI.RawUI.WindowTitle = "Daily Agents - setup"

if (-not (Test-Path .env)) { Copy-Item .env.example .env }

function Set-EnvValue($name, $value) {
    $lines = Get-Content .env
    if ($lines -match "^$name=") {
        $lines = $lines -replace "^$name=.*", "$name=$value"
    } else {
        $lines += "$name=$value"
    }
    Set-Content .env $lines
}
function Get-EnvValue($name) {
    $m = Get-Content .env | Where-Object { $_ -match "^$name=(.+)$" }
    if ($m) { return ($m -split "=", 2)[1].Trim() }
    return ""
}
function Read-Secret($prompt) {
    $s = Read-Host $prompt -AsSecureString
    return [Runtime.InteropServices.Marshal]::PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR($s)).Trim()
}
function Step($n, $title) { Write-Host "`n===== STEP ${n}: $title =====" -ForegroundColor Cyan }

# ---------- 1. Claude API key ----------
Step 1 "Claude API key"
if (Get-EnvValue "ANTHROPIC_API_KEY") {
    Write-Host "Already set. Skipping." -ForegroundColor Green
} else {
    Write-Host "A browser tab will open on the Claude Console."
    Write-Host " 1. Sign in, then Billing: add `$5 of credit."
    Write-Host " 2. Settings > Limits: set a monthly spend limit (for example `$10)."
    Write-Host " 3. API Keys > Create Key, name it daily-agents, and copy it."
    Start-Process "https://console.anthropic.com/settings/keys"
    $k = Read-Secret "Paste the API key here (it stays hidden)"
    if ($k -notlike "sk-ant-*") { Write-Host "That does not look like a Claude key (sk-ant-...). Saved anyway; re-run to fix." -ForegroundColor Yellow }
    Set-EnvValue "ANTHROPIC_API_KEY" $k
    Write-Host "Saved to .env" -ForegroundColor Green
}

# ---------- 2. Google OAuth client ----------
Step 2 "Google OAuth client (free)"
if ((Get-EnvValue "GOOGLE_CLIENT_ID") -and (Get-EnvValue "GOOGLE_CLIENT_SECRET")) {
    Write-Host "Already set. Skipping." -ForegroundColor Green
} else {
    Write-Host " a. Create a project named daily-agents (tab 1)."
    Start-Process "https://console.cloud.google.com/projectcreate"
    Read-Host "Press Enter when the project is created and selected"

    Write-Host " b. Enable these three APIs (click Enable on each tab)."
    Start-Process "https://console.cloud.google.com/apis/library/gmail.googleapis.com"
    Start-Process "https://console.cloud.google.com/apis/library/calendar-json.googleapis.com"
    Start-Process "https://console.cloud.google.com/apis/library/tasks.googleapis.com"
    Read-Host "Press Enter when all three are enabled"

    Write-Host " c. Consent screen: Get started > app name 'Daily Agents', your email,"
    Write-Host "    audience External, then Audience > Test users > add the Gmail the agents will manage."
    Start-Process "https://console.cloud.google.com/auth/overview"
    Read-Host "Press Enter when done"

    Write-Host " d. Clients > Create client > Application type: Desktop app > name daily-agents > Create."
    Start-Process "https://console.cloud.google.com/auth/clients"
    $id = (Read-Host "Paste the Client ID").Trim()
    $secret = Read-Secret "Paste the Client secret (hidden)"
    Set-EnvValue "GOOGLE_CLIENT_ID" $id
    Set-EnvValue "GOOGLE_CLIENT_SECRET" $secret
    Write-Host "Saved to .env" -ForegroundColor Green
}

# ---------- 3. Google sign-in ----------
Step 3 "Sign in with the Gmail account the agents will manage"
if (Get-EnvValue "GOOGLE_REFRESH_TOKEN") {
    Write-Host "Already set. Skipping." -ForegroundColor Green
} else {
    Write-Host "Your browser will open. Pick the account, then click Continue on the"
    Write-Host "'Google hasn't verified this app' screen (it is your own app) and allow access."
    $script:tok = ""
    $ErrorActionPreference = "Continue"
    go run ./cmd/agents auth 2>&1 | ForEach-Object {
        $line = "$_"
        if ($line -match "^GOOGLE_REFRESH_TOKEN=(.+)$") {
            $script:tok = $Matches[1].Trim()
            Write-Host "GOOGLE_REFRESH_TOKEN=(hidden, saved to .env)"
        } else { Write-Host $line }
    }
    $ErrorActionPreference = "Stop"
    if (-not $script:tok) { throw "Sign-in did not return a token. Re-run this script to try again." }
    Set-EnvValue "GOOGLE_REFRESH_TOKEN" $script:tok
    Write-Host "Saved to .env" -ForegroundColor Green
}

# ---------- 4. Safe test run ----------
Step 4 "First test run (DRY_RUN: reads only, writes nothing)"
$ErrorActionPreference = "Continue"
go run ./cmd/agents run -force 2>&1 | ForEach-Object { Write-Host "$_" }
Write-Host "`nSetup finished. Nothing was changed in Gmail or Tasks because DRY_RUN=true." -ForegroundColor Green
