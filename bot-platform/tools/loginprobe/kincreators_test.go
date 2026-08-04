package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kiemthe/bot-platform/bot-runtime/accounts"
)

func TestPublishKinCreatorRosterUsesCurrentCatalogLeaderAccount(t *testing.T) {
	directory := t.TempDir()
	records := []accounts.Account{
		{
			Username: "hirisol",
			CharacterData: accounts.CharacterData{
				RoleName: "TâyĐộc", KinName: "HuyếtẢnh", KinLeaderName: "TâyĐộc",
			},
		},
		{
			Username: "memberaccount",
			CharacterData: accounts.CharacterData{
				RoleName: "ThanhVien", KinName: "HuyếtẢnh", KinLeaderName: "TâyĐộc",
			},
		},
	}

	count, err := publishKinCreatorRoster(directory, records, true)
	if err != nil {
		t.Fatalf("publishKinCreatorRoster() error = %v", err)
	}
	if count != 1 {
		t.Fatalf("publishKinCreatorRoster() count = %d, want 1", count)
	}
	content, err := os.ReadFile(filepath.Join(directory, kinCreatorRosterFileName))
	if err != nil {
		t.Fatal(err)
	}
	want := "KinName\tAccountName\tRoleName\nHuyếtẢnh\thirisol\tTâyĐộc\n"
	if string(content) != want {
		t.Fatalf("creator roster = %q, want %q", content, want)
	}
}

func TestPublishKinCreatorRosterReplacesOldCatalog(t *testing.T) {
	directory := t.TempDir()
	oldRecords := []accounts.Account{{
		Username: "oldaccount",
		CharacterData: accounts.CharacterData{
			RoleName: "OldLeader", KinName: "HuyetAnh", KinLeaderName: "OldLeader",
		},
	}}
	newRecords := []accounts.Account{{
		Username: "newaccount",
		CharacterData: accounts.CharacterData{
			RoleName: "NewLeader", KinName: "HuyetAnh", KinLeaderName: "NewLeader",
		},
	}}
	if _, err := publishKinCreatorRoster(directory, oldRecords, true); err != nil {
		t.Fatal(err)
	}
	if _, err := publishKinCreatorRoster(directory, newRecords, true); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(directory, kinCreatorRosterFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "oldaccount") || !strings.Contains(string(content), "newaccount") {
		t.Fatalf("creator roster was not replaced: %q", content)
	}
}

func TestPublishKinCreatorRosterDisabledClearsOldCatalog(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, kinCreatorRosterFileName)
	if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	count, err := publishKinCreatorRoster(directory, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("count = %d, want 0", count)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "KinName\tAccountName\tRoleName\n" {
		t.Fatalf("disabled roster = %q", content)
	}
}
