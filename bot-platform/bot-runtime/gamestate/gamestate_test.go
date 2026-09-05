package gamestate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseINIWebjxDatabase(t *testing.T) {
	content := "[GameServer]\r\nServerID=1\r\n" +
		"[WebjxDatabase]\r\nServer=127.0.0.1\r\nPort=3306\r\nUserName=root\r\nPassword=1234\r\nDatabase=jxaccount\r\n"
	path := filepath.Join(t.TempDir(), "GS1servercfg.ini")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := ReadSourceConfig(path)
	if err != nil {
		t.Fatalf("ReadSourceConfig: %v", err)
	}
	if config.Server != "127.0.0.1" || config.Port != 3306 || config.UserName != "root" ||
		config.Password != "1234" || config.Database != "jxaccount" {
		t.Fatalf("unexpected config: %+v", config)
	}
	if config.SourcePath != path {
		t.Fatalf("source path not preserved: %q", config.SourcePath)
	}
}

func TestReadSourceConfigMissingSection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.ini")
	if err := os.WriteFile(path, []byte("[GameServer]\nPort=6041\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSourceConfig(path); err == nil {
		t.Fatal("expected error for missing [WebjxDatabase]")
	}
}

func TestNextActivitiesDaily(t *testing.T) {
	store := &Store{activities: []ActivityRuleRow{{
		Activity: "TONG_KIM", OccurrenceID: "morning", Enabled: true, Priority: 120,
		Days: []string{"DAILY"}, StartTime: "10:50", DurationMinutes: 55,
		PartyRequired: true, TravelMode: "onfoot",
	}}}
	loc := time.FixedZone("Asia/Bangkok", 7*3600)
	now := time.Date(2026, 9, 5, 9, 0, 0, 0, loc)
	upcoming := store.NextActivities(now, 4*time.Hour)
	if len(upcoming) != 1 {
		t.Fatalf("expected 1 upcoming, got %d", len(upcoming))
	}
	got := upcoming[0]
	if got.StartsAt.Hour() != 10 || got.StartsAt.Minute() != 50 {
		t.Fatalf("unexpected start: %s", got.StartsAt)
	}
	if !got.EndsAt.After(got.StartsAt) {
		t.Fatalf("endsAt must be after startsAt")
	}

	// Ngay trong cửa sổ hoạt động: vẫn trả về (đang chạy).
	now = time.Date(2026, 9, 5, 11, 0, 0, 0, loc)
	upcoming = store.NextActivities(now, 30*time.Minute)
	if len(upcoming) != 1 {
		t.Fatalf("expected active occurrence returned, got %d", len(upcoming))
	}
}

func TestNextActivitiesRespectsDisabledAndDay(t *testing.T) {
	store := &Store{activities: []ActivityRuleRow{
		{Activity: "SIEGE", OccurrenceID: "thursday-20", Enabled: false, StartTime: "20:00", DurationMinutes: 120, Days: []string{"THU"}},
		{Activity: "TERRITORY", OccurrenceID: "weekend-20", Enabled: true, StartTime: "20:00", DurationMinutes: 120, Days: []string{"SAT", "SUN"}},
	}}
	// 2026-09-05 là thứ Bảy.
	loc := time.FixedZone("Asia/Bangkok", 7*3600)
	now := time.Date(2026, 9, 5, 9, 0, 0, 0, loc)
	upcoming := store.NextActivities(now, 24*time.Hour)
	if len(upcoming) != 1 || upcoming[0].Row.Activity != "TERRITORY" {
		t.Fatalf("expected only TERRITORY (disabled SIEGE dropped, SAT matches), got %+v", upcoming)
	}
}

func TestBuildDedupKey(t *testing.T) {
	if got := buildDedupKey("Role ", "faction", ""); got != "role:faction" {
		t.Fatalf("unexpected key %q", got)
	}
	if got := buildDedupKey("Role", "signet", "v1"); got != "role:signet:v1" {
		t.Fatalf("unexpected key %q", got)
	}
}

func TestExtraJSONRoundTrip(t *testing.T) {
	values := map[string]int32{"boon.blessing": 3, "youlong.credited": 12}
	encoded := encodeExtraJSON(values)
	decoded := decodeExtraJSON(encoded)
	if len(decoded) != 2 || decoded["boon.blessing"] != 3 || decoded["youlong.credited"] != 12 {
		t.Fatalf("round trip mismatch: %q -> %+v", encoded, decoded)
	}
	if decodeExtraJSON("") == nil || decodeExtraJSON("null") == nil {
		t.Fatal("empty/null must decode to empty map, never nil")
	}
	if key := jsonEscapeKey(`a"b\c`); key != `"a\"b\\c"` {
		t.Fatalf("unexpected escaped key %q", key)
	}
}

func TestPermanentColumnValid(t *testing.T) {
	if !permanentColumnValid("signet_done") || permanentColumnValid("DROP TABLE") {
		t.Fatal("column whitelist broken")
	}
	if !dailyBoolValid("craft_done") || dailyBoolValid("extra") {
		t.Fatal("daily bool whitelist broken")
	}
	if !dailyIntValid("youlong_done") || dailyIntValid("extra") {
		t.Fatal("daily int whitelist broken")
	}
	if !hourlyColumnValid("last_enhance_at") || hourlyColumnValid("role_name") {
		t.Fatal("hourly whitelist broken")
	}
}

func TestConfigNormalize(t *testing.T) {
	config := Config{}.normalize()
	if config.Schema != DefaultSchema || config.NameserverDatabase != DefaultNameserverDatabase {
		t.Fatalf("normalize defaults broken: %+v", config)
	}
}
