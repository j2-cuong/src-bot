package gsscript

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	botYoulongCommand = "BotYoulongCmd"
	maxYoulongKeyLen  = 160
	maxYoulongEntries = 64
	maxYoulongRounds  = int32(1000000)
)

type YoulongClaimMode int32

const (
	YoulongClaimKeep    YoulongClaimMode = 1
	YoulongClaimConvert YoulongClaimMode = 2
)

func (mode YoulongClaimMode) Valid() bool {
	return mode == YoulongClaimKeep || mode == YoulongClaimConvert
}

type YoulongItemIdentity struct {
	Genre      uint8
	Detail     uint16
	Particular uint16
	Level      uint8
}

func (identity YoulongItemIdentity) Valid() bool {
	return identity.Genre != 0 && identity.Detail != 0 && identity.Particular != 0 && identity.Level != 0
}

// BotYoulongCmd is a server-side typed dispatcher. These builders deliberately
// expose no free-form action or Lua function name.
func BuildYoulongTickets(day, intent string) ([]byte, error) {
	if !validYoulongDay(day) || !validYoulongKey(intent) {
		return nil, fmt.Errorf("gsscript: invalid Youlong ticket identity")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("TICKETS"), Str(day), Str(intent)))
}

func BuildYoulongEnter(day, intent string, entryOrdinal uint32) ([]byte, error) {
	if !validYoulongDay(day) || !validYoulongKey(intent) || entryOrdinal == 0 ||
		entryOrdinal > maxYoulongEntries {
		return nil, fmt.Errorf("gsscript: invalid Youlong entry identity")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("ENTER"), Str(day), Str(intent),
		Uint32(entryOrdinal)))
}

func BuildYoulongStartFight(day, intent string, round int32) ([]byte, error) {
	if !validYoulongDay(day) || !validYoulongKey(intent) || round < 1 || round > maxYoulongRounds {
		return nil, fmt.Errorf("gsscript: invalid Youlong fight start")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("START"), Str(day), Str(intent), Int(round)))
}

func BuildYoulongShowAward(day, intent string, round int32) ([]byte, error) {
	if !validYoulongDay(day) || !validYoulongKey(intent) || round < 1 || round > maxYoulongRounds {
		return nil, fmt.Errorf("gsscript: invalid Youlong award reveal")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("SHOW"), Str(day), Str(intent), Int(round)))
}

func BuildYoulongClaim(day, intent string, round int32, mode YoulongClaimMode,
	reward YoulongItemIdentity, changeCoin int32) ([]byte, error) {
	if !validYoulongDay(day) || !validYoulongKey(intent) || round < 1 || round > maxYoulongRounds ||
		!mode.Valid() || !reward.Valid() || changeCoin <= 0 {
		return nil, fmt.Errorf("gsscript: invalid Youlong reward claim")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("CLAIM"), Str(day), Str(intent),
		Int(round), Int(int32(mode)), Int(int32(reward.Genre)), Int(int32(reward.Detail)),
		Int(int32(reward.Particular)), Int(int32(reward.Level)), Int(changeCoin)))
}

func BuildYoulongFinishLeave(day, intent, outcome string) ([]byte, error) {
	if !validYoulongDay(day) || !validYoulongKey(intent) || !validYoulongOutcome(outcome) {
		return nil, fmt.Errorf("gsscript: invalid Youlong finish identity")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("FINISH"), Str(day), Str(intent), Str(outcome)))
}

func BuildYoulongInspect(day string) ([]byte, error) {
	if !validYoulongDay(day) {
		return nil, fmt.Errorf("gsscript: invalid Youlong inspect day")
	}
	return BuildCall(Table(Str(botYoulongCommand), Str("INSPECT"), Str(day)))
}

type YoulongCallbackKind uint8

const (
	YoulongCallbackResult YoulongCallbackKind = iota + 1
	YoulongCallbackAward
	YoulongCallbackReceipt
)

type YoulongAward struct {
	Item       YoulongItemIdentity
	ChangeCoin int32
	BindType   int32
	Name       string
}

type YoulongReceipt struct {
	Action             string
	Intent             string
	Status             string
	Day                string
	Round              int32
	MapID              int32
	RoomID             int32
	AnchorX            int32
	AnchorY            int32
	MapPositionHash    string
	RewardSourceHash   string
	TicketBefore       int32
	TicketAfter        int32
	DebitedFightStarts int32
	ConfirmedRewards   int32
	Detail             string
	EntryCount         int32
	TargetRounds       int32
}

type YoulongCallback struct {
	Kind    YoulongCallbackKind
	Step    int32
	Award   YoulongAward
	Receipt YoulongReceipt
}

