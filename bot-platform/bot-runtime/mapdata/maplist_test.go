package mapdata

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadNpcTemplateSpotsReadsTemplateAndCoordinates(t *testing.T) {
	settingRoot := t.TempDir()
	mapDirectory := filepath.Join(settingRoot, "map")
	infoDirectory := filepath.Join(mapDirectory, "map_info", "testcity")
	if err := os.MkdirAll(infoDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	mapList := strings.Join([]string{
		"MapName\tTemplateId\tResName\tInfoFile\tMapType",
		"desc\tdesc\tdesc\tdesc\tdesc",
		"Test City\t24\ttestcity\ttestcity\tcity",
		"Test Task Map\t99\ttaskmap\ttaskmap\tfight",
	}, "\n")
	if err := os.WriteFile(filepath.Join(mapDirectory, "maplist.txt"), []byte(mapList), 0o644); err != nil {
		t.Fatal(err)
	}
	columns := make([]string, 16)
	columns[0] = "Xa Phu"
	columns[2] = "2597"
	columns[14] = "54208"
	columns[15] = "114176"
	info := "header\n" + strings.Join(columns, "\t") + "\n"
	if err := os.WriteFile(filepath.Join(infoDirectory, "info.txt"), []byte(info), 0o644); err != nil {
		t.Fatal(err)
	}
	taskInfoDirectory := filepath.Join(mapDirectory, "map_info", "taskmap")
	if err := os.MkdirAll(taskInfoDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	columns[14] = "60000"
	columns[15] = "70000"
	if err := os.WriteFile(filepath.Join(taskInfoDirectory, "info.txt"),
		[]byte("header\n"+strings.Join(columns, "\t")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	spots, err := LoadNpcTemplateSpots(settingRoot, 2597)
	if err != nil {
		t.Fatal(err)
	}
	want := Point{X: 54208, Y: 114176}
	if len(spots[24]) != 1 || spots[24][0] != want {
		t.Fatalf("spots[24] = %+v, want [%+v]", spots[24], want)
	}
	taskWant := Point{X: 60000, Y: 70000}
	if len(spots[99]) != 1 || spots[99][0] != taskWant {
		t.Fatalf("spots[99] = %+v, want non-city point [%+v]", spots[99], taskWant)
	}
}

func TestLoadNpcSpotsSkipsInvalidTemplate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "info.txt")
	columns := make([]string, 16)
	columns[0] = "Not an NPC"
	columns[2] = "invalid"
	columns[14] = "100"
	columns[15] = "200"
	if err := os.WriteFile(path, []byte("header\n"+strings.Join(columns, "\t")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spots, err := LoadNpcSpots(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(spots) != 0 {
		t.Fatalf("spots = %+v, want none", spots)
	}
}
