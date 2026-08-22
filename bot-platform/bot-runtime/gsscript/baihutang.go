package gsscript

import (
	"fmt"
	"strconv"
)

const (
	botBaiHuTangCommand = "BotBaiHuTangCmd"
	bhdReceiptArgSize   = 14
)

func BuildBaiHuTangQuery(occurrence string, scheduleRevision uint64) ([]byte, error) {
	return buildBaiHuTangCommand("QUERY", occurrence, scheduleRevision)
}

func BuildBaiHuTangRegisterHall(occurrence string, scheduleRevision uint64) ([]byte, error) {
	return buildBaiHuTangCommand("REGISTER_HALL", occurrence, scheduleRevision)
}

func BuildBaiHuTangEnterGate(occurrence string, scheduleRevision uint64) ([]byte, error) {
	return buildBaiHuTangCommand("ENTER_GATE", occurrence, scheduleRevision)
}

func BuildBaiHuTangAdvance(occurrence string, scheduleRevision uint64) ([]byte, error) {
	return buildBaiHuTangCommand("ADVANCE", occurrence, scheduleRevision)
}

func BuildBaiHuTangExit(occurrence string, scheduleRevision uint64) ([]byte, error) {
	return buildBaiHuTangCommand("EXIT", occurrence, scheduleRevision)
}

func buildBaiHuTangCommand(action, occurrence string, scheduleRevision uint64) ([]byte, error) {
	if !validBaiHuTangAction(action) || !validTongKimKey(occurrence) {
		return nil, fmt.Errorf("gsscript: invalid BHD command identity")
	}
	if scheduleRevision == 0 || scheduleRevision > maxTongKimScheduleRev {
		return nil, fmt.Errorf("gsscript: invalid BHD schedule revision %d", scheduleRevision)
	}
	return BuildCall(Table(Str(botBaiHuTangCommand), Str(action), Str(occurrence),
		Str(strconv.FormatUint(scheduleRevision, 10))))
}

type BaiHuTangCallback struct {
	Action           string
	Occurrence       string
	Status           string
	ScheduleRevision uint64
	RunID            string
	Epoch            uint64
	Revision         uint64
	Phase            string
	MapID            int32
	Floor            uint8
	Gate             uint8
	ExitOpen         bool
	ActionState      string
	Reason           string
}

func ParseBaiHuTangCallback(event CallbackEvent) (BaiHuTangCallback, bool, error) {
	if event.callback.Name != "BotBaiHuTang:Receipt" {
		return BaiHuTangCallback{}, false, nil
	}
	args := event.callback.Args
	if len(args) != bhdReceiptArgSize {
		return BaiHuTangCallback{}, true,
			fmt.Errorf("gsscript: BHD receipt has %d fields", len(args))
	}
	var callback BaiHuTangCallback
	var ok bool
	if callback.Action, ok = callbackString(args, 0); !ok || !validBaiHuTangAction(callback.Action) {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD action")
	}
	if callback.Occurrence, ok = callbackString(args, 1); !ok || !validTongKimKey(callback.Occurrence) {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD occurrence")
	}
	if callback.Status, ok = callbackString(args, 2); !ok || !validBaiHuTangStatus(callback.Status) {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD status")
	}
	if callback.ScheduleRevision, ok = tongKimUint64(args, 3, false); !ok {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD schedule revision")
	}
	if callback.RunID, ok = callbackString(args, 4); !ok || !validTongKimKey(callback.RunID) {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD run id")
	}
	if callback.Epoch, ok = tongKimUint64(args, 5, false); !ok {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD epoch")
	}
	if callback.Revision, ok = tongKimUint64(args, 6, false); !ok {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD callback revision")
	}
	if callback.Phase, ok = callbackString(args, 7); !ok || !validBaiHuTangPhase(callback.Phase) {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD phase")
	}
	mapID, mapOK := callbackInt(args, 8)
	floor, floorOK := callbackInt(args, 9)
	gate, gateOK := callbackInt(args, 10)
	exitOpen, exitOK := callbackInt(args, 11)
	if !mapOK || mapID < 0 || !floorOK || floor < 0 || floor > 3 ||
		!gateOK || gate < 0 || gate > 4 || !exitOK || exitOpen < 0 || exitOpen > 1 {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD map state")
	}
	callback.MapID = mapID
	callback.Floor = uint8(floor)
	callback.Gate = uint8(gate)
	callback.ExitOpen = exitOpen == 1
	if callback.ActionState, ok = callbackString(args, 12); !ok ||
		!validBaiHuTangActionState(callback.ActionState) {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD native state")
	}
	if callback.Reason, ok = callbackString(args, 13); !ok || !validTongKimReason(callback.Reason) {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD reason")
	}
	return callback, true, nil
}

func validBaiHuTangAction(value string) bool {
	switch value {
	case "QUERY", "REGISTER_HALL", "ENTER_GATE", "ADVANCE", "EXIT":
		return true
	default:
		return false
	}
}

func validBaiHuTangStatus(value string) bool {
	switch value {
	case "OK", "MOVED", "JOINED", "ADVANCED", "EXITED", "WAIT_BOSS",
		"NOT_NEAR", "NOT_READY", "WINDOW_CLOSED", "ALREADY_THERE",
		"RELEASED", "SACRIFICED", "COMPLETED", "REJECTED":
		return true
	default:
		return false
	}
}

func validBaiHuTangPhase(value string) bool {
	switch value {
	case "IDLE", "SELECTED", "ADMISSION", "ACTIVE", "CLOSING", "RELEASED":
		return true
	default:
		return false
	}
}

func validBaiHuTangActionState(value string) bool {
	switch value {
	case "REST", "APPLY", "FIGHT":
		return true
	default:
		return false
	}
}
