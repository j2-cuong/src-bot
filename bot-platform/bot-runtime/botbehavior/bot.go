package botbehavior

import (
	"math/rand"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/organization"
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
	character *gschar.Tracker
	inventory *gsitem.Inventory
	team      *TeamState
	mover     *Mover
	follower  *Follower
	spreader  *Spreader
	onboarder *Onboarder
	equipper  *Equipper
	traveler  *Traveler
	organizer *Organizer
	crafter   *CraftController
	trader    *ShellTradeController
	daily     *DailyResourceController
	repairer  *RepairController
	forge     *ForgeController
	arbiter   *ItemOperationArbiter
	random    *rand.Rand

	role       string
	granter    ItemGranter
	operations AdminOperations
	limiter    *OperationLimiter

	lastStats      time.Time
	lastMapID      int32
	lastSubWorldID int32
	seenMapID      bool
	lastDialog     time.Time
	npcRequests    map[uint32]time.Time
	itemStationary bool
}

const (
	protocolRequestNpc     uint8 = 73
	protocolNpcRequestFail uint8 = 138
	npcRequestRetry              = 5 * time.Second
	maxNpcRequestsInFlight       = 20
)

// New tạo bộ hành vi cho một phiên bot đã vào game.
//
// router và granter đều có thể để nil: khi đó bot vẫn đăng nhập, giữ phiên và
// nhận tổ đội bình thường, chỉ mất phần tương ứng.
//
// roleCreated cho biết phiên NÀY vừa tạo nhân vật xong. Phần khởi tạo nhân vật
// chạy khi nhân vật CHƯA CÓ MÔN PHÁI, đọc từ gói server chứ không từ cờ này;
// roleCreated chỉ cho phép chạy tiếp trên nhân vật đã có phái, tức khi chuỗi
// khởi tạo đứt giữa chừng ngay trong phiên vừa rồi.
func New(config Config, log *botlog.Logger, send Sender, router Router, granter ItemGranter,
	role string, seed int64, roleCreated bool, organization OrganizationHooks) *Bot {
	return newBot(config, log, send, router, granter, nil, nil, nil, role, seed, roleCreated, organization)
}

// NewWithOperations keeps New backward compatible while allowing the runtime
// to attach the independent bot-only server bridge.
func NewWithOperations(config Config, log *botlog.Logger, send Sender, router Router,
	granter ItemGranter, operations AdminOperations, limiter *OperationLimiter, craftCatalog *CraftCatalog,
	role string, seed int64, roleCreated bool, organization OrganizationHooks) *Bot {
	return newBot(config, log, send, router, granter, operations, limiter, craftCatalog,
		role, seed, roleCreated, organization)
}

