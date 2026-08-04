package botbehavior

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsmove"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

func TestTravelerSeeksNearestStaticDriverSpawnWhenNpcIsNotVisible(t *testing.T) {
	now := time.Date(2026, 8, 4, 4, 0, 0, 0, time.UTC)
	config := DefaultConfig()
	config.EnableMount = false
	sender := &captureSender{}
	world := travelerWorld(24, 56544, 113280)
	mover := NewMover(config, botlog.New("test", "traveler", false), sender, world, nil, testRandom())
	traveler := NewTraveler(config, botlog.New("test", "traveler", false), sender, world, mover)

	traveler.Tick(now)

	runs := sender.runPackets()
	if len(runs) != 1 {
		t.Fatalf("sent %d run packets, want one", len(runs))
	}
	want := gsmove.BuildRun(0, 0, 54208, 114176)
	if !bytes.Equal(runs[0], want) {
		t.Fatalf("run packet = %v, want nearest Xa Phu %v", runs[0], want)
	}
	if traveler.phase != travelToDriver {
		t.Fatalf("phase = %s, want to_driver", traveler.phase.name())
	}
}

func TestTravelerUsesVisibleDriverInsteadOfStaticSpawn(t *testing.T) {
	now := time.Date(2026, 8, 4, 4, 1, 0, 0, time.UTC)
	config := DefaultConfig()
	config.EnableMount = false
	sender := &captureSender{}
	world := travelerWorld(24, 56544, 113280)
	world.Apply(templateNPCPacket(200, standardDriverTemplateID, 56000, 113000))
	mover := NewMover(config, botlog.New("test", "traveler", false), sender, world, nil, testRandom())
	traveler := NewTraveler(config, botlog.New("test", "traveler", false), sender, world, mover)

	traveler.Tick(now)

	runs := sender.runPackets()
	if len(runs) != 1 {
		t.Fatalf("sent %d run packets, want one", len(runs))
	}
	want := gsmove.BuildRun(0, 0, 56000, 113000)
	if !bytes.Equal(runs[0], want) {
		t.Fatalf("run packet = %v, want visible driver %v", runs[0], want)
	}
}

func TestTravelerThrottlesMissingDriverAtStaticSpawn(t *testing.T) {
	now := time.Date(2026, 8, 4, 4, 2, 0, 0, time.UTC)
	config := DefaultConfig()
	config.EnableMount = false
	sender := &captureSender{}
	world := travelerWorld(24, 54238, 114176)
	mover := NewMover(config, botlog.New("test", "traveler", false), sender, world, nil, testRandom())
	traveler := NewTraveler(config, botlog.New("test", "traveler", false), sender, world, mover)

	traveler.Tick(now)
	first := traveler.lastDriverMissingLog
	traveler.Tick(now.Add(time.Second))
	if !traveler.lastDriverMissingLog.Equal(first) {
		t.Fatal("missing-driver diagnostic was not throttled")
	}
	traveler.Tick(now.Add(31 * time.Second))
	if !traveler.lastDriverMissingLog.After(first) {
		t.Fatal("missing-driver diagnostic did not become eligible after throttle interval")
	}
	if len(sender.runPackets()) != 0 {
		t.Fatal("traveler sent movement while already waiting at the driver spawn")
	}
}

func TestNearestOrganizationDriverSpotRejectsUnknownTemplate(t *testing.T) {
	if _, ok := nearestOrganizationDriverSpot(nil, 24, 999, mapdata.Point{}); ok {
		t.Fatal("used Xa Phu coordinates for an unrelated NPC template")
	}
}

func TestNearestOrganizationDriverSpotPrefersLoadedSetting(t *testing.T) {
	loaded := map[int32][]mapdata.Point{24: {{X: 1, Y: 2}}}
	spot, ok := nearestOrganizationDriverSpot(loaded, 24, standardDriverTemplateID, mapdata.Point{})
	if !ok || spot != (mapdata.Point{X: 1, Y: 2}) {
		t.Fatalf("spot = %+v, ok = %v; want the live setting point", spot, ok)
	}
}

func TestFallbackOrganizationDriverSpotsMatchServerSetting(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate traveler test source")
	}
	workspaceRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
	settingRoot := filepath.Join(workspaceRoot, "Sever", "Gameserver", "setting")
	if _, err := os.Stat(mapdata.MapListPath(settingRoot)); err != nil {
		t.Skip("Gameserver setting is not available; runtime uses the fallback table")
	}
	loaded, err := mapdata.LoadNpcTemplateSpots(settingRoot, standardDriverTemplateID)
	if err != nil {
		t.Fatal(err)
	}
	for mapID, fallback := range fallbackOrganizationDriverSpots {
		actual := loaded[mapID]
		if len(actual) != len(fallback) {
			t.Fatalf("map %d has %d fallback points but %d setting points", mapID, len(fallback), len(actual))
		}
		actualSet := make(map[mapdata.Point]bool, len(actual))
		for _, point := range actual {
			actualSet[point] = true
		}
		for _, point := range fallback {
			if !actualSet[point] {
				t.Fatalf("map %d fallback point %+v is absent from Gameserver setting", mapID, point)
			}
		}
	}
}

func travelerWorld(mapID int32, x, y int32) *gsworld.World {
	const selfNPCID = 100
	world := gsworld.NewWorld()
	world.Apply(worldPacket(mapID, mapID))
	world.Apply(currentPlayerPacket(selfNPCID))
	world.Apply(playerNPCPacket(selfNPCID, 1, x, y))
	return world
}

func templateNPCPacket(npcID uint32, templateID uint16, x, y int32) gsprotocol.Packet {
	payload := make([]byte, 46)
	payload[0] = gsworld.ProtocolSyncNpc
	gsprotocol.PutU32(payload, 3, npcID)
	gsprotocol.PutU16(payload, 9, templateID)
	gsprotocol.PutU32(payload, 30, uint32(x)<<6)
	gsprotocol.PutU32(payload, 34, uint32(y)<<6)
	return gsprotocol.Packet{Protocol: gsworld.ProtocolSyncNpc, Payload: payload}
}
