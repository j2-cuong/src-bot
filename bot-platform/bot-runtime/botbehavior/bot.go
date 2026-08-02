package botbehavior

import (
	"math/rand"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

// Bot ghép các mảnh hành vi lại: theo dõi thế giới, túi đồ, tổ đội, bám theo
// đội trưởng và di chuyển.
//
// Bot chỉ điều phối. Mọi quyết định cụ thể nằm ở TeamState, Follower và Mover,
// còn việc dựng gói nằm ở các package gs*. Nhờ tách như vậy, thêm hành vi mới
// (đánh quái, nhặt đồ, làm nhiệm vụ) không phải đụng vào những phần đã chạy được.
type Bot struct {
	config    Config
	log       *botlog.Logger
	send      Sender
	world     *gsworld.World
	inventory *gsitem.Inventory
	team      *TeamState
	mover     *Mover
	follower  *Follower
	random    *rand.Rand

	role    string
	granter ItemGranter

	lastStats  time.Time
	lastMapID  int32
	seenMapID  bool
	lastDialog time.Time
}

// New tạo bộ hành vi cho một phiên bot đã vào game.
//
// router và granter đều có thể để nil: khi đó bot vẫn đăng nhập, giữ phiên và
// nhận tổ đội bình thường, chỉ mất phần tương ứng.
func New(config Config, log *botlog.Logger, send Sender, router Router, granter ItemGranter, role string, seed int64) *Bot {
	random := rand.New(rand.NewSource(seed))
	world := gsworld.NewWorld()
	inventory := gsitem.NewInventory()
	team := NewTeamState(config, log, send, random)
	mover := NewMover(config, log, send, world, router, random)
	return &Bot{
		config:    config,
		log:       log,
		send:      send,
		role:      role,
		granter:   granter,
		world:     world,
		inventory: inventory,
		team:      team,
		mover:     mover,
		follower:  NewFollower(config, log, send, world, team, inventory, mover, granter, role, random),
		random:    random,
	}
}

// Handle nạp một packet đã tách khung và phân phối cho các thành phần con.
func (b *Bot) Handle(packet gsprotocol.Packet, now time.Time) {
	if b.world.Apply(packet) {
		if packet.Protocol == gsworld.ProtocolSyncWorld {
			b.onWorldSync(now)
		}
		return
	}
	if b.inventory.Apply(packet) {
		return
	}
	if b.team.Handle(packet, now) {
		return
	}
	if b.mover.Handle(packet.Protocol, packet.Payload) {
		return
	}
	if packet.Protocol == gsitem.ProtocolUIScript {
		b.onDialog(packet.Payload, now)
		return
	}
	if packet.Protocol == gsitem.ProtocolUseResult {
		b.log.Debug("USE_ITEM_RESULT", "bytes", len(packet.Payload))
	}
}

// onWorldSync xử lý gói đồng bộ thế giới và phát hiện đổi map.
//
// Chỉ coi là đổi map khi id BẢN MẪU hoặc SubWorldID thực sự khác lần trước:
// server gửi lại gói này cả khi không đổi map, và reset đường đi mỗi lần như
// vậy sẽ khiến bot đứng khựng liên tục.
func (b *Bot) onWorldSync(now time.Time) {
	mapID := b.world.MapTemplateID()
	if b.seenMapID && mapID == b.lastMapID {
		return
	}
	previous := b.lastMapID
	b.lastMapID = mapID
	b.seenMapID = true

	b.log.Event("WORLD_MAP_CHANGED",
		"from_map_id", previous,
		"map_id", mapID,
		"sub_world", b.world.MapIndex(),
		"map", b.world.MapName())
	b.mover.Reset(now, "map_changed")
	b.follower.OnMapChanged(now)
}

// onDialog ghi nhận hộp thoại script server gửi tới và giao cho phần bám theo
// đội trưởng trả lời nếu đó là hộp thoại chọn đồng đội của Càn Khôn Phù.
func (b *Bot) onDialog(payload []byte, now time.Time) {
	script, ok := gsitem.ParseUIScript(payload)
	if !ok {
		b.log.Error("DIALOG_PARSE_FAIL", "bytes", len(payload))
		return
	}
	b.lastDialog = now
	b.log.Event("DIALOG_RECEIVED",
		"ui_id", script.UIID,
		"options", script.OptionNum,
		"parsed_options", len(script.Options),
		"param", script.Param,
		"text", dialogText(script))
	b.log.Debug("DIALOG_RAW", "hex", hexPreview(script.Raw, 96))
	b.follower.HandleDialog(script, now)
}

// Tick chạy một nhịp quyết định. Gọi định kỳ từ vòng lặp đọc packet.
func (b *Bot) Tick(now time.Time) {
	// Đập nhịp tim để GameServer biết chính tiến trình Go đang giữ nhân vật này.
	// Nhịp tim tắt là kênh cấp vật phẩm khoá lại ngay.
	if b.granter != nil && b.role != "" {
		b.granter.MarkOnline(b.role, now)
	}

	b.team.Tick(now)
	if !b.follower.Tick(now) {
		b.mover.Wander(now)
	}
	// Thực thi luôn nằm sau quyết định: dù ai chọn đích, việc đi hết các chặng
	// vẫn do một chỗ duy nhất lo.
	b.mover.Tick(now)

	if now.Sub(b.lastStats) >= time.Minute {
		b.lastStats = now
		legs, stuck, paths, failures, direct, regions := b.mover.Stats()
		teleports, repaths, crossMap, phase := b.follower.Stats()
		b.log.Event("BOT_STATS",
			"map_id", b.world.MapTemplateID(),
			"map", b.world.MapName(),
			"entities", b.world.EntityCount(),
			"items", b.inventory.Count(),
			"in_team", b.team.InTeam(),
			"follow_phase", phase,
			"mounted", b.mover.Mounted(),
			"legs_sent", legs,
			"stuck", stuck,
			"paths", paths,
			"path_failures", failures,
			"direct_runs", direct,
			"repaths", repaths,
			"teleports", teleports,
			"cross_map_tries", crossMap,
			"regions_visited", regions)
	}
}

// Close tắt nhịp tim khi phiên game kết thúc, thu hẹp khoảng thời gian mà một
// yêu cầu cũ còn có thể được GameServer chấp nhận.
func (b *Bot) Close(now time.Time) {
	if b.granter != nil && b.role != "" {
		b.granter.MarkOffline(b.role, now)
	}
}

// World cho phép nơi gọi đọc trạng thái thế giới, phục vụ log và chẩn đoán.
func (b *Bot) World() *gsworld.World {
	return b.world
}

// dialogText trả về dòng văn bản đại diện của hộp thoại, hoặc chuỗi rỗng.
func dialogText(script gsitem.UIScript) string {
	if script.Question != "" {
		return script.Question
	}
	if len(script.Options) > 0 {
		return script.Options[0]
	}
	return ""
}

// hexPreview đổi vài byte đầu thành chuỗi hex để in ra log khi cần đối chiếu
// định dạng với server thật.
func hexPreview(data []byte, limit int) string {
	if len(data) > limit {
		data = data[:limit]
	}
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(data)*2)
	for _, value := range data {
		out = append(out, digits[value>>4], digits[value&0xf])
	}
	return string(out)
}
