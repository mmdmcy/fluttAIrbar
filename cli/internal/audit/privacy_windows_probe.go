package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Fixed script, never interpolated with a device name. Never return free text
// from another device, even when the transport reports an error.
const windowsProbe = `
$ErrorActionPreference="Stop"
$names=@("Hermes Agent","ZCode","zcode-runtime-host","Kimi","DeepSeek Harness","Claude", "kimi-webbridge", "zed", "Cursor", "Code", "ChatGPT", "Ollama", "codex", "claude-code", "opencode", "dsh", "Gemini", "GeminiAppLauncher", "GeminiCrashpadHandler")
$all=@(Get-Process -ErrorAction Stop)
if(!$all.Count -or $PID -notin $all.Id){throw "Incomplete process snapshot"}
$apps=@($all|Where-Object ProcessName -in $names)
$tcp=$null
try {$tcp=@(Get-NetTCPConnection -ErrorAction Stop)} catch {}
$r=[ordered]@{}
$domains=@("deepseek.com","deepseeksvc.com","kimi.com","kimi.ai","z.ai","moonshot.ai","nousresearch.com","openai.com","chatgpt.com","openrouter.ai","posthog.com","sentry.io","anthropic.com", "claude.ai", "claude.com", "zed.dev", "cursor.com", "cursor.sh", "ollama.com","gemini.google.com","googleapis.com","gstatic.com")
$cache=$null
try {$cache=@(Get-DnsClientCache -ErrorAction Stop)} catch {}
foreach($name in $names){
  $group=@($apps|Where-Object ProcessName -eq $name)
  $v="unknown"
  if($group.Count){
    try {$version=$group[0].MainModule.FileVersionInfo.ProductVersion
      if($version -match "^[0-9]+([.][0-9]+){1,3}$"){$v=$version}
    } catch {}
  }
  $remote=-1
  $listen=-1
  if($null -ne $tcp){
    $sockets=$tcp|Where-Object {$_.OwningProcess -in $group.Id}
    $remote=@($sockets|Where-Object {$_.State -eq "Established" -and $_.RemoteAddress -notmatch "^(127[.]|::1$|::ffff:127[.])"}).Count
    $listen=@($sockets|Where-Object {$_.State -eq "Listen" -and $_.LocalAddress -notmatch "^(127[.]|::1$|::ffff:127[.])"}).Count
  }
  $hints=@()
  if($null -ne $tcp -and $null -ne $cache){
    $ips=@($sockets|Where-Object State -eq "Established"|Select-Object -ExpandProperty RemoteAddress)
    $hosts=@($cache|Where-Object {$_.Data -in $ips}|Select-Object -ExpandProperty Entry)
    foreach($d in $domains){
      if($hosts -contains $d -or ($hosts -like "*.$d")){$hints+=$d}
    }
  }
  $r[$name]=@($v,$group.Count,$remote,$listen,($hints -join ","))
}
foreach($k in @("DO_NOT_TRACK","DSH_TELEMETRY_DISABLED","DSH_TELEMETRY_MODE","KIMI_DISABLE_TELEMETRY","OTEL_SDK_DISABLED","CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "DISABLE_TELEMETRY", "DISABLE_ERROR_REPORTING")){
  $v=[Environment]::GetEnvironmentVariable($k,"User")
  $r[$k]=if(!$v){"unset"}elseif ($v -cin @("true","false","1","0","DISABLED","FEEDBACK_ONLY")){$v}else{"other"}
}
$r["sharedMetrics"]="unknown"
$r["sendMetrics"]="unknown"
$r["hermesProvider"]="unknown"
$r["zedMetrics"]="unknown"
$r["zedDiagnostics"]="unknown"
$f=Join-Path $env:LOCALAPPDATA "hermes\config.yaml"
if(Test-Path -LiteralPath $f -PathType Leaf){
  $file=Get-Item -LiteralPath $f
  if($file.Length -lt 524288 -and !($file.Attributes -band [IO.FileAttributes]::ReparsePoint)){
    $telemetry=$false
    $shared=$false
    $enabled=@()
    $send=@()
    $model=$false
    $modelCount=0
    $providers=@()
    foreach($line in (Get-Content -LiteralPath $f)){
      if($line -match "^\S"){$telemetry=$line -cmatch "^telemetry:\s*$";$model=$line -cmatch "^model:\s*$";if($model){$modelCount++};$shared=$false}
      if($model -and $line -cmatch "^  provider:\s*([a-z0-9_-]+)\s*$"){$providers+=$Matches[1]}
      if($line -match "^  \S"){$shared=$telemetry -and $line -cmatch "^  shared_metrics:\s*$"}
      if($shared -and $line -cmatch "^    enabled:\s*(true|false)\s*$"){$enabled+=$Matches[1]}
      if($shared -and $line -cmatch "^    send:\s*(true|false)\s*$"){$send+=$Matches[1]}
    }
    if($modelCount -eq 1 -and $providers.Count -eq 1 -and $providers[0] -cin @("openai","anthropic","openrouter","nous","ollama")){$r["hermesProvider"]=$providers[0]}
    if($enabled.Count -eq 1){$r["sharedMetrics"]=$enabled[0]}
    if($send.Count -eq 1){$r["sendMetrics"]=$send[0]}
  }
}
$f=Join-Path $env:APPDATA "Zed\settings.json"
if(Test-Path -LiteralPath $f -PathType Leaf){
  $file=Get-Item -LiteralPath $f
  if($file.Length -lt 524288 -and !($file.Attributes -band [IO.FileAttributes]::ReparsePoint)){
    try {
      $content=Get-Content -LiteralPath $f -Raw
      $z=$content|ConvertFrom-Json -ErrorAction Stop
      if(([regex]::Matches($content,'"telemetry"\s*:')).Count -eq 1){
        foreach($key in @("metrics","diagnostics")){
          if(([regex]::Matches($content,('"'+$key+'"\s*:'))).Count -eq 1 -and $z.telemetry.$key -is [bool]){$r["zed"+$key.Substring(0,1).ToUpper()+$key.Substring(1)]=$z.telemetry.$key.ToString().ToLower()}
        }
      }
    } catch {}
  }
}
function Read-DshLogFlag([string]$text){
  # Only the single canonical entry produced by the Desktop settings form.
  if(([regex]::Matches($text,'session-log-deepseek')).Count -ne 2){return "unknown"}
  $pattern='(?m)^- id: session-log-deepseek\r?\n  name: "@deepseek-ai/dsh-session-log-deepseek"\r?\n  config:\r?\n    enabled: (true|false)(?:\r?\n)*(?=^- id: |\z)'
  if($text -cmatch $pattern){return $Matches[1]}
  return "unknown"
}
function Read-GeminiDiagnosticFlag([string]$text){
  if(([regex]::Matches($text,'"diagnosticConsent"\s*:')).Count -ne 1){return "unknown"}
  try {
    $j=$text|ConvertFrom-Json -ErrorAction Stop
    if($j -is [pscustomobject] -and $j.diagnosticConsent -is [bool]){return $j.diagnosticConsent.ToString().ToLowerInvariant()}
  } catch {}
  return "unknown"
}
function Test-PlainItem($item){
  return $null -ne $item -and !($item.Attributes -band [IO.FileAttributes]::ReparsePoint)
}
$r["dshProfileSessionLog"]="unknown"
$r["geminiDiagnostics"]="unknown"
try {
  $root=Get-Item -LiteralPath (Join-Path $env:USERPROFILE ".dsh") -Force
  if((Test-PlainItem $root) -and !(Test-Path -LiteralPath (Join-Path $root.FullName "cordis.patch.yml"))){
    $profiles=Get-Item -LiteralPath (Join-Path $root.FullName "profiles") -Force
    if(Test-PlainItem $profiles){
      $dirs=@(Get-ChildItem -LiteralPath $profiles.FullName -Directory -Force)
      if($dirs.Count -eq 1 -and (Test-PlainItem $dirs[0])){
        $f=Get-Item -LiteralPath (Join-Path $dirs[0].FullName "cordis.patch.yml") -Force
        if((Test-PlainItem $f) -and !$f.PSIsContainer -and $f.Length -lt 524288){
          $r["dshProfileSessionLog"]=Read-DshLogFlag (Get-Content -Raw -LiteralPath $f.FullName)
        }
      }
    }
  }
} catch {}
try {
  $dir=Get-Item -LiteralPath (Join-Path $env:APPDATA "Gemini") -Force
  if(Test-PlainItem $dir){
    $f=Get-Item -LiteralPath (Join-Path $dir.FullName "settings.json") -Force
    if((Test-PlainItem $f) -and !$f.PSIsContainer -and $f.Length -lt 524288){
      $r["geminiDiagnostics"]=Read-GeminiDiagnosticFlag (Get-Content -Raw -LiteralPath $f.FullName)
    }
  }
} catch {}
$r|ConvertTo-Json -Compress
`

