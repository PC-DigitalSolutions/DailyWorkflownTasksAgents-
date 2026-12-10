# Learn Go from this project's own code, one small lesson at a time.
#   powershell -ExecutionPolicy Bypass -File scripts\learn.ps1          # all lessons
#   powershell -ExecutionPolicy Bypass -File scripts\learn.ps1 -Start 5 # jump to lesson 5
#   powershell -ExecutionPolicy Bypass -File scripts\learn.ps1 -Latest  # what changed in the last commit
param([int]$Start = 1, [switch]$Latest)

Set-Location (Split-Path $PSScriptRoot -Parent)
$env:Path = "C:\Program Files\Go\bin;$env:Path"
$Host.UI.RawUI.WindowTitle = "Daily Agents - learn Go"

# Print a Go block from a file: from the line matching $from to the matching closing brace.
function Show-Block($file, $from) {
    $lines = Get-Content $file
    $i = 0
    while ($i -lt $lines.Count -and $lines[$i] -notmatch $from) { $i++ }
    if ($i -ge $lines.Count) { Write-Host "  (could not find '$from' in $file)" -ForegroundColor Red; return }
    $depth = 0; $opened = $false
    Write-Host "`n  -- $file --" -ForegroundColor DarkGray
    for ($j = $i; $j -lt $lines.Count; $j++) {
        $l = $lines[$j]
        $color = "White"
        if ($l -match '^\s*//') { $color = "DarkGreen" }
        elseif ($l -match '^\s*(func|type|package|import|const|var)\b') { $color = "Yellow" }
        Write-Host ("  {0,4} | {1}" -f ($j + 1), $l) -ForegroundColor $color
        $depth += ([regex]::Matches($l, '[{(]')).Count - ([regex]::Matches($l, '[})]')).Count
        if ($l -match '[{(]') { $opened = $true }
        if ($opened -and $depth -le 0) { break }
        if (-not $opened -and $j -gt $i + 3) { break }
    }
}

function Lesson($n, $title, $file, $from, [string[]]$explain) {
    if ($n -lt $Start) { return }
    Clear-Host
    Write-Host "LESSON $n  $title" -ForegroundColor Cyan
    Write-Host ("=" * 70) -ForegroundColor Cyan
    Show-Block $file $from
    Write-Host "`n  What it means:" -ForegroundColor Magenta
    foreach ($e in $explain) { Write-Host "   * $e" }
    $a = Read-Host "`n  Enter = next lesson, q = quit"
    if ($a -eq "q") { exit }
}

if ($Latest) {
    Clear-Host
    Write-Host "LATEST CHANGE" -ForegroundColor Cyan
    git log -1 --format="%s%n%n%b" | Where-Object { $_ -notmatch "Co-Authored-By" } | Write-Host
    git --no-pager show --stat --format="" HEAD
    git --no-pager show --format="" --color=always HEAD -- "*.go"
    return
}

Lesson 1 "Packages and imports" "internal\llm\llm.go" '^package llm' @(
    "Every Go file starts with 'package NAME'. Files in the same folder share one package.",
    "'import' pulls in other packages. Here they are all from Go's standard library: no downloads needed.",
    "net/http makes web requests, encoding/json reads and writes JSON, context lets you cancel work.",
    "Our own packages are imported by path, e.g. 'dailyagents/internal/llm' (see cmd\agents\main.go).")

Lesson 2 "Types and structs" "internal\llm\llm.go" '^type Client struct' @(
    "A struct groups related values, like a class without inheritance.",
    "Lowercase names (provider, key) are private to this package; Uppercase names are exported.",
    "sync.Mutex is a lock: it stops two goroutines from changing 'used' at the same time.")

Lesson 3 "Constants and a custom string type" "internal\llm\llm.go" '^type Provider string' @(
    "'type Provider string' makes a new type that is really a string, so the compiler stops you mixing it up with any string.",
    "const ( ... ) declares fixed values. Gemini and Anthropic are the two allowed providers.")

Lesson 4 "Constructor function" "internal\llm\llm.go" '^func New\(' @(
    "Go has no 'new Class()'. By convention a function called New builds and returns the value.",
    "The * in *Client means it returns a pointer: callers share one Client instead of copies.",
    "&Client{...} creates the struct and takes its address in one step.")

Lesson 5 "Methods, errors and the budget check" "internal\llm\llm.go" '^func \(c \*Client\) Text\(' @(
    "(c *Client) before the name makes this a METHOD on Client. You call it as client.Text(...).",
    "Go functions can return several values: here (string, error).",
    "Go has no exceptions. You check 'if err != nil { return ..., err }' after each call that can fail.",
    "The for loop retries up to 3 times when Google says 'rate limited' (free tier per-minute cap).",
    "select { case <-time.After(...): case <-ctx.Done(): } waits for whichever happens first: the timer or a cancel.")

Lesson 6 "Talking to Gemini over HTTP" "internal\llm\llm.go" '^func \(c \*Client\) gemini\(' @(
    "map[string]any{...} is a quick JSON object. json.Marshal turns it into bytes to send.",
    "http.NewRequestWithContext builds a POST request; the API key goes in a header, never in the URL.",
    "The anonymous struct 'var r struct { ... }' describes only the JSON fields we care about.",
    'Tags like `json:"candidates"` tell Go which JSON key fills which field.')

