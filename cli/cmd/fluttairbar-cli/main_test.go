package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionMatchesPubspec(t *testing.T) {
	pubspecPath := filepath.Join("..", "..", "..", "pubspec.yaml")
	data, err := os.ReadFile(pubspecPath)
	if err != nil {
		t.Fatalf("read pubspec.yaml: %v", err)
	}
	var found string
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "version:") {
			v := strings.TrimSpace(strings.TrimPrefix(trimmed, "version:"))
			if idx := strings.IndexByte(v, '+'); idx >= 0 {
				v = v[:idx]
			}
			found = v
			break
		}
	}
	if found == "" {
		t.Fatalf("no version line in %s", pubspecPath)
	}
	if Version != found {
		t.Fatalf("Version = %q, pubspec.yaml has %q", Version, found)
	}
}

func TestHelpVersionAndUnknown(t *testing.T) {
	var out, errOut bytes.Buffer

	if code := runCLI(nil, strings.NewReader(""), &out, &errOut); code != 64 {
		t.Fatalf("no args exit = %d, want 64", code)
	}
	if !strings.Contains(errOut.String(), "fluttairbar-cli:") {
		t.Fatalf("no args stderr missing help: %q", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := runCLI([]string{"--help"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("--help exit = %d, want 0", code)
	}
	for _, want := range []string{"skills", "hooks", "quiz", "conversations", "usage", "harnesses", "privacy", "isolation", "codex-project", "wrap", "agy"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("--help missing %q", want)
		}
	}

	out.Reset()
	errOut.Reset()
	if code := runCLI([]string{"version"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("version exit = %d, want 0", code)
	}
	if strings.TrimSpace(out.String()) != "fluttairbar-cli "+Version {
		t.Fatalf("version stdout = %q", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := runCLI([]string{"nope"}, strings.NewReader(""), &out, &errOut); code != 64 {
		t.Fatalf("unknown command exit = %d, want 64", code)
	}
	if !strings.Contains(errOut.String(), "Unknown command: nope") {
		t.Fatalf("unknown command stderr = %q", errOut.String())
	}
}
