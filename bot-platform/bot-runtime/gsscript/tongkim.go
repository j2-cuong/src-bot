package gsscript

import (
	"fmt"
	"strconv"
)

const (
	botTongKimCommand     = "BotTongKimCmd"
	maxTongKimKeyLen      = 160
	maxTongKimReasonLen   = 160
	maxLuaExactInteger    = uint64(9007199254740991)
	maxTongKimScheduleRev = (maxLuaExactInteger - 9) / 10
	tongKimReceiptArgSize = 15
)

// TongKimCamp is the native Song/Jin battlefield camp. Neutral is not a
// valid registration target for this bridge.
type TongKimCamp uint8

const (
	TongKimCampSong TongKimCamp = 1
	TongKimCampJin  TongKimCamp = 2
)

func (camp TongKimCamp) Valid() bool {
	return camp == TongKimCampSong || camp == TongKimCampJin
}

// BotTongKimCmd is a typed server dispatcher. All builders carry the exact
// schedule occurrence identity so delayed callbacks cannot claim a later run.
func BuildTongKimQuery(occurrence string, scheduleRevision uint64, camp uint8) ([]byte, error) {
	return buildTongKimCommand("QUERY", occurrence, scheduleRevision, camp)
}

func BuildTongKimRegister(occurrence string, scheduleRevision uint64, camp uint8) ([]byte, error) {
	return buildTongKimCommand("REGISTER", occurrence, scheduleRevision, camp)
}

func BuildTongKimInspect(occurrence string, scheduleRevision uint64, camp uint8) ([]byte, error) {
	return buildTongKimCommand("INSPECT", occurrence, scheduleRevision, camp)
}

func BuildTongKimLeave(occurrence string, scheduleRevision uint64, camp uint8) ([]byte, error) {
	return buildTongKimCommand("LEAVE", occurrence, scheduleRevision, camp)
}

func BuildTongKimReward(occurrence string, scheduleRevision uint64, camp uint8) ([]byte, error) {
	return buildTongKimCommand("REWARD", occurrence, scheduleRevision, camp)
}

func buildTongKimCommand(action, occurrence string, scheduleRevision uint64, camp uint8) ([]byte, error) {
	if !validTongKimAction(action) || !validTongKimKey(occurrence) {
		return nil, fmt.Errorf("gsscript: invalid Tong Kim command identity")
	}
	if scheduleRevision == 0 || scheduleRevision > maxTongKimScheduleRev {
		return nil, fmt.Errorf("gsscript: invalid Tong Kim schedule revision %d", scheduleRevision)
	}
	typedCamp := TongKimCamp(camp)
	if !typedCamp.Valid() {
		return nil, fmt.Errorf("gsscript: invalid Tong Kim camp %d", camp)
	}
	return BuildCall(Table(
		Str(botTongKimCommand), Str(action), Str(occurrence),
		Str(strconv.FormatUint(scheduleRevision, 10)), Int(int32(typedCamp)),
	))
}

// TongKimCallback is the authoritative GS view of one native battlefield run.
// MapID is the role's current map, not a client-computed destination.
type TongKimCallback struct {
	AutomaticRewardReady bool
	Action               string
	Occurrence           string
	Status               string
	ScheduleRevision     uint64
	RunID                string
	Epoch                uint64
	Revision             uint64
	Phase                string
	MapID                int32
	MissionState         int32
	Camp                 uint8
	Faction              uint8
	Route                uint8
	EquipmentReady       bool
	Reason               string
}

