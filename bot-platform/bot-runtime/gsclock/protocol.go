// Package gsclock implements the authoritative GameServer daytime protocol.
package gsclock

import (
	"errors"
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolRequest  uint8 = gsprotocol.C2SDaytimeReq
	ProtocolResponse uint8 = gsprotocol.S2CDaytimeRes
	PacketSize             = 25
)

var (
	ErrInvalidPacketSize = errors.New("gsclock: invalid daytime packet size")
	ErrInvalidProtocol   = errors.New("gsclock: invalid daytime response protocol")
	ErrTimezoneRequired  = errors.New("gsclock: explicit server timezone is required")
)

// RawDayTime is the six C tm fields carried by tagDayTime.
type RawDayTime struct {
	YearSince1900  int32
	MonthZeroBased int32
	Day            int32
	Hour           int32
	Minute         int32
	Second         int32
}

// BuildRequest returns the complete tagDayTime request buffer. The audited
// server reuses this buffer for its response, so the six integer fields remain
// zero on the wire.
func BuildRequest() []byte {
	packet := make([]byte, PacketSize)
	packet[0] = ProtocolRequest
	return packet
}

// ParseResponse validates and converts a raw s2c_daytime_res packet. The wire
// carries C tm_year and tm_mon, not a normalized calendar year/month.
func ParseResponse(payload []byte, location *time.Location) (time.Time, RawDayTime, error) {
	if len(payload) != PacketSize {
		return time.Time{}, RawDayTime{}, fmt.Errorf("%w: got %d, want %d", ErrInvalidPacketSize, len(payload), PacketSize)
	}
	if payload[0] != ProtocolResponse {
		return time.Time{}, RawDayTime{}, fmt.Errorf("%w: got %d, want %d", ErrInvalidProtocol, payload[0], ProtocolResponse)
	}
	if location == nil {
		return time.Time{}, RawDayTime{}, ErrTimezoneRequired
	}
	raw := RawDayTime{
		YearSince1900:  gsprotocol.I32(payload, 1),
		MonthZeroBased: gsprotocol.I32(payload, 5),
		Day:            gsprotocol.I32(payload, 9),
		Hour:           gsprotocol.I32(payload, 13),
		Minute:         gsprotocol.I32(payload, 17),
		Second:         gsprotocol.I32(payload, 21),
	}
	if err := validateRaw(raw); err != nil {
		return time.Time{}, raw, err
	}
	year := int(raw.YearSince1900) + 1900
	month := time.Month(raw.MonthZeroBased + 1)
	serverTime := time.Date(year, month, int(raw.Day), int(raw.Hour), int(raw.Minute), int(raw.Second), 0, location)
	// Keep this equality check even after the explicit bounds checks. It prevents
	// time.Date normalization from hiding an invalid leap-day or month length.
	if serverTime.Year() != year || serverTime.Month() != month || serverTime.Day() != int(raw.Day) ||
		serverTime.Hour() != int(raw.Hour) || serverTime.Minute() != int(raw.Minute) || serverTime.Second() != int(raw.Second) {
		return time.Time{}, raw, fmt.Errorf("gsclock: invalid normalized daytime %04d-%02d-%02d %02d:%02d:%02d",
			year, month, raw.Day, raw.Hour, raw.Minute, raw.Second)
	}
	return serverTime, raw, nil
}

func validateRaw(raw RawDayTime) error {
	year := raw.YearSince1900 + 1900
	if year < 1970 || year > 2200 {
		return fmt.Errorf("gsclock: year out of range: raw=%d normalized=%d", raw.YearSince1900, year)
	}
	if raw.MonthZeroBased < 0 || raw.MonthZeroBased > 11 {
		return fmt.Errorf("gsclock: month out of range: %d", raw.MonthZeroBased)
	}
	if raw.Day < 1 || raw.Day > 31 {
		return fmt.Errorf("gsclock: day out of range: %d", raw.Day)
	}
	if raw.Hour < 0 || raw.Hour > 23 {
		return fmt.Errorf("gsclock: hour out of range: %d", raw.Hour)
	}
	if raw.Minute < 0 || raw.Minute > 59 {
		return fmt.Errorf("gsclock: minute out of range: %d", raw.Minute)
	}
	if raw.Second < 0 || raw.Second > 59 {
		return fmt.Errorf("gsclock: second out of range: %d", raw.Second)
	}
	return nil
}
