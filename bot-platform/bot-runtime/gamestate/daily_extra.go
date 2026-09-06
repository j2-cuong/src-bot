package gamestate

import (
	"encoding/json"
	"strings"
)

// encodeExtraJSON/decodeExtraJSON chuyển cột `extra` JSON của state_daily.
// Giá trị là số nguyên theo key tự do — nơi giữ các key daily cũ của bộ nhớ
// trong mà chưa có cột riêng (boon.*, youlong watermark, ...).

func encodeExtraJSON(values map[string]int32) string {
	if len(values) == 0 {
		return "{}"
	}
	// json.Marshal sắp key theo alphabet → output ổn định giữa các lần ghi.
	data, err := json.Marshal(values)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func decodeExtraJSON(raw string) map[string]int32 {
	values := map[string]int32{}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return values
	}
	if err := json.Unmarshal([]byte(trimmed), &values); err != nil {
		return map[string]int32{}
	}
	if values == nil {
		values = map[string]int32{}
	}
	return values
}
