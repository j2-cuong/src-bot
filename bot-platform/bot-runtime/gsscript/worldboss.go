package gsscript

import (
	"fmt"
	"strconv"
)

const (
	botWorldBossCommand  = "BotWorldBossCmd"
	worldBossReceiptSize = 8
)

// BuildWorldBossQuery asks GS for the authoritative TimeFrame boss tiers for
// one exact calendar occurrence. It is read-only and cannot spawn or move a
// boss.
func BuildWorldBossQuery(occurrence string, scheduleRevision uint64) ([]byte, error) {
	if !validTongKimKey(occurrence) {
		return nil, fmt.Errorf("gsscript: invalid World Boss occurrence")
	}
	if scheduleRevision == 0 || scheduleRevision > maxTongKimScheduleRev {
		return nil, fmt.Errorf("gsscript: invalid World Boss schedule revision %d", scheduleRevision)
	}
	return BuildCall(Table(Str(botWorldBossCommand), Str("QUERY"), Str(occurrence),
		Str(strconv.FormatUint(scheduleRevision, 10))))
}

// WorldBossCallback is the GS TimeFrame view used to allocate guilds, kins,
// and parties. Open flags come only from TimeFrame:GetStateGS.
type WorldBossCallback struct {
	Action           string
	Occurrence       string
	ScheduleRevision uint64
	Revision         uint64
	Open55           bool
	Open75           bool
	Open95           bool
	Reason           string
}

func ParseWorldBossCallback(event CallbackEvent) (WorldBossCallback, bool, error) {
	if event.callback.Name != "BotWorldBoss:Receipt" {
		return WorldBossCallback{}, false, nil
	}
	args := event.callback.Args
	if len(args) != worldBossReceiptSize {
		return WorldBossCallback{}, true,
			fmt.Errorf("gsscript: World Boss receipt has %d fields", len(args))
	}
	var callback WorldBossCallback
	var ok bool
	if callback.Action, ok = callbackString(args, 0); !ok || callback.Action != "QUERY" {
		return WorldBossCallback{}, true, fmt.Errorf("gsscript: invalid World Boss action")
	}
	if callback.Occurrence, ok = callbackString(args, 1); !ok ||
		!validTongKimKey(callback.Occurrence) {
		return WorldBossCallback{}, true, fmt.Errorf("gsscript: invalid World Boss occurrence")
	}
	if callback.ScheduleRevision, ok = tongKimUint64(args, 2, false); !ok {
		return WorldBossCallback{}, true,
			fmt.Errorf("gsscript: invalid World Boss schedule revision")
	}
	if callback.Revision, ok = tongKimUint64(args, 3, false); !ok {
		return WorldBossCallback{}, true,
			fmt.Errorf("gsscript: invalid World Boss evidence revision")
	}
	flags := [3]*bool{&callback.Open55, &callback.Open75, &callback.Open95}
	for index, destination := range flags {
		value, valid := callbackInt(args, index+4)
		if !valid || value < 0 || value > 1 {
			return WorldBossCallback{}, true,
				fmt.Errorf("gsscript: invalid World Boss tier flag")
		}
		*destination = value == 1
	}
	if callback.Reason, ok = callbackString(args, 7); !ok ||
		!validTongKimReason(callback.Reason) {
		return WorldBossCallback{}, true, fmt.Errorf("gsscript: invalid World Boss reason")
	}
	return callback, true, nil
}
