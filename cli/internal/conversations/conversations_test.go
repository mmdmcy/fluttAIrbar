package conversations

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fluttairbar/cli/internal/cliutil"
)

func testLocal(t *testing.T, device string) cliutil.Local {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	return cliutil.Local{
		Home:       home,
		ConfigHome: filepath.Join(home, ".config"),
		DataHome:   filepath.Join(home, ".local", "share"),
		StateHome:  filepath.Join(home, ".local", "state"),
		Device:     device,
	}
}

func readGzip(t *testing.T, p string) string {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gz.Close() }()
	b, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPackStripsImagesIncrementalAndPreservesOldArchives(t *testing.T) {
	local := testLocal(t, "alpha")
	b64 := strings.Repeat("AAAA", 1024) // 4096 bytes -> 3 KB

	// Claude session with base64 screenshot and kept text.
	claudeSession := filepath.Join(local.Home, ".claude", "projects", "-home-user-demo", "11111111-1111-1111-1111-111111111111.jsonl")
	writeFile(t, claudeSession,
		`{"type":"user","text":"hello world","img":{"type":"base64","media_type":"image/png","data":"`+b64+`"}}`+"\n"+
			`not-json line kept verbatim`+"\n",
	)
	// Codex session with input_image data URL.
	codexSession := filepath.Join(local.Home, ".codex", "sessions", "2026", "01", "rollout-22222222-2222-2222-2222-222222222222.jsonl")
	writeFile(t, codexSession,
		`{"type":"session_meta","payload":{"cwd":"/home/user/demo"}}`+"\n"+
			`{"type":"input_image","image_url":"data:image/png;base64,`+b64+`","note":"keep me"}`+"\n",
	)
	// Antigravity transcript and noise files in brain/.
	agyTranscript := filepath.Join(local.Home, ".gemini", "antigravity-cli", "brain", "conv-1", ".system_generated", "logs", "transcript.jsonl")
	writeFile(t, agyTranscript, `{"role":"user","text":"hi agy"}`+"\n")
	writeFile(t, filepath.Join(local.Home, ".gemini", "antigravity-cli", "brain", "conv-1", "scratch", "notes.txt"), "skip me")
	writeFile(t, filepath.Join(local.Home, ".gemini", "antigravity-cli", "brain", "conv-1", "screen.png"), "png")

	// Existing archive for a deleted session must never be removed.
	oldArchive := filepath.Join(local.Home, BackupRoot, "alpha", "claude", "projects", "-home-user-old", "gone.jsonl.gz")
	writeFile(t, oldArchive, "old-bytes")

	settings := &ConversationSettings{}
	rep, err := pack(local, settings)
	if err != nil {
		t.Fatalf("pack failed: %v", err)
	}
	if rep["schema_version"] != ConversationsSchema {
		t.Fatalf("bad schema: %v", rep["schema_version"])
	}
	if rep["packed"] != 3 || rep["images_left_out"] != 2 {
		t.Fatalf("unexpected pack report: %+v", rep)
	}

	// Old archive must still exist.
	if _, err := os.Stat(oldArchive); err != nil {
		t.Fatalf("old archive was removed: %v", err)
	}

	// Noise files in agy/brain must not be packed.
	if _, err := os.Stat(filepath.Join(local.Home, BackupRoot, "alpha", "agy", "brain", "conv-1", "scratch", "notes.txt.gz")); !os.IsNotExist(err) {
		t.Fatalf("agy scratch file should not be packed")
	}

	// Image bytes replaced, text kept.
	claudeOut := readGzip(t, filepath.Join(local.Home, BackupRoot, "alpha", "claude", "projects", "-home-user-demo", "11111111-1111-1111-1111-111111111111.jsonl.gz"))
	if !strings.Contains(claudeOut, "hello world") || !strings.Contains(claudeOut, "[screenshot left out of this copy: 3 KB]") || strings.Contains(claudeOut, b64) {
		t.Fatalf("unexpected claude slim output: %s", claudeOut)
	}
	if !strings.Contains(claudeOut, "not-json line kept verbatim") {
		t.Fatalf("unparsed line was not preserved: %s", claudeOut)
	}

	// Second pack is incremental (0 packed, 3 unchanged).
	rep2, err := pack(local, settings)
	if err != nil {
		t.Fatalf("second pack failed: %v", err)
	}
	if rep2["packed"] != 0 || rep2["unchanged"] != 3 {
		t.Fatalf("expected incremental no-op, got %+v", rep2)
	}

	// Verify all three providers.
	for _, provider := range []string{"claude", "codex", "agy"} {
		vrep, err := verifyHistory(local, settings, provider)
		if err != nil {
			t.Fatalf("verify %s error: %v", provider, err)
		}
		if vrep["ok"] != true {
			t.Fatalf("verify %s failed: %+v", provider, vrep)
		}
		if provider == "claude" && vrep["unparsed_lines"] != 1 {
			t.Fatalf("expected 1 unparsed line for claude, got %+v", vrep)
		}
	}

	// Tampering with archive fails verification.
	tamperPath := filepath.Join(local.Home, BackupRoot, "alpha", "agy", "brain", "conv-1", ".system_generated", "logs", "transcript.jsonl.gz")
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, _ = gw.Write([]byte(`{"role":"user","text":"TAMPERED"}` + "\n"))
	_ = gw.Close()
	if err := os.WriteFile(tamperPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	vrep, err := verifyHistory(local, settings, "agy")
	if err != nil {
		t.Fatal(err)
	}
	if vrep["ok"] != false || vrep["failed"] != 1 {
		t.Fatalf("expected tampered verify failure, got %+v", vrep)
	}
}

func TestExclusionsAcrossProvidersAndPersistedAgyCache(t *testing.T) {
	local := testLocal(t, "alpha")
	// Claude excluded + kept
	writeFile(t, filepath.Join(local.Home, ".claude", "projects", "-home-user-secret-proj", "a.jsonl"), `{"type":"user","text":"nope"}`+"\n")
	writeFile(t, filepath.Join(local.Home, ".claude", "projects", "-home-user-public-proj", "b.jsonl"), `{"type":"user","text":"yes"}`+"\n")
	writeFile(t, filepath.Join(local.Home, ".claude", "history.jsonl"),
		`{"project":"/home/user/secret-proj","display":"secret"}`+"\n"+
			`{"project":"/home/user/public-proj","display":"public"}`+"\n",
	)
	// Codex excluded + kept
	writeFile(t, filepath.Join(local.Home, ".codex", "sessions", "rollout-aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa.jsonl"),
		`{"type":"session_meta","payload":{"cwd":"/home/user/secret-proj"}}`+"\n",
	)
	writeFile(t, filepath.Join(local.Home, ".codex", "sessions", "rollout-bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb.jsonl"),
		`{"type":"session_meta","payload":{"cwd":"/home/user/public-proj"}}`+"\n",
	)
	writeFile(t, filepath.Join(local.Home, ".codex", "history.jsonl"),
		`{"session_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","text":"drop"}`+"\n"+
			`{"session_id":"bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb","text":"keep"}`+"\n",
	)
	// Agy excluded via history.jsonl + kept
	writeFile(t, filepath.Join(local.Home, ".gemini", "antigravity-cli", "history.jsonl"),
		`{"conversationId":"conv-secret","workspace":"/home/user/secret-proj"}`+"\n"+
			`{"conversationId":"conv-public","workspace":"/home/user/public-proj"}`+"\n",
	)
	writeFile(t, filepath.Join(local.Home, ".gemini", "antigravity-cli", "brain", "conv-secret", ".system_generated", "logs", "transcript.jsonl"),
		`{"text":"drop"}`+"\n",
	)
	writeFile(t, filepath.Join(local.Home, ".gemini", "antigravity-cli", "brain", "conv-public", ".system_generated", "logs", "transcript.jsonl"),
		`{"text":"keep"}`+"\n",
	)

	settings := &ConversationSettings{Exclude: []string{"secret-proj"}}
	rep, err := pack(local, settings)
	if err != nil {
		t.Fatalf("pack with exclude failed: %v", err)
	}
	if rep["history_lines_left_out"] != 3 {
		t.Fatalf("expected 3 history lines dropped, got %+v", rep)
	}
	excPaths, _ := rep["excluded_paths"].([]string)
	if len(excPaths) != 3 {
		t.Fatalf("expected 3 excluded paths, got %v", excPaths)
	}

	// Verify filtered history files kept only public lines.
	ch := readGzip(t, filepath.Join(local.Home, BackupRoot, "alpha", "claude", "history.jsonl.gz"))
	if strings.Contains(ch, "secret") || !strings.Contains(ch, "public") {
		t.Fatalf("unexpected claude history: %s", ch)
	}
	ah := readGzip(t, filepath.Join(local.Home, BackupRoot, "alpha", "agy", "history.jsonl.gz"))
	if strings.Contains(ah, "conv-secret") || !strings.Contains(ah, "conv-public") {
		t.Fatalf("unexpected agy history: %s", ah)
	}

	// Verify persisted agy cache survives removal of history.jsonl.
	cachePath := agyExcludedCachePath(local, filepath.Join(local.Home, BackupRoot, "alpha"))
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected persisted agy cache at %s: %v", cachePath, err)
	}
	if err := os.Remove(filepath.Join(local.Home, ".gemini", "antigravity-cli", "history.jsonl")); err != nil {
		t.Fatal(err)
	}
	rep2, err := pack(local, settings)
	if err != nil {
		t.Fatalf("second pack failed: %v", err)
	}
	foundSecret := false
	for _, p := range rep2["excluded_paths"].([]string) {
		if strings.Contains(p, "conv-secret") {
			foundSecret = true
		}
	}
	if !foundSecret {
		t.Fatalf("persisted agy exclusion lost after history removal: %v", rep2["excluded_paths"])
	}

	// Corrupt agy cache must fail closed.
	if err := os.WriteFile(cachePath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pack(local, settings); err == nil {
		t.Fatal("expected error on corrupt agy cache")
	}
}

func TestCopyDryRunStatusAndInvalidExclude(t *testing.T) {
	local := testLocal(t, "alpha")
	cfgPath := filepath.Join(local.ConfigHome, "fluttairbar", "conversations.toml")
	writeFile(t, cfgPath, `[[pair]]
devices = ["alpha", "beta"]
`)

	var out, errOut bytes.Buffer
	opts, err := cliutil.ParseAgentOptions([]string{"copy", "-n", "--json", "--with-text"})
	if err != nil {
		t.Fatal(err)
	}
	code, err := runWith(local, opts, strings.NewReader(""), &out, &errOut, nil)
	if err != nil || code != 0 {
		t.Fatalf("copy dry run failed: code=%d err=%v", code, err)
	}
	var copyRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &copyRes); err != nil {
		t.Fatalf("bad copy JSON: %v\n%s", err, out.String())
	}
	if copyRes["schema_version"] != ConversationsSchema || copyRes["executed"] != false {
		t.Fatalf("unexpected copy response: %+v", copyRes)
	}
	if runs, _ := copyRes["runs"].([]any); len(runs) != 2 {
		t.Fatalf("expected 2 planned runs, got %+v", copyRes)
	}

	out.Reset()
	errOut.Reset()
	opts, _ = cliutil.ParseAgentOptions([]string{"status", "--format", "json"})
	code, err = runWith(local, opts, strings.NewReader(""), &out, &errOut, nil)
	if err != nil || code != 0 {
		t.Fatalf("status failed: code=%d err=%v", code, err)
	}
	var statusRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &statusRes); err != nil {
		t.Fatal(err)
	}
	if statusRes["schema_version"] != ConversationsSchema || statusRes["device"] != "alpha" {
		t.Fatalf("unexpected status response: %+v", statusRes)
	}

	// Invalid --exclude exits 64.
	if code := Run([]string{"--exclude", "/"}, strings.NewReader(""), &out, &errOut); code != 64 {
		t.Fatalf("expected exit 64 for invalid exclude, got %d", code)
	}
}