// ParseTongKimCallback copies only typed scalar fields from BotTongKim:Receipt.
func ParseTongKimCallback(event CallbackEvent) (TongKimCallback, bool, error) {
	if event.callback.Name != "BotTongKim:Receipt" && event.callback.Name != "BotTongKim:RewardReady" {
		return TongKimCallback{}, false, nil
	}
	args := event.callback.Args
	if len(args) != tongKimReceiptArgSize {
		return TongKimCallback{}, true,
			fmt.Errorf("gsscript: Tong Kim receipt has %d fields", len(args))
	}

	var callback TongKimCallback
	callback.AutomaticRewardReady = event.callback.Name == "BotTongKim:RewardReady"
	var ok bool
	if callback.Action, ok = callbackString(args, 0); !ok || !validTongKimAction(callback.Action) {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim receipt action")
	}
	if callback.Occurrence, ok = callbackString(args, 1); !ok || !validTongKimKey(callback.Occurrence) {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim occurrence")
	}
	if callback.Status, ok = callbackString(args, 2); !ok || !validTongKimStatus(callback.Status) {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim status")
	}
	if callback.ScheduleRevision, ok = tongKimUint64(args, 3, false); !ok {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim schedule revision")
	}
	if callback.RunID, ok = callbackString(args, 4); !ok ||
		callback.RunID != "" && !validTongKimKey(callback.RunID) {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim run id")
	}
	if callback.Epoch, ok = tongKimUint64(args, 5, true); !ok {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim epoch")
	}
	if callback.Revision, ok = tongKimUint64(args, 6, false); !ok {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim callback revision")
	}
	if callback.Phase, ok = callbackString(args, 7); !ok || !validTongKimPhase(callback.Phase) {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim phase")
	}
	if callback.MapID, ok = callbackInt(args, 8); !ok || callback.MapID < 0 {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim map id")
	}
	if callback.MissionState, ok = callbackInt(args, 9); !ok ||
		callback.MissionState < 0 || callback.MissionState > 3 {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim mission state")
	}
	camp, campOK := callbackInt(args, 10)
	faction, factionOK := callbackInt(args, 11)
	route, routeOK := callbackInt(args, 12)
	if !campOK || camp < 1 || camp > 2 || !factionOK || faction < 0 || faction > 255 ||
		!routeOK || route < 0 || route > 255 {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim role identity")
	}
	callback.Camp = uint8(camp)
	callback.Faction = uint8(faction)
	callback.Route = uint8(route)
	ready, readyOK := callbackInt(args, 13)
	if !readyOK || ready < 0 || ready > 1 {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim readiness flag")
	}
	callback.EquipmentReady = ready == 1
	if callback.Reason, ok = callbackString(args, 14); !ok ||
		!validTongKimReason(callback.Reason) {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid Tong Kim reason")
	}
	if (callback.Epoch == 0) != (callback.RunID == "") {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: incomplete Tong Kim run binding")
	}
	if callback.AutomaticRewardReady && (callback.Action != "INSPECT" || callback.Phase != "CLOSING" ||
		callback.MissionState != 3 || callback.Reason != "native_reward_finalized") {
		return TongKimCallback{}, true, fmt.Errorf("gsscript: invalid automatic reward signal")
	}
	return callback, true, nil
}

func tongKimUint64(args []Value, index int, allowZero bool) (uint64, bool) {
	value, ok := callbackString(args, index)
	if !ok || value == "" {
		return 0, false
	}
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil || parsed > maxLuaExactInteger || !allowZero && parsed == 0 ||
		strconv.FormatUint(parsed, 10) != value {
		return 0, false
	}
	return parsed, true
}

func validTongKimAction(value string) bool {
	switch value {
	case "QUERY", "REGISTER", "INSPECT", "REWARD", "LEAVE":
		return true
	default:
		return false
	}
}

func validTongKimStatus(value string) bool {
	switch value {
	case "OK", "NOT_READY", "WINDOW_CLOSED", "CAMP_MISMATCH", "BUSY",
		"MOVED", "JOINED", "ALREADY_JOINED", "REWARDED", "NO_REWARD",
		"REWARD_BLOCKED", "LEFT", "ALREADY_LEFT", "REJECTED":
		return true
	default:
		return false
	}
}

func validTongKimPhase(value string) bool {
	switch value {
	case "IDLE", "SELECTED", "ADMISSION", "ACTIVE", "CLOSING", "RELEASED":
		return true
	default:
		return false
	}
}

func validTongKimKey(value string) bool {
	if value == "" || len(value) > maxTongKimKeyLen {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == ':' || character == '-' ||
			character == '_' || character == '.' {
			continue
		}
		return false
	}
	return true
}

func validTongKimReason(value string) bool {
	if value == "" || len(value) > maxTongKimReasonLen {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < 0x20 || value[index] > 0x7e {
			return false
		}
	}
	return true
}
