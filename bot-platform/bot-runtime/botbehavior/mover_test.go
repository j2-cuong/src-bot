package botbehavior

import (
	"bytes"
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsmove"
	"kiemthe/bot-platform/bot-runtime/gsteam"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

func TestCityMoveWaitsForMountAndRetriesWithoutWalking(t *testing.T) {
	const (
		cityMapID = 24
		selfNPCID = 100
	)
	now := time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	world := gsworld.NewWorld()
	world.Apply(worldPacket(cityMapID, cityMapID))
	world.Apply(currentPlayerPacket(selfNPCID))
	world.Apply(playerNPCPacket(selfNPCID, 2, 1000, 1000))

	config := DefaultConfig()
	mover := NewMover(config, botlog.New("test", "city-mount", false), sender, world, nil, testRandom())
	// Chặng ngắn hơn ngưỡng "xa" vẫn bắt buộc cưỡi vì đang ở thành thị.
	if !mover.GoTo(now, mapdata.Point{X: 1100, Y: 1000}, false) {
		t.Fatal("city move was not planned")
	}
	if got := sender.protocolPackets(gsmove.ProtocolRide); len(got) != 1 ||
		!bytes.Equal(got[0], gsmove.BuildRide(true)) {
		t.Fatalf("packets = %v, want exactly one initial mount request", sender.packets)
	}
	if runs := sender.runPackets(); len(runs) != 0 {
		t.Fatalf("sent %d run packets before mount ACK", len(runs))
	}

	// Timeout không được làm bot chạy bộ. Các tick trong cooldown cũng không được
	// spam lại ITEM_RIDE; hết cooldown mới thử đúng một lần.
	mover.Tick(now.Add(config.MountWait))
	for step := 1; step < 5; step++ {
		mover.Tick(now.Add(config.MountWait + time.Duration(step)*time.Second))
	}
	if got := sender.protocolPackets(gsmove.ProtocolRide); len(got) != 1 {
		t.Fatalf("mount requests during retry cooldown = %d, want 1", len(got))
	}
	if runs := sender.runPackets(); len(runs) != 0 {
		t.Fatalf("sent %d run packets after mount timeout in city", len(runs))
	}

	retryAt := now.Add(config.MountWait + mover.mountRetryDelay())
	mover.Tick(retryAt)
	if got := sender.protocolPackets(gsmove.ProtocolRide); len(got) != 2 {
		t.Fatalf("mount requests after retry cooldown = %d, want 2", len(got))
	}
	if runs := sender.runPackets(); len(runs) != 0 {
		t.Fatalf("sent %d run packets before retried mount ACK", len(runs))
	}

	if !mover.Handle(gsmove.ProtocolRideSync, []byte{gsmove.ProtocolRideSync, 1}) {
		t.Fatal("mount ACK was not handled")
	}
	mover.Tick(retryAt.Add(100 * time.Millisecond))
	if runs := sender.runPackets(); len(runs) != 1 {
		t.Fatalf("sent %d run packets after mount ACK, want 1", len(runs))
	}
}

func TestOutsideCityGoToFallsBackAfterMountTimeout(t *testing.T) {
	const (
		mapID     = 9
		selfNPCID = 100
	)
	now := time.Date(2026, 8, 4, 12, 3, 0, 0, time.UTC)
	sender := &captureSender{}
	world := gsworld.NewWorld()
	world.Apply(worldPacket(mapID, mapID))
	world.Apply(currentPlayerPacket(selfNPCID))
	world.Apply(playerNPCPacket(selfNPCID, 2, 1000, 1000))

	config := DefaultConfig()
	mover := NewMover(config, botlog.New("test", "outside-city-mount", false), sender, world, nil, testRandom())
	if !mover.GoTo(now, mapdata.Point{X: 2000, Y: 1000}, false) {
		t.Fatal("outside-city move was not planned")
	}
	mover.Tick(now.Add(config.MountWait))
	if runs := sender.runPackets(); len(runs) != 1 {
		t.Fatalf("sent %d run packets after optional mount timeout, want 1", len(runs))
	}
}

func TestFollowerDismountsNearLeaderAndUsesHysteresis(t *testing.T) {
	const (
		mapID          = 4
		selfNPCID      = 100
		leaderNPCID    = 200
		leaderPlayerID = 1
	)
	now := time.Date(2026, 8, 4, 12, 5, 0, 0, time.UTC)
	sender := &captureSender{}
	config := DefaultConfig()
	config.FollowSpacing = 0
	bot := New(config, botlog.New("test", "follow-mount", false), sender, nil, nil,
		"follower", 1, false, OrganizationHooks{})

	// Nạp World trước khi vào đội để OnMapChanged không gửi trước một mount request.
	bot.Handle(worldPacket(mapID, mapID), now)
	bot.Handle(currentPlayerPacket(selfNPCID), now)
	bot.Handle(playerNPCPacket(selfNPCID, 2, 1000, 1000), now)
	bot.Handle(playerNPCPacket(leaderNPCID, leaderPlayerID, 1150, 1000), now)
	bot.team.teamID = 1
	bot.team.leaderID = leaderPlayerID
	bot.team.members = []gsteam.Member{{
		PlayerID: leaderPlayerID,
		MapID:    mapID,
		Name:     "Administrator",
		Online:   true,
	}}
	bot.mover.mounted = true

	// Đã idle nhưng đang cưỡi: tới gần đội trưởng vẫn phải chủ động xuống ngựa.
	bot.follower.Tick(now)
	if got := sender.protocolPackets(gsmove.ProtocolRide); len(got) != 1 ||
		!bytes.Equal(got[0], gsmove.BuildRide(false)) {
		t.Fatalf("packets = %v, want one dismount request near leader", sender.packets)
	}
	if bot.mover.Busy() {
		t.Fatal("mover became busy while already near leader")
	}

	// Chưa có ACK cũng không được gửi xuống ngựa lại mỗi FollowRecheck.
	bot.follower.Tick(now.Add(config.FollowRecheck))
	if got := sender.protocolPackets(gsmove.ProtocolRide); len(got) != 1 {
		t.Fatalf("dismount requests before ACK = %d, want 1", len(got))
	}

	// Đội trưởng nhích ra ngoài vòng gần nhưng vẫn trong vòng resume: giữ nguyên
	// trạng thái xuống ngựa, không mount/unmount oscillation.
	bot.Handle(playerNPCPacket(leaderNPCID, leaderPlayerID, 1250, 1000), now.Add(2*time.Second))
	bot.follower.Tick(now.Add(2 * time.Second))
	if got := sender.protocolPackets(gsmove.ProtocolRide); len(got) != 1 {
		t.Fatalf("ride toggles inside hysteresis band = %d, want 1", len(got))
	}
	if runs := sender.runPackets(); len(runs) != 0 {
		t.Fatalf("sent %d run packets inside hysteresis band", len(runs))
	}

	// Ra khỏi vòng resume trong lúc ACK xuống ngựa còn đang chờ: follower không
	// được tin cờ mounted cũ để chạy, cũng không được gửi mount chồng lên dismount.
	bot.Handle(playerNPCPacket(leaderNPCID, leaderPlayerID, 1400, 1000), now.Add(3*time.Second))
	bot.follower.Tick(now.Add(3 * time.Second))
	if got := sender.protocolPackets(gsmove.ProtocolRide); len(got) != 1 {
		t.Fatalf("ride requests while dismount ACK is pending = %d, want 1", len(got))
	}
	if runs := sender.runPackets(); len(runs) != 0 {
		t.Fatalf("sent %d run packets while dismount ACK is pending", len(runs))
	}

	bot.mover.Handle(gsmove.ProtocolRideSync, []byte{gsmove.ProtocolRideSync, 0})
	bot.mover.Tick(now.Add(3050 * time.Millisecond))
	if got := sender.protocolPackets(gsmove.ProtocolRide); len(got) != 2 ||
		!bytes.Equal(got[1], gsmove.BuildRide(true)) {
		t.Fatalf("packets = %v, want mount immediately after dismount ACK", sender.packets)
	}
	if runs := sender.runPackets(); len(runs) != 0 {
		t.Fatalf("sent %d run packets before far-follow mount ACK", len(runs))
	}

	bot.mover.Handle(gsmove.ProtocolRideSync, []byte{gsmove.ProtocolRideSync, 1})
	bot.mover.Tick(now.Add(3100 * time.Millisecond))
	if runs := sender.runPackets(); len(runs) != 1 {
		t.Fatalf("sent %d run packets after far-follow mount ACK, want 1", len(runs))
	}
}
