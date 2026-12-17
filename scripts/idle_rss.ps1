param(
  [Parameter(Mandatory = $true)][string]$Binary,
  [Parameter(Mandatory = $true)][string]$WorkDir
)

# Starts yarkar in server mode with a temporary home and dummy provider
# settings, waits for the token URL on stdout, reports idle WorkingSet64, then
# stops the process. Used by scripts/bench.sh on Windows.

$env:YARKAR_API_KEY = "bench-key"
$env:YARKAR_MODEL = "bench-model"
$env:YARKAR_BASE_URL = "http://127.0.0.1:1"
$env:HOME = $WorkDir
$env:USERPROFILE = $WorkDir

$out = Join-Path $WorkDir "server-out.txt"
$err = Join-Path $WorkDir "server-err.txt"

$p = Start-Process -FilePath $Binary -ArgumentList @("--no-open", "--project", $WorkDir) `
  -RedirectStandardOutput $out -RedirectStandardError $err -PassThru -WindowStyle Hidden

$ready = $false
for ($i = 0; $i -lt 100; $i++) {
  if (Test-Path $out) {
    $text = Get-Content -Raw -ErrorAction SilentlyContinue $out
    if ($text -match "token=") { $ready = $true; break }
  }
  Start-Sleep -Milliseconds 100
}

if (-not $ready) {
  if (-not $p.HasExited) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue }
  Write-Output "idle_rss: unavailable (server did not start)"
  exit 0
}

Start-Sleep -Milliseconds 300
$p.Refresh()
$rss = $p.WorkingSet64

if (-not $p.HasExited) {
  Stop-Process -Id $p.Id -ErrorAction SilentlyContinue
  $p.WaitForExit(5000) | Out-Null
}

if ($p.HasExited) {
  Write-Output "idle_rss_source: windows WorkingSet64"
  Write-Output ("idle_rss_kb: {0}" -f [math]::Round($rss / 1KB))
  Write-Output ("idle_rss_mb: {0}" -f [math]::Round($rss / 1MB, 2))
} else {
  Write-Output "idle_rss: unavailable (server did not stop)"
}