var knownWindowsDomains = map[string]bool{
	"deepseek.com":      true,
	"deepseeksvc.com":   true,
	"kimi.com":          true,
	"kimi.ai":           true,
	"z.ai":              true,
	"moonshot.ai":       true,
	"nousresearch.com":  true,
	"openai.com":        true,
	"chatgpt.com":       true,
	"openrouter.ai":     true,
	"posthog.com":       true,
	"sentry.io":         true,
	"anthropic.com":     true,
	"claude.ai":         true,
	"claude.com":        true,
	"zed.dev":           true,
	"cursor.com":        true,
	"cursor.sh":         true,
	"ollama.com":        true,
	"gemini.google.com": true,
	"googleapis.com":    true,
	"gstatic.com":       true,
}

var windowsAppNames = []string{
	"Hermes Agent",
	"Kimi",
	"ZCode",
	"zcode-runtime-host",
	"DeepSeek Harness",
	"Claude",
	"kimi-webbridge",
	"zed",
	"Cursor",
	"Code",
	"ChatGPT",
	"Ollama",
	"codex",
	"claude-code",
	"opencode",
	"dsh",
	"Gemini",
	"GeminiAppLauncher",
	"GeminiCrashpadHandler",
}

var windowsFlagKeys = []string{
	"DO_NOT_TRACK",
	"DSH_TELEMETRY_DISABLED",
	"DSH_TELEMETRY_MODE",
	"KIMI_DISABLE_TELEMETRY",
	"OTEL_SDK_DISABLED",
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC",
	"DISABLE_TELEMETRY",
	"DISABLE_ERROR_REPORTING",
	"sharedMetrics",
	"sendMetrics",
}

