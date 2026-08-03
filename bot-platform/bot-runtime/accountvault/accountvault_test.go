package accountvault

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"kiemthe/bot-platform/bot-runtime/accounts"
)

type identityProtector struct {
	protectPurpose   []byte
	unprotectPurpose []byte
}

func (protector *identityProtector) Protect(plaintext, purpose []byte) ([]byte, error) {
	protector.protectPurpose = append([]byte(nil), purpose...)
	return append([]byte(nil), plaintext...), nil
}

func (protector *identityProtector) Unprotect(ciphertext, purpose []byte) ([]byte, error) {
	protector.unprotectPurpose = append([]byte(nil), purpose...)
	return append([]byte(nil), ciphertext...), nil
}

func TestEmbeddedCatalogRoundTripPreservesCharacterData(t *testing.T) {
	records := testCatalog()
	packer := &identityProtector{}
	blob, err := packEmbedded(records, packer)
	if err != nil {
		t.Fatalf("packEmbedded: %v", err)
	}
	if got, want := string(packer.protectPurpose), embeddedDataPurpose; got != want {
		t.Fatalf("protect purpose = %q, want %q", got, want)
	}

	opener := &identityProtector{}
	vault, err := openEmbedded(
		blob,
		len(records),
		filepath.Join(t.TempDir(), "password-journal.bin"),
		opener,
	)
	if err != nil {
		t.Fatalf("openEmbedded: %v", err)
	}
	if got, want := string(opener.unprotectPurpose), embeddedDataPurpose; got != want {
		t.Fatalf("unprotect purpose = %q, want %q", got, want)
	}

	listed := vault.List()
	if len(listed) != len(records) {
		t.Fatalf("List returned %d records, want %d", len(listed), len(records))
	}
	for index, source := range records {
		want := publicAccount(source)
		if got := listed[index]; got != want {
			t.Errorf("List[%d] = %#v, want %#v", index, got, want)
		}
	}

	credential, found := vault.FindRole(records[0].RoleName)
	if !found {
		t.Fatalf("FindRole(%q) did not find the leader", records[0].RoleName)
	}
	if want := publicAccount(records[0]); credential.Account != want {
		t.Errorf("credential account = %#v, want %#v", credential.Account, want)
	}
	if credential.Password != records[0].Password {
		t.Errorf("credential password = %q, want %q", credential.Password, records[0].Password)
	}
}

func TestPackEmbeddedRejectsInvalidCatalog(t *testing.T) {
	records := testCatalog()
	records[1].TeamPosition = 1
	if _, err := packEmbedded(records, &identityProtector{}); err == nil {
		t.Fatal("packEmbedded accepted a catalog with two team leaders")
	}
}

func TestCatalogFingerprintIncludesOrganizationAndTeamMetadata(t *testing.T) {
	base := testSeedRecords()
	baseFingerprint := catalogFingerprint(base)
	baseJournalPurpose := catalogJournalPurpose(base)

	tests := []struct {
		name   string
		mutate func(*seedRecord)
	}{
		{name: "sequence", mutate: func(record *seedRecord) { record.Sequence++ }},
		{name: "team number", mutate: func(record *seedRecord) { record.TeamNumber++ }},
		{name: "team position", mutate: func(record *seedRecord) { record.TeamPosition++ }},
		{name: "tong", mutate: func(record *seedRecord) { record.TongName += "Khac" }},
		{name: "kin", mutate: func(record *seedRecord) { record.KinName += "Khac" }},
		{name: "kin leader", mutate: func(record *seedRecord) { record.KinLeaderName += "Khac" }},
		{name: "kin leader office", mutate: func(record *seedRecord) { record.KinLeaderOffice = accounts.TongOfficeElder }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			changed := append([]seedRecord(nil), base...)
			test.mutate(&changed[0])
			if got := catalogFingerprint(changed); got == baseFingerprint {
				t.Fatal("fingerprint did not change")
			}
			if got := catalogJournalPurpose(changed); !bytes.Equal(got, baseJournalPurpose) {
				t.Fatal("organization metadata changed password journal entropy")
			}
		})
	}
}

func testCatalog() []accounts.Account {
	roles := []string{"QuachTinh", "HoangDung", "DuongQua", "TieuLongNu", "HongThat", "ChuBaThong"}
	records := make([]accounts.Account, 0, len(roles))
	for index, roleName := range roles {
		position := byte(index + 1)
		records = append(records, accounts.Account{
			SourceLine: index + 1,
			Username:   fmt.Sprintf("vault%02d", index+1),
			Password:   fmt.Sprintf("Secret%02d!", index+1),
			CharacterData: accounts.CharacterData{
				Sequence:        uint16(index + 1),
				TeamNumber:      1,
				TeamPosition:    position,
				TongName:        "ThienMinh",
				KinName:         "ThienKiem",
				KinLeaderName:   roles[0],
				KinLeaderOffice: accounts.TongOfficeMaster,
				RoleName:        roleName,
				Gender:          byte(index % 2),
				Faction:         2,
				Route:           1,
			},
		})
	}
	return records
}

func testSeedRecords() []seedRecord {
	accountsCatalog := testCatalog()
	records := make([]seedRecord, 0, len(accountsCatalog))
	for _, account := range accountsCatalog {
		records = append(records, seedRecord{
			Username:        strings.ToLower(account.Username),
			Password:        account.Password,
			Sequence:        account.Sequence,
			TeamNumber:      account.TeamNumber,
			TeamPosition:    account.TeamPosition,
			TongName:        account.TongName,
			KinName:         account.KinName,
			KinLeaderName:   account.KinLeaderName,
			KinLeaderOffice: account.KinLeaderOffice,
			RoleName:        account.RoleName,
			Gender:          account.Gender,
			Faction:         account.Faction,
			Route:           account.Route,
		})
	}
	return records
}

func publicAccount(source accounts.Account) Account {
	return Account{
		Username:        strings.ToLower(source.Username),
		Sequence:        source.Sequence,
		TeamNumber:      source.TeamNumber,
		TeamPosition:    source.TeamPosition,
		TongName:        source.TongName,
		KinName:         source.KinName,
		KinLeaderName:   source.KinLeaderName,
		KinLeaderOffice: source.KinLeaderOffice,
		RoleName:        source.RoleName,
		Gender:          source.Gender,
		Faction:         source.Faction,
		Route:           source.Route,
	}
}
