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

# ---------- 1. Gemini API key (free) ----------
Step 1 "Gemini API key (free, no card needed)"
if (Get-EnvValue "GEMINI_API_KEY") {
    Write-Host "Already set. Skipping." -ForegroundColor Green
} else {
    Write-Host "A browser tab will open on Google AI Studio."
    Write-Host " 1. Sign in with your Google account and accept the terms."
    Write-Host " 2. Click 'Create API key' and copy it."
    Write-Host " Do NOT turn on billing: without it you stay on the free tier and can never be charged."
    Start-Process "https://aistudio.google.com/apikey"
    $k = Read-Secret "Paste the API key here (it stays hidden)"
    Set-EnvValue "GEMINI_API_KEY" $k
    Set-EnvValue "LLM_PROVIDER" "gemini"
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

    Write-Host " c. Consent screen: Get started > app name 'Daily Agents', your email, audience External."
    Write-Host "    Then Audience > Test users > Add users, and add EVERY Gmail the agents will manage."
    $want = Get-EnvValue "ACCOUNTS_TO_CONNECT"
    if ($want) {
        Set-Clipboard ($want -replace "\s+", ", ")
        Write-Host "    Your list is copied to the clipboard, just paste it:" -ForegroundColor Yellow
        Write-Host "    $want"
    }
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

# ---------- 3. Google sign-in, once per Gmail ----------
Step 3 "Connect each Gmail account (one browser sign-in per account)"
function Get-Accounts { (Get-EnvValue "GOOGLE_ACCOUNTS") -split "\s+" | Where-Object { $_ -match "=" } }
while ($true) {
    $have = @(Get-Accounts | ForEach-Object { ($_ -split "=", 2)[0] })
    Write-Host "Connected so far ($($have.Count)): $($have -join ', ')" -ForegroundColor Green
    $want = (Get-EnvValue "ACCOUNTS_TO_CONNECT") -split "\s+" | Where-Object { $_ -and ($have -notcontains $_.ToLower()) }
    if ($want) { Write-Host "Still to connect: $($want -join ', ')" -ForegroundColor Yellow }
    $a = Read-Host "Press Enter to connect an account, or type 'done'"
    if ($a -eq "done") { break }

    Write-Host "Your browser will open. Pick the account, click Continue on the"
    Write-Host "'Google hasn't verified this app' screen (it is your own app), and allow access."
    Write-Host "Tip: if the wrong account is picked, use 'Use another account' in the browser."
    $script:acct = ""
    $ErrorActionPreference = "Continue"
    go run ./cmd/agents auth 2>&1 | ForEach-Object {
        $line = "$_"
        if ($line -match "^GOOGLE_ACCOUNT=(.+)$") {
            $script:acct = $Matches[1].Trim()
            Write-Host "Token received (hidden, saved to .env)"
        } else { Write-Host $line }
    }
    $ErrorActionPreference = "Stop"
    if (-not $script:acct) { Write-Host "Sign-in did not finish. Try again." -ForegroundColor Red; continue }
    $email = ($script:acct -split "=", 2)[0]
    $list = @(Get-Accounts | Where-Object { -not $_.StartsWith("$email=") }) + $script:acct
    Set-EnvValue "GOOGLE_ACCOUNTS" ($list -join " ")
    if (-not (Get-EnvValue "PRIMARY_ACCOUNT")) {
        Set-EnvValue "PRIMARY_ACCOUNT" $email
        Write-Host "$email will hold your AI Agents and AI Approvals task lists." -ForegroundColor Green
    }
}
# ---------- 4. Safe test run ----------
Step 4 "First test run (DRY_RUN: reads only, writes nothing)"
$ErrorActionPreference = "Continue"
go run ./cmd/agents run -force 2>&1 | ForEach-Object { Write-Host "$_" }
Write-Host "`nSetup finished. Nothing was changed in Gmail or Tasks because DRY_RUN=true." -ForegroundColor Green
