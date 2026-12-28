package registry

import (
	"context"
	"strings"
	"testing"
)

func TestOracleBackend_LoadWindows(t *testing.T) {
	b := NewOracleBackend("")
	b.goos = "windows"
	b.goarch = "amd64"
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(m.Runtimes) == 0 {
		t.Fatal("ORACLE should return entries")
	}
	rv := m.Runtimes[0]
	if rv.Tool != "jdk" {
		t.Errorf("Tool=%q", rv.Tool)
	}
	if rv.Version != "27" {
		t.Errorf("Version=%q want 27", rv.Version)
	}
	wantURL := "https://download.oracle.com/java/27/archive/jdk-27_windows-x64_bin.zip"
	if rv.URL != wantURL {
		t.Errorf("URL=%q want %q", rv.URL, wantURL)
	}
	if rv.Archive != "zip" {
		t.Errorf("Archive=%q", rv.Archive)
	}
	if rv.Platform != "windows-x64" {
		t.Errorf("Platform=%q", rv.Platform)
	}
	if rv.ProviderFile != "oracle" {
		t.Errorf("ProviderFile=%q", rv.ProviderFile)
	}
}

func TestOracleBackend_Priority(t *testing.T) {
	b := NewOracleBackend("")
	if b.Priority() != 10 {
		t.Errorf("Priority=%d want 10", b.Priority())
	}
}

func TestOracleBackend_AllMajors(t *testing.T) {
	b := NewOracleBackend("")
	b.goos = "windows"
	b.goarch = "amd64"
	m, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, major := range []string{"27", "26", "25", "24", "21", "17"} {
		found := false
		for _, rv := range m.Runtimes {
			if rv.Version == major {
				found = true
			}
		}
		if !found {
			t.Errorf("missing major %s", major)
		}
	}
}

func TestOracleBackend_UnsupportedPlatform(t *testing.T) {
	b := NewOracleBackend("")
	b.goos = "plan9"
	b.goarch = "amd64"
	_, err := b.Load(context.Background())
	if err == nil {
		t.Fatal("plan9 should error")
	}
	if !strings.Contains(err.Error(), "暂无 Oracle JDK 支持") {
		t.Errorf("error should mention unsupported platform: %v", err)
	}
}