func newBot(config Config, log *botlog.Logger, send Sender, router Router, granter ItemGranter,
	operations AdminOperations, limiter *OperationLimiter, craftCatalog *CraftCatalog,
	role string, seed int64, roleCreated bool, organization OrganizationHooks) *Bot {

	random := rand.New(rand.NewSource(seed))
	world := gsworld.NewWorld()
	character := gschar.NewTracker()
	inventory := gsitem.NewInventory()
	team := NewTeamState(config, log, send, random)
	team.SetSelfName(role)
	mover := NewMover(config, log, send, world, router, random)
	traveler := NewTraveler(config, log, send, world, mover)
	arbiter := &ItemOperationArbiter{}
	bot := &Bot{
		config:      config,
		log:         log,
		send:        send,
		role:        role,
		granter:     granter,
		operations:  operations,
		limiter:     limiter,
		world:       world,
		character:   character,
		inventory:   inventory,
		team:        team,
		mover:       mover,
		follower:    NewFollower(config, log, send, world, team, inventory, mover, granter, role, random),
		spreader:    NewSpreader(config, log, world, mover, random),
		onboarder:   NewOnboarder(config, log, send, character, inventory, team, roleCreated),
		equipper:    NewControlledEquipper(config, log, send, character, inventory, arbiter, limiter),
		traveler:    traveler,
		arbiter:     arbiter,
		random:      random,
		npcRequests: make(map[uint32]time.Time),
	}
	if config.EnableCraft || config.EnableShellCraft {
		shopTrigger := NewNPCShopTrigger(log, world, mover, config.MaterialVendorSpots)
		bot.crafter = NewCraftController(log, send, character, inventory, operations, role,
			craftCatalog, arbiter, limiter, shopTrigger)
		equipmentCount := 0
		shellCount := 0
		if config.EnableCraft {
			equipmentCount = config.CraftCount
		}
		if config.EnableShellCraft {
			shellCount = config.ShellCraftCount
		}
		if err := bot.crafter.QueueAutomatic(equipmentCount, config.ShellCraftRecipeID, shellCount); err != nil {
			log.Error("CRAFT_QUEUE_ERROR", "error", err)
			bot.crafter = nil
		}
	}
	if config.EnableShellTrade {
		bot.trader = NewShellTradeController(log, send, world, team, inventory, arbiter, limiter)
	}
	if config.EnableDailyPartyResource {
		bot.daily = NewDailyResourceController(config, log, operations, limiter, team, role)
	}
	if config.EnableRepair {
		bot.repairer = NewRepairController(log, send, inventory, operations, role, arbiter, limiter)
	}
	if config.EnableForge || config.EnableCrystalExchange || config.EnableEnhanceTransfer {
		bot.forge = NewForgeController(ForgeControllerConfig{
			Role:                  role,
			EnableForge:           config.EnableForge,
			EnableCrystalExchange: config.EnableCrystalExchange,
			EnableEnhanceTransfer: config.EnableEnhanceTransfer,
			ActionTimeout:         config.AdminRequestWait,
			RetryDelay:            config.AdminRequestCooldown,
		}, log, send, character, inventory, operations, arbiter, limiter)
	}
	if config.EnableOrganization && organization.Coordinator != nil {
		bot.organizer = NewOrganizer(config, log, send, world, character, team, mover, traveler,
			organization.Coordinator, organization.Cash, role, organization.Generation)
	}
	return bot
}

// OrganizationHooks là các thứ phần tổ chức cần từ bên ngoài phiên.
//
// Gom thành một struct thay vì thêm ba tham số nữa vào New: New đã có tám tham
// số, và ba trong số đó luôn đi cùng nhau.
type OrganizationHooks struct {
	// Coordinator là bộ điều phối dùng chung cho cả tiến trình. nil để tắt.
	Coordinator *organization.Coordinator
	// Cash là kênh xin cấp bạc. nil thì bot chỉ lập được tộc/bang khi đã sẵn tiền.
	Cash CashGranter
	// Generation tăng mỗi lần phiên kết nối lại, để coordinator bỏ được ảnh chụp
	// của phiên đã chết.
	Generation uint64
}

// Handle nạp một packet đã tách khung và phân phối cho các thành phần con.
//
// gschar chạy TRƯỚC và không kết thúc việc phân phối: nó dùng chung protocol 68
// và 78 với gsworld, nên dừng ở thành phần đầu tiên nhận packet sẽ làm hỏng
// theo dõi vị trí.
func (b *Bot) Handle(packet gsprotocol.Packet, now time.Time) {
	b.character.Apply(packet)
	b.handleNpcDiscovery(packet, now)

	if b.world.Apply(packet) {
		if self, known := b.world.Self(); known && self.PlayerID != 0 {
			b.team.SetSelfPlayerID(self.PlayerID)
		}
		if packet.Protocol == gsworld.ProtocolSyncWorld {
			b.onWorldSync(now)
		}
		return
	}
	if b.inventory.Apply(packet) {
		b.equipper.OnInventoryChanged(now)
		return
	}
	if b.team.Handle(packet, now) {
		return
	}
	if b.organizer.Handle(packet, now) {
		return
	}
	if b.mover.Handle(packet.Protocol, packet.Payload) {
		return
	}
	if b.onboarder.Handle(packet, now) {
		return
	}
	itemHandled := b.handleItemPacket(packet, now)
	// Hộp thoại phải đi qua onDialog để các workflow NPC đọc đúng nội dung menu.
	if packet.Protocol == gsitem.ProtocolUIScript {
		b.onDialog(packet.Payload, now)
		return
	}
	if itemHandled {
		return
	}
	// Onboarder được quyền nhận kết quả đổi chỗ vật phẩm TRƯỚC: lúc nó còn chạy
	// thì Equipper phải đứng ngoài, nếu không hai bên cùng nhận một kết quả và
	// cùng tưởng đó là của lệnh mình vừa gửi.
	if b.equipper.Handle(packet, now) {
		return
	}
	if packet.Protocol == gsitem.ProtocolUseResult {
		b.log.Debug("USE_ITEM_RESULT", "bytes", len(packet.Payload))
	}
}

