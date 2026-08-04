package main

import "testing"

func TestConsoleFilterSuppressesUnrelatedOrganizationCallbacks(t *testing.T) {
	for _, line := range []string{
		`ORG_CALLBACK account=a role=r source=s2c_scriptcall name=PlayerHonor:OnSyncHonorData args={}`,
		`ORG_CALLBACK account=a role=r source=s2c_scriptcall name=Ladder:OnSyncLadderName args={}`,
		`ORG_CALLBACK_UNSTRUCTURED account=a role=r source=s2c_scriptcall args={}`,
	} {
		if consoleLineAllowed(line) {
			t.Fatalf("consoleLineAllowed(%q) = true", line)
		}
	}
}

func TestConsoleFilterKeepsKinAndTongCallbacks(t *testing.T) {
	for _, line := range []string{
		`ORG_CALLBACK account=a role=r source=s2c_scriptcall name=Kin:InviteAdd_C2 args={}`,
		`ORG_CALLBACK account=a role=r source=s2c_scriptcall name=Tong:InviteAdd_C2 args={}`,
	} {
		if !consoleLineAllowed(line) {
			t.Fatalf("consoleLineAllowed(%q) = false", line)
		}
	}
}

func TestConsoleFilterKeepsAdminQueueLifecycle(t *testing.T) {
	for _, line := range []string{
		`ADMIN_API_OK address=http://127.0.0.1:18080 auth=db_credentials`,
		`BOT_COMMAND_QUEUE_OK directory="D:\server\bot-control" checkpoint="state.bin"`,
		`BOT_COMMAND_OK request=1 action=LOGIN_ACCOUNT target=account`,
	} {
		if !consoleLineAllowed(line) {
			t.Fatalf("consoleLineAllowed(%q) = false", line)
		}
	}
}