Lesson 7 "Pulling JSON out of a reply" "internal\llm\llm.go" '^func extractJSON' @(
    'Models sometimes wrap JSON in ``` fences. This finds the first { or [ and the last } or ] and keeps what is between.',
    "Strings are sliced with s[start:end+1], like Python.")

Lesson 8 "The safety gate: approvals" "internal\guard\guard.go" '^func \(q \*Queue\) Execute\(' @(
    "This is the guardrail. An action runs only if its Status is Approved by you.",
    "a := &q.items[i] takes a pointer into the slice so changes stick.",
    "If no 'executor' is registered for that kind yet, nothing happens: it just waits.")

Lesson 9 "Testing the gate" "internal\guard\guard_test.go" '^func TestPendingActionsNeverExecute' @(
    "Files ending in _test.go hold tests. Run them with: go test ./...",
    "t.Fatal stops the test and marks it failed.",
    "This test proves a pending or rejected email can never be sent.")

Lesson 10 "Reading settings" "internal\config\config.go" '^func Load\(' @(
    "Settings come from environment variables; loadDotEnv fills them from your .env file first.",
    "Closures: 'model := func(k string) string { ... }' is a small function stored in a variable.",
    "DRY_RUN defaults to true, so a fresh setup can never change your Gmail by accident.")

Lesson 11 "The email agent" "internal\agents\email\email.go" '^func Run\(' @(
    "Lists unread inbox mail that is not labeled AI-Triaged yet. No new mail = no AI call = no cost.",
    "All emails go to Gemini in ONE request (cheaper and fewer rate-limit hits).",
    "for _, r := range out.Results loops over a slice; _ ignores the index.",
    "It only ADDS labels and creates Tasks. It never sends, archives or deletes.")

Lesson 12 "main: wiring it together" "cmd\agents\main.go" '^func main\(' @(
    "Program starts at func main() in package main.",
    "os.Args holds the command-line words; switch picks the subcommand (run, auth, approve...).",
    "signal.NotifyContext makes Ctrl+C cancel everything cleanly.")

Lesson 13 "Approve from your phone" "internal\approvals\approvals.go" '^func Sync\(' @(
    "Each action waiting for you becomes a Google Task due today, in the 'AI Approvals' list.",
    "Tick it on your phone = approve. Delete it = reject. The next run reads your choice.",
    "switch { case done: ... case gone: ... } is Go's tidy if/else-if chain.",
    "Named return values: Status returns (done, gone bool, err error), so each result has a name.",
    "errors.As(err, &gerr) checks if an error is a specific type (here: Google said 404 Not Found).")

Lesson 14 "Many Gmail accounts, one AI call" "internal\agents\email\email.go" '^func Run\(' @(
    "for _, a := range d.Accounts loops over every connected Gmail.",
    "If one account fails, 'continue' skips it so the other inboxes still get triaged.",
    "append(mails, got...) adds all items of one slice to another (the ... spreads them).",
    "All inboxes go into ONE Gemini request: fewer calls keeps you inside the free daily limit.",
    "Each email gets a key 'account/messageID' so results land back in the right inbox.")

Lesson 15 "Reading the account list" "internal\config\config.go" '^func parseAccounts' @(
    "strings.Fields splits on any spaces or new lines.",
    "strings.Cut(f, ""="") splits at the FIRST '=' and returns (before, after, found).",
    "Tokens may contain '=' themselves, which is why Cut (first match only) is the right tool.",
    "config_test.go checks this with a messy example. Run: go test ./internal/config")

Lesson 16 "Batching: 10 emails per AI call" "internal\agents\email\email.go" '^func triageAll\(' @(
    "for start := 0; start < len(mails); start += n is Go's classic counting loop, jumping 10 at a time.",
    "mails[start:min(start+n, len(mails))] slices out one batch; min stops it running past the end.",
    "Short ids (e0, e1...) keep the AI's answer small so it is not cut off.",
    "fmt.Sscanf(r.ID, ""e%d"", &i) reads the number back out of 'e3'. &i passes i's address so Sscanf can fill it in.")

Lesson 17 "Mark as read, star and categorize" "internal\agents\email\email.go" '^func changes\(' @(
    "This builds ONE request that does everything to an email at once: fewer calls to Gmail.",
    "add := func(name string) { ... } is a closure: a mini function that can see 'req' and 'labels' around it.",
    "Removing the built-in UNREAD label is how Gmail marks a message as read.",
    "switch { case ... } with no value checks each case top to bottom, like if / else if.",
    "email_test.go tests this function without touching your real Gmail. Run: go test ./internal/agents/email")

Clear-Host
Write-Host "Done! Try it yourself:" -ForegroundColor Green
Write-Host "  go vet ./...        # find common mistakes"
Write-Host "  go test ./...       # run the tests"
Write-Host "  go build ./...      # compile everything"
Write-Host "  scripts\learn.ps1 -Latest   # see the newest change with colors"