var allowedWindowsFlagValues = map[string]bool{
	"unknown":       true,
	"true":          true,
	"false":         true,
	"1":             true,
	"0":             true,
	"DISABLED":      true,
	"FEEDBACK_ONLY": true,
	"unset":         true,
	"other":         true,
}

var allowedHermesProviders = map[string]bool{
	"unknown":    true,
	"openai":     true,
	"anthropic":  true,
	"openrouter": true,
	"nous":       true,
	"ollama":     true,
}

var allowedTriState = map[string]bool{
	"unknown": true,
	"true":    true,
	"false":   true,
}

var fileVersionRe = regexp.MustCompile(`^(unknown|[0-9]{1,6}(\.[0-9]{1,6}){1,3})$`)

func parseStrictInt(v any) (int, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(num.String(), 10, 64)
	if err != nil {
		return 0, false
	}
	return int(n), true
}

func parseWindowsPrivacy(raw string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var data map[string]any
	if err := dec.Decode(&data); err != nil || data == nil {
		return nil, errors.New("invalid windows privacy output")
	}
	apps := make(map[string]any, len(windowsAppNames))
	for _, name := range windowsAppNames {
		row, ok := data[name].([]any)
		if !ok || len(row) != 5 {
			return nil, errors.New("invalid windows privacy row")
		}
		version, ok := row[0].(string)
		if !ok || !fileVersionRe.MatchString(version) {
			return nil, errors.New("invalid windows privacy version")
		}
		procs, ok := parseStrictInt(row[1])
		if !ok || procs < 0 || procs >= 1000000 {
			return nil, errors.New("invalid windows privacy process count")
		}
		remote, ok := parseStrictInt(row[2])
		if !ok || remote < -1 || remote >= 1000000 {
			return nil, errors.New("invalid windows privacy tcp count")
		}
		listen, ok := parseStrictInt(row[3])
		if !ok || listen < -1 || listen >= 1000000 {
			return nil, errors.New("invalid windows privacy listener count")
		}
		hintStr, ok := row[4].(string)
		if !ok {
			return nil, errors.New("invalid windows privacy hints")
		}
		seen := make(map[string]bool)
		hints := make([]string, 0)
		for _, d := range strings.Split(hintStr, ",") {
			if d == "" {
				continue
			}
			if !knownWindowsDomains[d] {
				return nil, errors.New("unrecognized domain hint")
			}
			if !seen[d] {
				seen[d] = true
				hints = append(hints, d)
			}
		}
		var tcpVal, listenVal any
		if remote != -1 {
			tcpVal = remote
		}
		if listen != -1 {
			listenVal = listen
		}
		apps[name] = map[string]any{
			"fileVersion":          version,
			"processes":            procs,
			"nonLoopbackTcp":       tcpVal,
			"nonLoopbackListeners": listenVal,
			"dnsHints":             hints,
		}
	}

	flags := make(map[string]string, len(windowsFlagKeys)+5)
	for _, key := range windowsFlagKeys {
		val, ok := data[key].(string)
		if !ok || !allowedWindowsFlagValues[val] {
			return nil, errors.New("invalid windows privacy flag")
		}
		flags[key] = val
	}
	for _, key := range []string{
		"hermesProvider",
		"zedMetrics",
		"zedDiagnostics",
		"geminiDiagnostics",
		"dshProfileSessionLog",
	} {
		rawVal, exists := data[key]
		val := "unknown"
		if exists && rawVal != nil {
			s, ok := rawVal.(string)
			if !ok {
				return nil, errors.New("invalid windows privacy setting")
			}
			val = s
		}
		allow := allowedTriState
		if key == "hermesProvider" {
			allow = allowedHermesProviders
		}
		if !allow[val] {
			return nil, errors.New("invalid windows privacy setting")
		}
		flags[key] = val
	}

	return map[string]any{
		"scope":    "One Windows snapshot of named processes only. TCP counts can miss other children, short connections and UDP. Zero cannot establish inactivity. DNS matches are hints. Environment flags cover persisted user values only. Selected profile settings cannot verify account consent or runtime routing.",
		"apps":     apps,
		"settings": flags,
	}, nil
}

func windowsPrivacy(device string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if device == "" {
		cmd = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", windowsProbe)
	} else {
		cmd = exec.CommandContext(ctx, "lmice", "windows", "run", "-d", device, "--", windowsProbe)
	}
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	if err := cmd.Run(); err != nil {
		return nil, errors.New("windows privacy probe failed")
	}
	return parseWindowsPrivacy(outBuf.String())
}
