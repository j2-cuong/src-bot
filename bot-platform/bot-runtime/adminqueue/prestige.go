package adminqueue

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

func DuLongReputeRequestID(role, period string, level, camp, class uint8) string {
	semantic := strings.ToLower(strings.TrimSpace(role)) + "\x00" + period + "\x00" +
		fmt.Sprintf("%d:%d:%d", level, camp, class)
	digest := sha256.Sum256([]byte(semantic))
	return "p8p-" + hex.EncodeToString(digest[:16])
}

func validMaintenancePeriodKey(period string) bool {
	if len(period) != len("20060102-15") || period[8] != '-' {
		return false
	}
	for index, value := range []byte(period) {
		if index == 8 {
			continue
		}
		if value < '0' || value > '9' {
			return false
		}
	}
	parsed, err := time.Parse("20060102-15", period)
	return err == nil && parsed.Format("20060102-15") == period && parsed.Hour()%3 == 0
}

func (q *Queue) RequestDuLongReputeConvert(role, period string, tokenLevel, camp, class uint8,
	generation uint64, now time.Time) (string, error) {

	requestID := DuLongReputeRequestID(role, period, tokenLevel, camp, class)
	result, err := q.RequestDuLongReputeConvertWithID(requestID, role, period, tokenLevel, camp, class,
		generation, now)
	if err != nil {
		return requestID, err
	}
	return result, nil
}

func (q *Queue) RequestDuLongReputeConvertWithID(requestID, role, period string,
	tokenLevel, camp, class uint8, generation uint64, now time.Time) (string, error) {

	if validateRole(role) != nil || !validMaintenancePeriodKey(period) || tokenLevel < 1 || tokenLevel > 9 ||
		camp == 0 || class == 0 || generation == 0 || generation > 9007199254740991 {
		return "", fmt.Errorf("invalid Du Long reputation conversion request")
	}
	expectedID := DuLongReputeRequestID(role, period, tokenLevel, camp, class)
	if requestID != expectedID {
		return "", fmt.Errorf("Du Long reputation request id does not match semantic key")
	}
	return q.requestWithID(requestID, role, OpDuLongReputeConvert, now,
		period, tokenLevel, camp, class, generation)
}
