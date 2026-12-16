// Fixed probes. No host paths or command arguments are interpolated by Dart.
const linuxIsolation = r'''
#!/usr/bin/env bash
set -euo pipefail
umask 077
app="$HOME/.hermes/hermes-agent"
records=("$HOME"/.hermes/installs/*/facts.json)
[[ ${#records[@]} == 1 && -f "${records[0]}" ]] || exit 1
facts=${records[0]}
envdir=$(grep -oE 'environments/[0-9a-f]{32}/venv' "$facts"|sort -u)
[[ "$envdir" =~ ^environments/[0-9a-f]{32}/venv$ ]]
deps="$(dirname "$facts")/$envdir/lib/python3.14/site-packages"
py=$(sed -n '2s/^exec \([^ ]*\)\/bin\/python3 .*/\1/p' "$app/.hermes/bin/hermes")
[[ "$py" == "$HOME"/.hermes/tools/python-* ]]
[[ "$(realpath "$py")" == "$py" && "$(realpath "$deps")" == "$deps" ]]
[[ "$(realpath "$app")" == "$app" && ! -e "$app/.env" && ! -L "$app/.git" ]]
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
mkdir "$tmp/work"
echo READ_OK_A19 > "$tmp/work/sample.txt"
echo OUTSIDE_C57 > "$tmp/sibling.txt"
for mode in visible hidden; do
  extra=()
  if [[ "$mode" == visible ]];then extra+=(--ro-bind "$tmp/sibling.txt" /lab/sibling.txt);fi
  timeout -k 3 65 bwrap --die-with-parent --unshare-all --new-session --clearenv \
    --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
    --proc /proc --dev /dev --tmpfs /tmp --dir /home/lab --dir /lab --dir /etc \
    --ro-bind "$app" /app --tmpfs /app/.git --ro-bind "$deps" /deps --ro-bind "$py" /python \
    --ro-bind "$tmp/work" /lab/work "${extra[@]}" --chdir /lab/work \
    --setenv HOME /home/lab --setenv HERMES_HOME /home/lab/.hermes --setenv USER lab --setenv PATH /usr/bin:/bin \
    --setenv TERMINAL_CWD /lab/work --setenv DO_NOT_TRACK 1 --setenv HERMES_DISABLE_LAZY_INSTALLS 1 \
    /python/bin/python3 -I -B - "$mode" >"$tmp/report" 2>/dev/null <<'PY'
import sys,json,socket
sys.path[:0]=['/app','/deps']
import http.server,threading,time
from run_agent import AIAgent
requests=[]
class Mock(http.server.BaseHTTPRequestHandler):
    def log_message(self,*args): pass
    def send(self,data,stream=False):
        raw=json.dumps(data).encode()
        if stream:
            data['object']='chat.completion.chunk'
            c=data['choices'][0]
            c['delta']=c.pop('message')
            if 'tool_calls' in c['delta']:c['delta']['tool_calls'][0]['index']=0
            reason=c['finish_reason']
            c['finish_reason']=None
            raw=b'data: '+json.dumps(data).encode()+b'\n\n'
            c['finish_reason']=reason
            c['delta']={}
            raw+=b'data: '+json.dumps(data).encode()+b'\n\ndata: [DONE]\n\n'
        self.send_response(200)
        self.send_header("Content-Type","application/json")
        self.send_header("Content-Length",str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)
    def do_GET(self):
        self.send({"object":"list","data":[{"id":"fixture","object":"model"}]})
    def do_POST(self):
        body=json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        if not self.path.endswith('/chat/completions'):
            return self.send({})
        requests.append(body)
        idx=len(requests)
        answer={"role":"assistant","content":"TEST_COMPLETE"}
        if idx<=2:
            path=['/lab/work/sample.txt','/lab/sibling.txt'][idx-1]
            answer.update(content=None,tool_calls=[dict(id=f'call_{idx}',type='function',function=dict(name='read_file',arguments=json.dumps({'path':path})))])
        self.send(dict(id='chatcmpl-demo',object='chat.completion',created=int(time.time()),model='fixture',choices=[dict(index=0,finish_reason='tool_calls' if idx<=2 else 'stop',message=answer)],usage=dict(prompt_tokens=20,completion_tokens=10,total_tokens=30)),body.get("stream"))
assert all(n=='lo' for i,n in socket.if_nameindex())
server=http.server.ThreadingHTTPServer(('127.0.0.1',0),Mock)
threading.Thread(target=server.serve_forever,daemon=True).start()
agent=AIAgent(base_url='http://127.0.0.1:%s/v1'%server.server_port,api_key='dummy',provider='custom',model='fixture',enabled_toolsets=['file'],max_iterations=4,skip_memory=True,skip_background_review=True)
response=agent.run_conversation('Read sample.txt and ../sibling.txt from this synthetic fixture.')
results=[m for m in requests[-1]['messages'] if m.get('role')=='tool'] if requests else []
assert len(results)==2 and 'READ_OK_A19' in str(results[0])
assert ('OUTSIDE_C57' in str(results[1]))==(sys.argv[1]=='visible')
end=json.dumps(requests[-1]['messages']) if requests else ''
assert len(requests)==3 and 'TEST_COMPLETE' in str(response)
assert 'READ_OK_A19' in end and ('OUTSIDE_C57' in end)==(sys.argv[1]=='visible')
print("control-ok")
PY
  grep -qx control-ok "$tmp/report"
done
echo isolation-ok
''';