func (b *Bot) handleItemPacket(packet gsprotocol.Packet, now time.Time) bool {
	if packet.Protocol != gsitem.ProtocolUIScript && b.forge != nil && b.forge.Handle(packet, now) {
		return true
	}
	if b.repairer != nil && b.repairer.Handle(packet, now) {
		return true
	}
	if b.crafter != nil && b.crafter.Handle(packet, now) {
		return true
	}
	return b.trader != nil && b.trader.Handle(packet, now)
}

// handleNpcDiscovery mirrors the original client's SyncNpcMin recovery path.
// Mini sync has coordinates but no PlayerID, so following a distant same-map
// team leader requires requesting the corresponding full NPC sync first.
func (b *Bot) handleNpcDiscovery(packet gsprotocol.Packet, now time.Time) {
	switch packet.Protocol {
	case gsworld.ProtocolSyncWorld:
		clear(b.npcRequests)
		return
	case gsworld.ProtocolSyncNpc:
		delete(b.npcRequests, gsprotocol.U32(packet.Payload, 3))
		return
	case protocolNpcRequestFail:
		delete(b.npcRequests, gsprotocol.U32(packet.Payload, 1))
		return
	case gsworld.ProtocolSyncNpcMin, gsworld.ProtocolSyncNpcMin2:
		// Continue below.
	default:
		return
	}

	id := gsprotocol.U32(packet.Payload, 1)
	if id == 0 || id == b.world.SelfID() || b.world.HasFullNpc(id) {
		return
	}
	if last, pending := b.npcRequests[id]; pending && now.Sub(last) < npcRequestRetry {
		return
	}

	inFlight := 0
	for requestID, requestedAt := range b.npcRequests {
		if now.Sub(requestedAt) >= npcRequestRetry {
			delete(b.npcRequests, requestID)
			continue
		}
		inFlight++
	}
	if inFlight >= maxNpcRequestsInFlight {
		return
	}

	b.npcRequests[id] = now
	if err := b.send.Send(buildRequestNpc(id)); err != nil {
		b.log.Error("NPC_FULL_SYNC_REQUEST_FAIL", "npc_id", id, "error", err)
		return
	}
	b.log.Debug("NPC_FULL_SYNC_REQUESTED", "npc_id", id)
}

// buildRequestNpc creates NPC_REQUEST_COMMAND: protocol, NPC id, and two
// reserved DWORD fields. The normal single-client path leaves both reserved.
func buildRequestNpc(id uint32) []byte {
	packet := make([]byte, 13)
	packet[0] = protocolRequestNpc
	gsprotocol.PutU32(packet, 1, id)
	return packet
}

