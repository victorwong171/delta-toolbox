package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateClashOptions(t *testing.T) {
	if err := validateClashOptions(0, 3000); err == nil {
		t.Fatal("expected concurrency 0 to be rejected")
	}
	if err := validateClashOptions(-3, 3000); err == nil {
		t.Fatal("expected negative concurrency to be rejected")
	}
	if err := validateClashOptions(15, 0); err == nil {
		t.Fatal("expected timeout 0 to be rejected")
	}
	if err := validateClashOptions(15, 3000); err != nil {
		t.Fatalf("valid options rejected: %v", err)
	}
}

func TestParseClashTargets(t *testing.T) {
	if _, err := parseClashTargets(""); err == nil {
		t.Fatal("expected empty hosts to be rejected")
	}
	if _, err := parseClashTargets(" , , "); err == nil {
		t.Fatal("expected blank hosts to be rejected")
	}
	targets, err := parseClashTargets(" https://example.com , http://example.org ")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 || targets[0] != "https://example.com" || targets[1] != "http://example.org" {
		t.Fatalf("targets = %#v", targets)
	}
}

func TestFormatClashDelayNeverShowsUntestedAsZero(t *testing.T) {
	_, raw := formatClashDelay(delayUntested)
	if raw == "0 ms" || raw == "0ms" {
		t.Fatalf("untested delay rendered as %q", raw)
	}
	_, zero := formatClashDelay(0)
	if zero != "<1 ms" {
		t.Fatalf("zero delay rendered as %q, want <1 ms", zero)
	}
}

func TestDetectClashConfigPrefersRuntimeFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")

	runtimeDir := filepath.Join(home, ".local", "share", "io.github.clash-verge-rev.clash-verge-rev")
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	staleDir := filepath.Join(home, ".config", "clash")
	if err := os.MkdirAll(staleDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleDir, "config.yaml"), []byte("external-controller: 127.0.0.1:9090\nsecret: stale-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "clash-verge.yaml"), []byte("external-controller: 127.0.0.1:19097\nsecret: runtime-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	controller, secret := detectClashConfig()
	if controller != "127.0.0.1:19097" {
		t.Fatalf("controller = %q, want runtime clash-verge.yaml controller", controller)
	}
	if secret != "runtime-secret" {
		t.Fatalf("secret = %q, want runtime secret", secret)
	}
}

func TestResolveClashSecretUsesDetectedSecret(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("CLASH_SECRET", "")

	dir := filepath.Join(home, ".config", "mihomo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("external-controller: 127.0.0.1:9090\nsecret: from-config\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if got := resolveClashSecret(""); got != "from-config" {
		t.Fatalf("resolveClashSecret = %q, want from-config", got)
	}
	if got := resolveClashSecret("manual"); got != "manual" {
		t.Fatalf("manual secret = %q", got)
	}
}

func TestNormalizeController(t *testing.T) {
	if got := normalizeController(":9097"); got != "127.0.0.1:9097" {
		t.Fatalf("got %q", got)
	}
	if got := normalizeController("0.0.0.0:9097"); got != "127.0.0.1:9097" {
		t.Fatalf("got %q", got)
	}
}
