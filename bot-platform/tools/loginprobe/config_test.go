package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveLuaCommandDirectorySkipsPackagedServerScripts(t *testing.T) {
	root := t.TempDir()
	packaged := filepath.Join(root, "build", "bot-platform", "Sever", "Gameserver")
	live := filepath.Join(root, "Sever", "Gameserver")

	if err := os.MkdirAll(filepath.Join(packaged, "script", "kin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(live, "setting", "map"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := resolveLuaCommandDirectoryFromCandidates([]string{packaged, live})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(live, "bot-control")
	if got != want {
		t.Fatalf("resolveLuaCommandDirectoryFromCandidates() = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(packaged, "bot-control")); !os.IsNotExist(err) {
		t.Fatalf("packaged script tree gained a bot-control directory: %v", err)
	}
}

func TestResolveLuaCommandDirectoryRejectsPackageOnlyTree(t *testing.T) {
	packaged := filepath.Join(t.TempDir(), "Sever", "Gameserver")
	if err := os.MkdirAll(filepath.Join(packaged, "script"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := resolveLuaCommandDirectoryFromCandidates([]string{packaged}); err == nil {
		t.Fatal("resolveLuaCommandDirectoryFromCandidates() succeeded for a package-only tree")
	}
}

func TestGameServerDirectoriesPrefersConfiguredDirectory(t *testing.T) {
	configured := filepath.Join(t.TempDir(), "Gameserver")
	t.Setenv("BOT_GAMESERVER_DIR", configured)

	directories := gameServerDirectories()
	want, err := filepath.Abs(configured)
	if err != nil {
		t.Fatal(err)
	}
	if len(directories) == 0 || directories[0] != want {
		t.Fatalf("gameServerDirectories() first = %q, want %q", firstDirectory(directories), want)
	}
}

func firstDirectory(directories []string) string {
	if len(directories) == 0 {
		return ""
	}
	return directories[0]
}