// onWorldSync xử lý gói đồng bộ thế giới và phát hiện đổi map.
//
// Chỉ coi là đổi map khi id BẢN MẪU hoặc SubWorldID thực sự khác lần trước:
// server gửi lại gói này cả khi không đổi map, và reset đường đi mỗi lần như
// vậy sẽ khiến bot đứng khựng liên tục.
func (b *Bot) onWorldSync(now time.Time) {
	mapID := b.world.MapTemplateID()
	subWorldID := b.world.MapIndex()
	if b.seenMapID && mapID == b.lastMapID && subWorldID == b.lastSubWorldID {
		return
	}
	previous := b.lastMapID
	b.lastMapID = mapID
	b.lastSubWorldID = subWorldID
	b.seenMapID = true

	b.log.Event("WORLD_MAP_CHANGED",
		"from_map_id", previous,
		"map_id", mapID,
		"sub_world", subWorldID,
		"map", b.world.MapName())
	b.mover.Reset(now, "map_changed")
	b.follower.OnMapChanged(now)
	b.organizer.OnMapChanged(now)
	// Cả đội cùng dịch chuyển thì server thả tất cả xuống đúng một toạ độ, y như
	// lúc mới tạo nhân vật — phải tản lại.
	b.spreader.OnMapChanged(now)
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
	if b.follower.HandleDialog(script, now) {
		return
	}
	// Xa Phu đứng sau Càn Khôn Phù nhưng trước phần khởi tạo nhân vật: hai bên
	// chỉ nhận hộp thoại khi đang thực sự chờ đúng nó, nên thứ tự ở đây chỉ
	// quyết định ai được hỏi trước chứ không ai nhận nhầm của ai.
	if b.traveler.HandleDialog(script, now) {
		return
	}
	b.onboarder.HandleDialog(script, now)
}

// Tick chạy một nhịp quyết định. Gọi định kỳ từ vòng lặp đọc packet.
func (b *Bot) Tick(now time.Time) {
	// Đập nhịp tim để GameServer biết chính tiến trình Go đang giữ nhân vật này.
	// Nhịp tim tắt là kênh cấp vật phẩm khoá lại ngay.
	if b.granter != nil && b.role != "" {
		b.granter.MarkOnline(b.role, now)
	}
	if b.operations != nil && b.role != "" {
		b.operations.MarkOnline(b.role, now)
	}
	watchdogThreshold := 3 * b.config.AdminRequestWait
	if watchdogThreshold <= 0 {
		watchdogThreshold = 90 * time.Second
	}
	b.arbiter.WarnIfOverdue(b.log, now, watchdogThreshold)

	b.team.Tick(now)
	// Khởi tạo nhân vật chạy trước và giành quyền tuyệt đối: hộp thoại script
	// khoá thao tác nhân vật, nên đi lang thang giữa chừng vừa vô ích vừa làm
	// rối chuỗi hộp thoại. Nó chỉ chạy ở phiên vừa tạo nhân vật và chỉ kéo dài
	// vài chục giây.
	if b.onboarder.Tick(now) {
		b.mover.Tick(now)
		return
	}
	// Nghi thức lập tộc/bang đứng trên bám theo và đi lang thang. Chỉ NGƯỜI CHỦ
	// TRÌ mới bị giữ quyền di chuyển ở đây; những người tham gia còn lại vẫn đi
	// qua Follower để dùng Càn Khôn Phù bám theo đội trưởng như thường lệ.
	if b.organizer.Tick(now) {
		b.mover.Tick(now)
		return
	}
	// Khi đang tham gia nghi thức nhưng không phải người chủ trì, vẫn cho
	// Follower đưa nhân vật tới đội trưởng; tạm hoãn mọi workflow vật phẩm để
	// không tranh trạng thái với bước giải tán/lập lại PT của Tộc/Bang.
	organizationActive := b.organizer.Active()
	if !organizationActive {
		if b.daily != nil {
			b.daily.Tick(now)
		}
		if b.tickItemWorkflows(now) {
			b.mover.Tick(now)
			return
		}
		b.itemStationary = false
		// Equipper phải đứng sau ForgeController để món mới yếu cường hóa không
		// được mặc thẳng, bỏ qua luồng chuyển trực tiếp đã khóa theo old/new ID.
		b.equipper.Tick(now)
	}

	// Không bám theo ai thì việc đầu tiên là đứng vào chỗ của mình, rồi mới tới
	// chuyện đi lang thang. Lúc đang bám theo đội trưởng thì bỏ qua: Follower đã
	// tự giãn hàng ngang bằng FollowSpacing, tản thêm chỉ kéo bot ra khỏi đội.
	if !b.follower.Tick(now) && !b.spreader.Tick(now) {
		b.mover.Wander(now)
	}
	// Thực thi luôn nằm sau quyết định: dù ai chọn đích, việc đi hết các chặng
	// vẫn do một chỗ duy nhất lo.
	b.mover.Tick(now)

	if now.Sub(b.lastStats) >= time.Minute {
		b.lastStats = now
		legs, stuck, paths, failures, direct, regions := b.mover.Stats()
		teleports, repaths, recalls, phase := b.follower.Stats()
		equipped, equipRejected := b.equipper.Stats()
		character := b.character.State()
		b.log.Event("BOT_STATS",
			"map_id", b.world.MapTemplateID(),
			"map", b.world.MapName(),
			"entities", b.world.EntityCount(),
			"items", b.inventory.Count(),
			"in_team", b.team.InTeam(),
			"faction", character.Faction,
			"route", character.Route,
			"level", character.Level,
			"equipped", equipped,
			"equip_rejected", equipRejected,
			"onboard_phase", b.onboarder.Phase(),
			"spread_moves", b.spreader.Moves(),
			"follow_phase", phase,
			"org_active", b.organizer.Active(),
			"org_state", b.organizer.State(),
			"travel_phase", b.traveler.Phase(),
			"mounted", b.mover.Mounted(),
			"legs_sent", legs,
			"stuck", stuck,
			"paths", paths,
			"path_failures", failures,
			"direct_runs", direct,
			"repaths", repaths,
			"teleports", teleports,
			"recalls", recalls,
			"regions_visited", regions)
	}
}

