package botbehavior

import (
	"testing"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

func TestChangeLeaderReadsCaptainPlayerIDAtOffsetEight(t *testing.T) {
	const (
		teamID    uint32 = 0x11223344
		captainID uint32 = 0x55667788
	)

	payload := make([]byte, 12)
	gsprotocol.PutU32(payload, 4, teamID)
	gsprotocol.PutU32(payload, 8, captainID)

	state := &TeamState{log: botlog.New("test", "", false)}
	state.onChangeLeader(payload)

	if got := state.LeaderID(); got != captainID {
		t.Fatalf("LeaderID() = %#x, want captain PlayerID %#x from offset 8 (team ID at offset 4 is %#x)", got, captainID, teamID)
	}
}
