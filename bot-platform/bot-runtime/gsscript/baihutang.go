package gsscript

import (
	"fmt"
	"strconv"
)

func BuildBaiHuTangRegister() ([]byte, error) {
	return BuildCall(Table(Str("BotBaiHuTangCmd"), Str("REGISTER")))
}

type BaiHuTangCallback struct {
	Action, Status string
	MapID          int32
}

func ParseBaiHuTangCallback(event CallbackEvent) (BaiHuTangCallback, bool, error) {
	if event.callback.Name != "BotBaiHuTang:Receipt" {
		return BaiHuTangCallback{}, false, nil
	}
	if len(event.callback.Args) != 3 {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD receipt")
	}
	a, ok := callbackString(event.callback.Args, 0)
	if !ok || a != "REGISTER" {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD action")
	}
	s, ok := callbackString(event.callback.Args, 1)
	if !ok || s == "" {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD status")
	}
	m, ok := callbackInt(event.callback.Args, 2)
	if !ok || m < 0 {
		return BaiHuTangCallback{}, true, fmt.Errorf("gsscript: invalid BHD map")
	}
	_ = strconv.Itoa(int(m))
	return BaiHuTangCallback{Action: a, Status: s, MapID: m}, true, nil
}