// ParseYoulongCallback copies only typed scalars out of the nested protocol-204
// value. No decoded slice or map is exposed to callback subscribers.
func ParseYoulongCallback(event CallbackEvent) (YoulongCallback, bool, error) {
	if event.callback.Name == "BotYoulong:Receipt" {
		receipt, err := parseYoulongReceipt(event.callback.Args)
		return YoulongCallback{Kind: YoulongCallbackReceipt, Receipt: receipt}, true, err
	}
	if event.callback.Name != "Ui:ServerCall" || len(event.callback.Args) != 3 {
		return YoulongCallback{}, false, nil
	}
	ui, uiOK := callbackString(event.callback.Args, 0)
	method, methodOK := callbackString(event.callback.Args, 1)
	if !uiOK || !methodOK || ui != "UI_YOULONGMIBAO" {
		return YoulongCallback{}, false, nil
	}
	payload := event.callback.Args[2]
	if payload.Kind != KindTable {
		return YoulongCallback{}, true, fmt.Errorf("gsscript: Youlong callback payload is not a table")
	}
	switch method {
	case "OnGetResult":
		step, ok := youlongTableInt(payload, "nStep")
		if !ok || step < 1 || step > 3 {
			return YoulongCallback{}, true, fmt.Errorf("gsscript: invalid Youlong result step")
		}
		return YoulongCallback{Kind: YoulongCallbackResult, Step: step}, true, nil
	case "OnShowAward":
		award, err := parseYoulongAward(payload)
		return YoulongCallback{Kind: YoulongCallbackAward, Award: award}, true, err
	default:
		return YoulongCallback{}, false, nil
	}
}

func parseYoulongAward(value Value) (YoulongAward, error) {
	idText, idOK := youlongTableString(value, "Id")
	changeCoin, coinOK := youlongTableInt(value, "ChangeCoin")
	if !idOK || !coinOK || changeCoin <= 0 {
		return YoulongAward{}, fmt.Errorf("gsscript: incomplete Youlong award identity")
	}
	identity, err := parseYoulongItemIdentity(idText)
	if err != nil {
		return YoulongAward{}, err
	}
	bindType, _ := youlongTableInt(value, "BindType")
	name, _ := youlongTableString(value, "Name")
	return YoulongAward{Item: identity, ChangeCoin: changeCoin, BindType: bindType, Name: name}, nil
}

func parseYoulongReceipt(args []Value) (YoulongReceipt, error) {
	if len(args) != 18 {
		return YoulongReceipt{}, fmt.Errorf("gsscript: Youlong receipt has %d fields", len(args))
	}
	var receipt YoulongReceipt
	var ok bool
	if receipt.Action, ok = callbackString(args, 0); !ok || !validYoulongReceiptAction(receipt.Action) {
		return YoulongReceipt{}, fmt.Errorf("gsscript: invalid Youlong receipt action")
	}
	if receipt.Intent, ok = callbackString(args, 1); !ok ||
		receipt.Action != "INSPECT" && !validYoulongKey(receipt.Intent) {
		return YoulongReceipt{}, fmt.Errorf("gsscript: invalid Youlong receipt intent")
	}
	if receipt.Status, ok = callbackString(args, 2); !ok || !validYoulongReceiptStatus(receipt.Status) {
		return YoulongReceipt{}, fmt.Errorf("gsscript: invalid Youlong receipt status")
	}
	if receipt.Day, ok = callbackString(args, 3); !ok || !validYoulongDay(receipt.Day) {
		return YoulongReceipt{}, fmt.Errorf("gsscript: invalid Youlong receipt day")
	}
	integerTargets := []struct {
		index int
		value *int32
	}{
		{4, &receipt.Round}, {5, &receipt.MapID}, {6, &receipt.RoomID},
		{7, &receipt.AnchorX}, {8, &receipt.AnchorY}, {11, &receipt.TicketBefore},
		{12, &receipt.TicketAfter}, {13, &receipt.DebitedFightStarts},
		{14, &receipt.ConfirmedRewards}, {17, &receipt.TargetRounds},
	}
	for _, target := range integerTargets {
		if *target.value, ok = callbackInt(args, target.index); !ok {
			return YoulongReceipt{}, fmt.Errorf("gsscript: invalid Youlong receipt integer %d", target.index)
		}
	}
	if receipt.MapPositionHash, ok = callbackString(args, 9); !ok {
		return YoulongReceipt{}, fmt.Errorf("gsscript: invalid Youlong map-position hash")
	}
	if receipt.RewardSourceHash, ok = callbackString(args, 10); !ok {
		return YoulongReceipt{}, fmt.Errorf("gsscript: invalid Youlong reward-source hash")
	}
	if receipt.Detail, ok = callbackString(args, 15); !ok {
		return YoulongReceipt{}, fmt.Errorf("gsscript: invalid Youlong receipt detail")
	}
	if receipt.EntryCount, ok = callbackInt(args, 16); !ok ||
		receipt.EntryCount < 0 || receipt.EntryCount > maxYoulongEntries ||
		receipt.Round < 0 || receipt.Round > maxYoulongRounds ||
		receipt.DebitedFightStarts < 0 || receipt.DebitedFightStarts > maxYoulongRounds ||
		receipt.ConfirmedRewards < 0 || receipt.ConfirmedRewards > maxYoulongRounds ||
		receipt.TargetRounds < receipt.DebitedFightStarts || receipt.TargetRounds > maxYoulongRounds ||
		receipt.TicketBefore < 0 || receipt.TicketAfter < 0 {
		return YoulongReceipt{}, fmt.Errorf("gsscript: Youlong receipt range check failed")
	}
	return receipt, nil
}