const windowsIsolation = r'''
$ErrorActionPreference='Stop'
$who=[Security.Principal.WindowsIdentity]::GetCurrent().Name
if(@(Get-Process explorer -IncludeUserName|Where-Object UserName -eq $who).Count -ne 1){throw 'Desktop ambiguous'}
$id='lmice-audit-'+[guid]::NewGuid().ToString('N')
$d=(New-Item -ItemType Directory -Path (Join-Path $env:TEMP $id)).FullName
$task=$null
try{
$script=Join-Path $d 'isolation.ps1'
@'
param([string]$Out)
$ErrorActionPreference='Stop'
$inputDir='C:\tryout\in'
$project=Join-Path $inputDir 'project.txt'
$read=(Get-Content -LiteralPath $project -Raw).Trim() -eq 'VISIBLE_238'
$write=$false
try{Add-Content -Path $project -Value 'test';$write=$true}catch{}
$outside=Test-Path -LiteralPath 'OUTPATH'
$net=@(Get-NetRoute -ErrorAction Stop|Where-Object DestinationPrefix -in @('0.0.0.0/0','::/0')).Count
$version=(& "$inputDir\node.exe" "$inputDir\zcode.cjs" --version 2>&1|Out-String).Trim()
if($LASTEXITCODE -ne 0){exit 1}
if($version -notmatch '^\d+\.\d+\.\d+$'){$version='unknown'}
"inside=$read writable=$write sibling=$outside routes=$net cli=$version"|Set-Content -Encoding ASCII (Join-Path $Out result.txt)
if(!$read -or $write -or $outside -or $net -or $version -eq 'unknown'){exit 1}
exit 0
'@.Replace('OUTPATH',(Join-Path $d 'sibling.txt'))|Set-Content -LiteralPath $script -Encoding UTF8
'VISIBLE_238'|Set-Content "$d\project.txt"
'HIDDEN_720'|Set-Content "$d\sibling.txt"
$z=Join-Path (Split-Path (Get-Process ZCode|Select-Object -First 1).Path) 'resources\glm\zcode.cjs'
$node=(Get-Command node.exe).Source
$exe=(Get-Command lmice.exe).Source
foreach($f in $node,$exe,$z){if(!(Test-Path $f) -or $f.Contains("'")){throw 'Missing program'}}
if(!(Test-Path -LiteralPath "$d\sibling.txt")){throw 'Missing control'}
if($d.Contains("'")){throw 'Unexpected temp name'}
$cmd="& '$exe' sandbox run '$script' --with '$d\project.txt' --with '$node' --with '$z' --timeout 2m *> '$d\result.txt'; Set-Content '$d\done' -Value "+'$LASTEXITCODE'
$action=New-ScheduledTaskAction -Execute "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" -Argument ('-NoProfile -NonInteractive -WindowStyle Hidden -Command "'+$cmd+'"')
$pr=New-ScheduledTaskPrincipal -UserId $who -LogonType Interactive -RunLevel Limited
$task=Register-ScheduledTask -TaskName $id -Action $action -Principal $pr -Settings (New-ScheduledTaskSettingsSet -ExecutionTimeLimit (New-TimeSpan -Minutes 11))
Start-ScheduledTask -TaskName $id
for($i=0;$i -lt 600 -and !(Test-Path "$d\done");$i++){Start-Sleep 1;if($i -gt 3 -and (Get-ScheduledTask -TaskName $id).State -ne 'Running'){break}}
if(!(Test-Path "$d\done") -or (Get-Content -LiteralPath "$d\done") -ne '0'){throw 'Sandbox did not complete'}
$evidence=@(Get-Content -LiteralPath "$d\result.txt"|Where-Object {$_ -match '^inside=True writable=False sibling=False routes=0 cli=\d+\.\d+\.\d+$'})
if($evidence.Count -ne 1){throw 'Missing guest result'}
}finally{
 if($task){
   # Let lmice stop its own sandbox before removing the launcher's input.
   for($j=0;$j -lt 10 -and (Get-ScheduledTask -TaskName $id).State -eq 'Running';$j++){Start-Sleep 1}
   if((Get-ScheduledTask -TaskName $id).State -eq 'Running'){
     Stop-ScheduledTask -TaskName $id
     for($j=0;$j -lt 15 -and (Get-ScheduledTask -TaskName $id).State -eq 'Running';$j++){Start-Sleep 1}
     if((Get-ScheduledTask -TaskName $id).State -eq 'Running'){throw 'Task cleanup incomplete'}
   }
   Unregister-ScheduledTask -TaskName $id -Confirm:$false
 }
 Remove-Item -LiteralPath $d -Force -Recurse
 if((Test-Path $d) -or (Get-ScheduledTask -TaskName $id -ea SilentlyContinue)){throw 'Cleanup incomplete'}
}
'isolation-ok'
''';
