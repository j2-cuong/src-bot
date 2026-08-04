package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/accountvault"
	"kiemthe/bot-platform/bot-runtime/adminapi"
)

func TestAccountFromCredentialPreservesCharacterData(t *testing.T) {
	office := accounts.TongOfficeViceMaster
	credential := accountvault.Credential{
		Account: accountvault.Account{
			Username:        "botuser01",
			Sequence:        37,
			TeamNumber:      7,
			TeamPosition:    1,
			TongName:        "ThienMinh",
			KinName:         "ThienKiem",
			KinLeaderName:   "QuachTinh",
			KinLeaderOffice: office,
			RoleName:        "QuachTinh",
			Gender:          accounts.GenderMale,
			Faction:         2,
			Route:           1,
		},
		Password: "secret-password",
	}

	want := accounts.Account{
		Username: credential.Username,
		Password: credential.Password,
		CharacterData: accounts.CharacterData{
			Sequence:        credential.Sequence,
			TeamNumber:      credential.TeamNumber,
			TeamPosition:    credential.TeamPosition,
			TongName:        credential.TongName,
			KinName:         credential.KinName,
			KinLeaderName:   credential.KinLeaderName,
			KinLeaderOffice: office,
			RoleName:        credential.RoleName,
			Gender:          credential.Gender,
			Faction:         credential.Faction,
			Route:           credential.Route,
		},
	}

	if got := accountFromCredential(credential); !reflect.DeepEqual(got, want) {
		t.Fatalf("accountFromCredential() = %#v, want %#v", got, want)
	}
}

func TestSingleEditUsernameCandidatesFindsMissingCharacter(t *testing.T) {
	catalog := []accountvault.Account{
		{Username: "hirisol"},
		{Username: "rivaqin"},
	}

	got := singleEditUsernameCandidates("irisol", catalog)
	want := []string{"hirisol"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("singleEditUsernameCandidates() = %q; want %q", got, want)
	}
}

func TestSingleEditUsernameCandidatesFindsAdjacentTransposition(t *testing.T) {
	catalog := []accountvault.Account{{Username: "hirisol"}}

	got := singleEditUsernameCandidates("hiirsol", catalog)
	want := []string{"hirisol"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("singleEditUsernameCandidates() = %q; want %q", got, want)
	}
}

func TestSingleEditUsernameCandidatesPreservesAmbiguity(t *testing.T) {
	catalog := []accountvault.Account{
		{Username: "hirisol"},
		{Username: "mirisol"},
	}

	resolved, got := resolveLoginAccountUsername("irisol", catalog)
	want := []string{"hirisol", "mirisol"}
	if resolved != "" || !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveLoginAccountUsername() = %q, %q; want rejected with candidates %q",
			resolved, got, want)
	}
}

func TestResolveLoginAccountUsernameRequiresExactMatch(t *testing.T) {
	catalog := []accountvault.Account{
		{Username: "hirisol"},
		{Username: "mirisol"},
	}

	resolved, candidates := resolveLoginAccountUsername(" HIRISOL ", catalog)
	if resolved != "hirisol" || len(candidates) != 0 {
		t.Fatalf("resolveLoginAccountUsername() = %q, %q; want hirisol and no candidates",
			resolved, candidates)
	}
}

func TestSingleEditUsernameCandidatesRejectsMoreThanOneEdit(t *testing.T) {
	catalog := []accountvault.Account{{Username: "hirisol"}}

	if got := singleEditUsernameCandidates("risol", catalog); len(got) != 0 {
		t.Fatalf("singleEditUsernameCandidates() = %q; want no candidates", got)
	}
}

func TestLoginAccountNotFoundErrorKeepsStatusAndCandidates(t *testing.T) {
	err := loginAccountNotFoundError("irisol", []string{"hirisol", "mirisol"})
	if !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("error = %v; want adminapi.ErrNotFound", err)
	}
	if text := err.Error(); !strings.Contains(text, "requested=irisol candidates=hirisol,mirisol") {
		t.Fatalf("error = %q; want requested account and candidates", text)
	}
}