func TestCopyExitCodeUnreachableVsFailure(t *testing.T) {
	local := testLocal(t, "alpha")
	cfgPath := filepath.Join(local.ConfigHome, "fluttairbar", "conversations.toml")
	writeFile(t, cfgPath, `[[pair]]
devices = ["alpha", "beta"]
`)

	// Unreachable peer over SSH (exit 255) records failed+unreachable and exits 0
	// so nightly copy timers do not fail when a laptop is asleep.
	offlineRSH := filepath.Join(t.TempDir(), "offline-rsh")
	writeFile(t, offlineRSH, "#!/bin/sh\necho 'ssh: connect to host beta port 22: Connection timed out' >&2\nexit 255\n")
	if err := os.Chmod(offlineRSH, 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	opts, err := cliutil.ParseAgentOptions([]string{"copy", "--rsh", "beta=" + offlineRSH, "--format", "json"})
	if err != nil {
		t.Fatal(err)
	}
	code, err := runWith(local, opts, strings.NewReader(""), &out, &errOut, nil)
	if err != nil || code != 0 {
		t.Fatalf("offline peer copy should exit 0, got code=%d err=%v out=%s", code, err, out.String())
	}
	var offlineRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &offlineRes); err != nil {
		t.Fatalf("bad offline copy JSON: %v\n%s", err, out.String())
	}
	runs, _ := offlineRes["runs"].([]any)
	if len(runs) != 2 {
		t.Fatalf("expected 2 runs, got %+v", runs)
	}
	for _, item := range runs {
		r := item.(map[string]any)
		if r["result"] != "failed" || r["unreachable"] != true {
			t.Fatalf("expected failed+unreachable run, got %+v", r)
		}
	}

	// Non-255 failure (e.g. remote command error) still exits 1.
	brokenRSH := filepath.Join(t.TempDir(), "broken-rsh")
	writeFile(t, brokenRSH, "#!/bin/sh\necho 'permission denied' >&2\nexit 1\n")
	if err := os.Chmod(brokenRSH, 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	opts, err = cliutil.ParseAgentOptions([]string{"copy", "--rsh", "beta=" + brokenRSH})
	if err != nil {
		t.Fatal(err)
	}
	code, err = runWith(local, opts, strings.NewReader(""), &out, &errOut, nil)
	if err != nil || code != 1 {
		t.Fatalf("real copy failure should exit 1, got code=%d err=%v", code, err)
	}
	if !strings.Contains(errOut.String(), "copy direction(s) failed") {
		t.Fatalf("expected failure message on stderr, got %q", errOut.String())
	}
}