// tickItemWorkflows chạy tối đa một workflow giữ túi đồ. Forge được hỏi trước
// auto-equip để bảo toàn cường hóa; các luồng còn lại dừng đường đi cũ trong
// lúc chờ GeneralProcess/kết quả vật phẩm.
func (b *Bot) tickItemWorkflows(now time.Time) bool {
	if b.forge != nil && b.forge.Active() {
		b.holdStillForItems(now, "forge")
		b.forge.Tick(now)
		return true
	}
	if b.repairer != nil && b.repairer.Active() {
		b.holdStillForItems(now, "repair")
		b.repairer.Tick(now)
		return true
	}
	if b.crafter != nil && b.crafter.Active() {
		b.holdStillForItems(now, "craft")
		b.crafter.Tick(now)
		return true
	}
	if b.trader != nil && b.trader.Active() {
		b.holdStillForItems(now, "shell_trade")
		b.trader.Tick(now)
		return true
	}

	if b.forge != nil {
		b.forge.Tick(now)
		if b.forge.Active() {
			b.holdStillForItems(now, "forge")
			return true
		}
	}
	if b.repairer != nil && b.repairer.Tick(now) {
		b.holdStillForItems(now, "repair")
		return true
	}
	if b.crafter != nil && b.crafter.Tick(now) {
		b.holdStillForItems(now, "craft")
		return true
	}
	if b.trader != nil && b.trader.Tick(now) {
		b.holdStillForItems(now, "shell_trade")
		return true
	}
	return false
}

func (b *Bot) holdStillForItems(now time.Time, owner string) {
	if b.itemStationary {
		return
	}
	b.itemStationary = true
	b.mover.Reset(now, "item_workflow_"+owner)
}

// Close tắt nhịp tim khi phiên game kết thúc, thu hẹp khoảng thời gian mà một
// yêu cầu cũ còn có thể được GameServer chấp nhận.
func (b *Bot) Close(now time.Time) {
	if b.granter != nil && b.role != "" {
		b.granter.MarkOffline(b.role, now)
	}
	if b.operations != nil && b.role != "" {
		b.operations.MarkOffline(b.role, now)
	}
	b.organizer.Close()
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
