import 'dart:convert';
import 'dart:io';

// A fixed script, never interpolated with a device name. Never return free
// text from another device, even when the transport reports an error.
const windowsProbe = r'''
$ErrorActionPreference="Stop"
$names=@("Hermes Agent","Kimi","DeepSeek Harness","Claude", "kimi-webbridge", "zed", "Cursor", "Code", "ChatGPT", "Ollama", "codex", "claude-code", "opencode", "dsh", "Gemini", "GeminiAppLauncher", "GeminiCrashpadHandler")
$apps=Get-Process -Name $names -ErrorAction SilentlyContinue
$tcp=$null
try {$tcp=@(Get-NetTCPConnection -ErrorAction Stop)} catch {}
$r=[ordered]@{}
$domains=@("deepseek.com","deepseeksvc.com","kimi.com","kimi.ai","moonshot.ai","nousresearch.com","openai.com","chatgpt.com","openrouter.ai","posthog.com","sentry.io","anthropic.com", "claude.ai", "claude.com", "zed.dev", "cursor.com", "cursor.sh", "ollama.com","gemini.google.com","googleapis.com","gstatic.com")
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
$r|ConvertTo-Json -Compress
''';

Map<String, Object> parseWindowsPrivacy(String raw) {
  final data = jsonDecode(raw) as Map;
  final apps = <String, Object>{};
  const knownDomains = {
    'deepseek.com',
    'deepseeksvc.com',
    'kimi.com',
    'kimi.ai',
    'moonshot.ai',
    'nousresearch.com',
    'openai.com',
    'chatgpt.com',
    'openrouter.ai',
    'posthog.com',
    'sentry.io',
    'anthropic.com',
    'claude.ai',
    'claude.com',
    'zed.dev',
    'cursor.com',
    'cursor.sh',
    'ollama.com',
    'gemini.google.com',
    'googleapis.com',
    'gstatic.com',
  };
  for (final name in [
    'Hermes Agent',
    'Kimi',
    'DeepSeek Harness',
    'Claude',
    'kimi-webbridge',
    'zed',
    'Cursor',
    'Code',
    'ChatGPT',
    'Ollama',
    'codex',
    'claude-code',
    'opencode',
    'dsh',
    'Gemini',
    'GeminiAppLauncher',
    'GeminiCrashpadHandler',
  ]) {
    final row = data[name] as List;
    if (row.length != 5 ||
        row.first is! String ||
        !RegExp(
          r'^(unknown|[0-9]{1,6}(\.[0-9]{1,6}){1,3})$',
        ).hasMatch(row.first) ||
        !row.skip(1).take(3).every((v) => v is int && v >= -1 && v < 1000000) ||
        row[1] < 0) {
      throw const FormatException();
    }
    final hints = (row[4] as String)
        .split(',')
        .where((d) => d.isNotEmpty)
        .toSet();
    if (!knownDomains.containsAll(hints)) throw const FormatException();
    apps[name] = {
      'fileVersion': row[0],
      'processes': row[1],
      'nonLoopbackTcp': row[2] == -1 ? null : row[2],
      'nonLoopbackListeners': row[3] == -1 ? null : row[3],
      'dnsHints': hints.toList(),
    };
  }
  final flags = <String, String>{};
  for (final key in [
    'DO_NOT_TRACK',
    'DSH_TELEMETRY_DISABLED',
    'DSH_TELEMETRY_MODE',
    'KIMI_DISABLE_TELEMETRY',
    'OTEL_SDK_DISABLED',
    'CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC',
    'DISABLE_TELEMETRY',
    'DISABLE_ERROR_REPORTING',
    'sharedMetrics',
    'sendMetrics',
  ]) {
    final value = data[key];
    if (!const {
      'unknown',
      'true',
      'false',
      '1',
      '0',
      'DISABLED',
      'FEEDBACK_ONLY',
      'unset',
      'other',
    }.contains(value)) {
      throw const FormatException();
    }
    flags[key] = value as String;
  }
  for (final key in ['hermesProvider', 'zedMetrics', 'zedDiagnostics']) {
    final value = data[key] ?? 'unknown';
    final allowed = key == 'hermesProvider'
        ? const {
            'unknown',
            'openai',
            'anthropic',
            'openrouter',
            'nous',
            'ollama',
          }
        : const {'unknown', 'true', 'false'};
    if (!allowed.contains(value)) throw const FormatException();
    flags[key] = value as String;
  }
  return {
    'scope':
        'Windows desktop processes, user environment and default Hermes and Zed config. Child backends excluded. DNS cache matches are hints only.',
    'apps': apps,
    'settings': flags,
  };
}

Future<Map<String, Object>> windowsPrivacy(String? device) async {
  final r =
      await (device == null
              ? Process.run('powershell.exe', [
                  '-NoProfile',
                  '-NonInteractive',
                  '-Command',
                  windowsProbe,
                ])
              : Process.run('lmice', [
                  'windows',
                  'run',
                  '-d',
                  device,
                  '--',
                  windowsProbe,
                ]))
          .timeout(const Duration(seconds: 35));
  if (r.exitCode != 0) throw const FormatException();
  return parseWindowsPrivacy(r.stdout as String);
}