func parseYoulongItemIdentity(value string) (YoulongItemIdentity, error) {
	parts := strings.Split(value, ",")
	if len(parts) != 4 {
		return YoulongItemIdentity{}, fmt.Errorf("gsscript: invalid Youlong item id %q", value)
	}
	parsed := [4]uint64{}
	limits := [4]uint64{1<<8 - 1, 1<<16 - 1, 1<<16 - 1, 1<<8 - 1}
	for index := range parts {
		number, err := strconv.ParseUint(strings.TrimSpace(parts[index]), 10, 16)
		if err != nil || number == 0 || number > limits[index] {
			return YoulongItemIdentity{}, fmt.Errorf("gsscript: invalid Youlong item id %q", value)
		}
		parsed[index] = number
	}
	return YoulongItemIdentity{
		Genre: uint8(parsed[0]), Detail: uint16(parsed[1]),
		Particular: uint16(parsed[2]), Level: uint8(parsed[3]),
	}, nil
}

func youlongTableString(table Value, key string) (string, bool) {
	value, ok := youlongTableValue(table, key)
	if !ok {
		return "", false
	}
	switch value.Kind {
	case KindString:
		return value.Str, true
	case KindInt:
		return strconv.FormatInt(int64(value.Int), 10), true
	case KindFloat:
		integer, valid := valueAsInt32(value)
		if valid {
			return strconv.FormatInt(int64(integer), 10), true
		}
	}
	return "", false
}

func youlongTableInt(table Value, key string) (int32, bool) {
	value, ok := youlongTableValue(table, key)
	if !ok {
		return 0, false
	}
	if integer, valid := valueAsInt32(value); valid {
		return integer, true
	}
	if value.Kind != KindString {
		return 0, false
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(value.Str), 10, 32)
	return int32(parsed), err == nil
}

func youlongTableValue(table Value, key string) (Value, bool) {
	if table.Kind != KindTable || key == "" {
		return Value{}, false
	}
	found := false
	var result Value
	for _, pair := range table.Map {
		if pair.Key.Kind != KindString || pair.Key.Str != key {
			continue
		}
		if found {
			return Value{}, false
		}
		result = pair.Value
		found = true
	}
	return result, found
}

func callbackString(args []Value, index int) (string, bool) {
	if index < 0 || index >= len(args) || args[index].Kind != KindString {
		return "", false
	}
	return args[index].Str, true
}

func callbackInt(args []Value, index int) (int32, bool) {
	if index < 0 || index >= len(args) {
		return 0, false
	}
	return valueAsInt32(args[index])
}

func validYoulongDay(value string) bool {
	if len(value) != 8 {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}

func validYoulongKey(value string) bool {
	if value == "" || len(value) > maxYoulongKeyLen {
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

func validYoulongOutcome(value string) bool {
	switch value {
	case "DONE_DAY", "PARTIAL_FAILED", "PARKED_RESUME", "PARKED_BAG", "WAITING_DATA_OUTSIDE":
		return true
	default:
		return false
	}
}

func validYoulongReceiptAction(value string) bool {
	switch value {
	case "TICKETS", "ENTER", "START", "SHOW", "CLAIM", "FINISH", "INSPECT":
		return true
	default:
		return false
	}
}

func validYoulongReceiptStatus(value string) bool {
	switch value {
	case "OK", "ALREADY_DONE", "REJECTED", "UNKNOWN_INTENT", "OUTSIDE", "INSIDE":
		return true
	default:
		return false
	}
}
