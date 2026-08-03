package main

import (
	"reflect"
	"testing"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/accountvault"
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
