package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsequip"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// Equipper giữ cho nhân vật luôn mặc bộ đồ tốt nhất mà cấp hiện tại cho phép.
//
// Đây là phần KHÁC HẲN với việc mặc đồ trong Onboarder, và tách ra là có lý do:
//
//   - Onboarder chạy MỘT LẦN lúc tạo nhân vật, mặc đúng bộ đồ hỗ trợ mà Túi Tân
//     Thủ vừa cho. Nó là một chuỗi thao tác có thứ tự, xong là thôi.
//   - Equipper chạy MÃI. Nhân vật lên cấp thì mốc trang bị mở ra theo: bộ 4x
//     mặc được ở cấp 40 sẽ bị bộ 5x, rồi 8x thay thế khi tới cấp. Không có phần
//     này thì bot mặc bộ đồ đầu đời cho tới lúc ngừng chạy.
//
// Trang bị thường được xếp theo YÊU CẦU CẤP đọc từ setting của server. Riêng
// ngựa xếp theo ItemValue vì tài phú mới phân biệt đúng các ngựa cùng Level=4.
// Bot không cộng toàn bộ chỉ số vì còn phụ thuộc cường hoá, ngọc và bộ.
type Equipper struct {
	config       Config
	log          *botlog.Logger
	send         Sender
	character    *gschar.Tracker
	inventory    *gsitem.Inventory
	arbiter      *ItemOperationArbiter
	limiter      *OperationLimiter
	craftCatalog *CraftCatalog

	nextScan  time.Time
	lastLevel byte
	started   bool

	// waiting là món đang chờ server trả kết quả. Mỗi lần chỉ một món: c2s_switchitem
	// định danh vật phẩm bằng VỊ TRÍ Ô, mà một lệnh thành công làm xáo trộn vị
	// trí của cả ô nguồn lẫn ô đích. Gửi chồng nhau là chỉ vào ô sai.
	waiting     bool
	waitingID   uint32
	waitingSlot uint8
	waitingSent time.Time

	// inventoryDirty đánh thức vòng quét khi vật phẩm đến muộn. Các gói sync của
	// một đợt cấp đồ đến rời nhau, nên chờ AutoEquipDelay kể từ gói cuối cùng để
	// không quyết định trên một ảnh túi mới đồng bộ được một nửa.
	inventoryDirty   bool
	inventoryChanged time.Time

	// retryAt chặn tạm từng món sau lỗi hoặc sau khi server đã báo thành công mà
	// s2c_syncitem chưa kịp phản ánh vị trí mới. Không được gửi lại trên ảnh túi
	// cũ: ô nguồn lúc đó có thể đã chứa món bị thay ra và lệnh lặp sẽ mặc ngược.
	retryAt         map[uint32]time.Time
	failures        map[uint32]int
	pendingSlot     map[uint8]pendingEquipSync
	qualityRejected map[uint32]struct{}

	equipped int
	rejected int
}

// genreRank xếp hạng độ quý của trang bị, chỉ dùng để phân định khi hai món đòi
// CÙNG một cấp. KE_ITEM_GENRE: 1 thường/lam, 2 tím, 3 hoàng kim, 4 xanh.
var genreRank = map[uint8]int{
	gsitem.GenreEquipGeneral: 0,
	gsitem.GenreEquipPurple:  1,
	gsitem.GenreEquipGold:    2,
	gsitem.GenreEquipGreen:   3,
}

// candidate là một món đang xét cho một ô trang bị, kèm điểm để so sánh.
type candidate struct {
	item          gsitem.Item
	score         [4]int64
	requiredLevel uint8
	itemValue     uint32
	known         bool
}

// pendingEquipSync giữ cả ô trang bị sau một kết quả thành công. Chặn theo item
// id là chưa đủ: trên ảnh túi cũ, món tốt thứ hai cùng ô vẫn có thể bị chọn và
// đổi ngược món server vừa mặc nhưng chưa kịp sync về.
type pendingEquipSync struct {
	itemID uint32
	until  time.Time
}

// better cho biết món này có hơn hẳn món kia không.
//
// So sánh CHẶT: bằng điểm thì giữ nguyên món đang mặc. Nếu cho phép hoán đổi khi
// bằng điểm, hai món giống hệt nhau sẽ đổi chỗ cho nhau mãi mãi, mỗi vòng một
// gói tin gửi lên GameServer.
func (c candidate) better(other candidate) bool {
	for index := range c.score {
		if c.score[index] != other.score[index] {
			return c.score[index] > other.score[index]
		}
	}
	return false
}

// NewEquipper tạo bộ giữ trang bị.
func NewEquipper(config Config, log *botlog.Logger, send Sender,
	character *gschar.Tracker, inventory *gsitem.Inventory) *Equipper {
	return NewControlledEquipper(config, log, send, character, inventory, nil, nil)
}

// NewControlledEquipper shares the inventory lane and process-wide action
// budget with the other item workflows.
func NewControlledEquipper(config Config, log *botlog.Logger, send Sender,
	character *gschar.Tracker, inventory *gsitem.Inventory, arbiter *ItemOperationArbiter,
	limiter *OperationLimiter) *Equipper {

	return &Equipper{
		config:          config,
		log:             log,
		send:            send,
		character:       character,
		inventory:       inventory,
		arbiter:         arbiter,
		limiter:         limiter,
		retryAt:         make(map[uint32]time.Time),
		failures:        make(map[uint32]int),
		pendingSlot:     make(map[uint8]pendingEquipSync),
		qualityRejected: make(map[uint32]struct{}),
	}
}

func (e *Equipper) SetCraftCatalog(catalog *CraftCatalog) {
	if e != nil {
		e.craftCatalog = catalog
	}
}

// OnInventoryChanged báo rằng ảnh túi vừa đổi. Equipper không xử lý ngay trong
// Handle để một đợt AddItem/switch gồm nhiều gói có thời gian đồng bộ xong.
func (e *Equipper) OnInventoryChanged(now time.Time) {
	if e == nil {
		return
	}
	e.inventoryDirty = true
	e.inventoryChanged = now
}

// Handle nhận kết quả của lệnh mặc đồ. Trả về true khi gói này thuộc về Equipper.
func (e *Equipper) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if e == nil || !e.waiting {
		return false
	}
	switch packet.Protocol {
	case gsitem.ProtocolSwitchResult:
		result, ok := gsitem.ParseSwitchResult(packet.Payload)
		if !ok {
			return false
		}
		if result.Success {
			// Some server builds acknowledge the switch without sending a follow-up
			// item sync. Reconcile the two slots before the next scan.
			e.inventory.ApplyEquipResult(result, e.waitingID)
		}
		e.finish(now, result.Success, "server_result")
		return true
	case gsitem.ProtocolSwitchEnd:
		// Server luôn gửi gói "đã xử lý xong" này, còn s2c_switchitem thì không:
		// hai nhánh thoát sớm của c2sSwitchItem bỏ qua nó. Nhận 141 mà chưa thấy
		// 126 nghĩa là lệnh đã trượt.
		e.finish(now, false, "no_result")
		return true
	}
	return false
}

// Active reports an equip request already sent to the server. A dirty
// inventory alone is only queued work and must not interrupt PK/activity maps.
func (e *Equipper) Active() bool {
	return e != nil && e.waiting
}

func (e *Equipper) Queued() bool {
	return e != nil && e.inventoryDirty
}

func (e *Equipper) NextEligibleAt(now time.Time) (time.Time, bool) {
	if e == nil || e.waiting {
		return time.Time{}, false
	}
	if e.inventoryDirty {
		next := e.inventoryChanged.Add(e.config.AutoEquipDelay)
		if now.Before(next) {
			return next, true
		}
		return time.Time{}, false
	}
	if e.character != nil {
		state := e.character.State()
		if state.HasLevel && state.Level != e.lastLevel {
			return time.Time{}, false
		}
	}
	if !e.nextScan.IsZero() && now.Before(e.nextScan) {
		return e.nextScan, true
	}
	return time.Time{}, false
}

// Tick rà lại túi đồ theo chu kỳ và mặc món tốt hơn nếu có.
func (e *Equipper) Tick(now time.Time) {
	e.tick(now, nil)
}

func (e *Equipper) TickCombatSlots(now time.Time, slots []uint8) {
	allowed := make(map[uint8]bool, len(slots))
	for _, slot := range slots {
		allowed[slot] = true
	}
	e.tick(now, allowed)
}

func (e *Equipper) tick(now time.Time, allowedSlots map[uint8]bool) {
	if e == nil {
		return
	}
	if e.waiting {
		if now.Sub(e.waitingSent) < e.config.AutoEquipTimeout {
			return
		}
		e.finish(now, false, "timeout")
		return
	}
	if e.inventoryDirty {
		if now.Sub(e.inventoryChanged) < e.config.AutoEquipDelay {
			return
		}
		e.inventoryDirty = false
		e.nextScan = time.Time{}
	}

	state := e.character.State()
	if !state.HasLevel {
		return // chưa biết cấp thì chưa so được điều kiện mặc
	}
	// Lên cấp có thể làm những món từng bị từ chối mặc được. Rà lại ngay thay vì
	// đợi hết chu kỳ, đồng thời xoá backoff để cho chúng cơ hội mới.
	if state.Level != e.lastLevel {
		if e.started {
			e.log.Event("EQUIP_LEVEL_CHANGED", "from", e.lastLevel, "to", state.Level)
		}
		e.lastLevel = state.Level
		e.started = true
		clear(e.retryAt)
		clear(e.failures)
		e.nextScan = time.Time{}
	}
	if now.Before(e.nextScan) {
		return
	}
	e.nextScan = now.Add(e.config.AutoEquipInterval)
	e.scan(now, state, allowedSlots)
}

// scan tìm ô trang bị đầu tiên có món tốt hơn trong túi và gửi lệnh mặc.
//
// Mỗi nhịp chỉ xử lý MỘT ô: lệnh mặc làm đổi vị trí ô của cả hai món liên quan,
// nên mọi tính toán dựa trên ảnh chụp túi cũ đều hết hiệu lực ngay sau đó.
func (e *Equipper) scan(now time.Time, state gschar.State, allowedSlots map[uint8]bool) {
	who := characterFor(state)
	snapshot := e.inventory.Snapshot()
	e.pruneItemState(snapshot)

	worn := make(map[uint8]candidate)
	best := make(map[uint8]candidate)
	var earliestRetry time.Time

	// Mở khoá ô ngay khi inventory xác nhận đúng món đã nằm trên người. Nếu gói
	// sync bị mất, timeout vẫn mở khoá để vòng tự chữa được phép gửi lại.
	for slot, pending := range e.pendingSlot {
		confirmed := false
		for _, item := range snapshot {
			if item.ID == pending.itemID && item.Room == gsitem.RoomEquip && item.X == slot {
				confirmed = true
				break
			}
		}
		if confirmed || !now.Before(pending.until) {
			delete(e.pendingSlot, slot)
			if confirmed {
				delete(e.retryAt, pending.itemID)
			}
			continue
		}
		if earliestRetry.IsZero() || pending.until.Before(earliestRetry) {
			earliestRetry = pending.until
		}
	}

	for _, item := range snapshot {
		if !gsitem.IsEquipGenre(item.Template.Genre) {
			continue
		}
		slot, ok := gsitem.EquipSlot(item.Template.Detail)
		if !ok {
			continue
		}
		if allowedSlots != nil && !allowedSlots[slot] {
			continue
		}
		switch {
		case item.Room == gsitem.RoomEquip:
			// Ô X của phòng trang bị chính là số hiệu ô, tin theo server chứ
			// không suy lại từ DetailType.
			worn[item.X] = scoreCandidate(item, who)
		case gsitem.IsBagRoom(item.Room):
			if !exactWeaponAllowed(item, who) {
				continue
			}
			if allowed, reason := craftedEquipmentAllowed(item, e.craftCatalog); !allowed {
				if _, logged := e.qualityRejected[item.ID]; !logged {
					e.qualityRejected[item.ID] = struct{}{}
					e.log.Event("EQUIP_CRAFTED_SKIPPED", "item_id", item.ID,
						"reason", reason, "genre", item.Template.Genre,
						"detail", item.Template.Detail,
						"particular", item.Template.Particular,
						"level", item.Template.Level)
				}
				continue
			}
			if _, pending := e.pendingSlot[slot]; pending {
				continue
			}
			if retry, seen := e.retryAt[item.ID]; seen && now.Before(retry) {
				if earliestRetry.IsZero() || retry.Before(earliestRetry) {
					earliestRetry = retry
				}
				continue
			}
			delete(e.retryAt, item.ID)
			entry := scoreCandidate(item, who)
			if !entry.usable() {
				continue
			}
			if current, exists := best[slot]; exists && !entry.better(current) {
				continue
			}
			best[slot] = entry
		}
	}

	for _, target := range slotOrder {
		entry, has := best[target]
		if !has {
			continue
		}
		current, occupied := worn[target]
		if occupied {
			// Món chưa có trong bảng setting thì không có cơ sở nào để nói nó
			// hơn món đang mặc. Đừng cởi đồ tốt ra vì một dấu hỏi.
			if !entry.known || !entry.better(current) {
				continue
			}
			// A lower enhancement needs the private transfer workflow. Equipper
			// must never bypass it when the feature is disabled or rejected.
			if entry.item.Enhance < current.item.Enhance {
				continue
			}
		}
		// Ô trống thì món lạ vẫn đáng mặc: không biết yêu cầu của nó không có
		// nghĩa là không mặc được, mà mặc hụt cũng chỉ tốn đúng một gói.
		e.equip(now, entry, current, occupied, target)
		return
	}
	// Tick đã đặt lịch quét định kỳ trước khi vào scan. Nếu một món đang backoff
	// ngắn hơn chu kỳ đó thì giữ đúng mốc thử lại, không bỏ quên nó thêm 60 giây.
	if !earliestRetry.IsZero() && earliestRetry.Before(e.nextScan) {
		e.nextScan = earliestRetry
	}
}

func (e *Equipper) pruneItemState(snapshot []gsitem.Item) {
	if len(e.retryAt) == 0 && len(e.failures) == 0 && len(e.qualityRejected) == 0 {
		return
	}
	present := make(map[uint32]struct{}, len(snapshot))
	for _, item := range snapshot {
		present[item.ID] = struct{}{}
	}
	for itemID := range e.retryAt {
		if _, exists := present[itemID]; !exists {
			delete(e.retryAt, itemID)
		}
	}
	for itemID := range e.failures {
		if _, exists := present[itemID]; !exists {
			delete(e.failures, itemID)
		}
	}
	for itemID := range e.qualityRejected {
		if _, exists := present[itemID]; !exists {
			delete(e.qualityRejected, itemID)
		}
	}
}

// usable loại sớm những món chắc chắn không mặc được ở trạng thái hiện tại.
func (c candidate) usable() bool { return c.score[0] >= 0 }

// characterFor đổi trạng thái nhân vật sang dạng gsequip dùng để đối chiếu điều
// kiện mặc. Ngũ hành không có trong gói nào của server mà suy ra từ môn phái.
func characterFor(state gschar.State) gsequip.Character {
	who := gsequip.Character{
		Level:   state.Level,
		Sex:     state.Sex,
		Faction: state.Faction,
		Route:   state.Route,
	}
	if faction, ok := gsfaction.Get(state.Faction); ok {
		who.Series = faction.Series
		if route, found := faction.Route(state.Route); found {
			who.WeaponCategory = route.WeaponCategory
		}
	}
	return who
}

func craftedEquipmentAllowed(item gsitem.Item, catalog *CraftCatalog) (bool, string) {
	if catalog != nil && catalog.IsCraftProduct(item.Template, item.Series) &&
		!item.HasSyncFields(gsitem.SyncCustom) {
		return false, "maker_sync_incomplete"
	}
	if item.CustomType != gsitem.CustomTypeMaker {
		return true, ""
	}
	if catalog == nil || !catalog.IsOrangeFourPercentProduct(item.Template, item.Series) {
		return false, "not_f8_orange_4_percent"
	}
	if !gsitem.IsWeaponDetail(item.Template.Detail) {
		return true, ""
	}
	return true, ""
}

func exactWeaponAllowed(item gsitem.Item, who gsequip.Character) bool {
	if !gsitem.IsWeaponDetail(item.Template.Detail) {
		return true
	}
	requirement, known := gsequip.Lookup(item.Template.Genre, item.Template.Detail,
		item.Template.Particular, item.Template.Level)
	return known && requirement.WeaponCategory != 0 && who.WeaponCategory != 0 &&
		requirement.WeaponCategory == who.WeaponCategory
}

// scoreCandidate chấm điểm một món. Trang bị thường ưu tiên yêu cầu cấp, độ quý
// và bậc đồ. Riêng ngựa ưu tiên ItemValue vì nhiều ngựa cùng bậc nhưng tài phú
// chênh nhau hàng trăm triệu.
//
// Điểm -1 ở vị trí đầu nghĩa là nhân vật KHÔNG mặc được món này.
//
// Hàm cấp package chứ không phải method: Onboarder cũng cần đúng thang điểm này
// để chọn một món cho mỗi ô, và hai nơi chấm điểm khác nhau thì bot sẽ tự cởi ra
// mặc vào giữa hai lần rà.
func scoreCandidate(item gsitem.Item, who gsequip.Character) candidate {
	requirement, known := gsequip.Lookup(item.Template.Genre, item.Template.Detail,
		item.Template.Particular, item.Template.Level)
	entry := candidate{
		item:          item,
		known:         known,
		requiredLevel: requirement.Level,
		itemValue:     requirement.ItemValue,
	}
	if known && !requirement.Allows(who) {
		entry.score = [4]int64{-1, 0, 0, 0}
		return entry
	}
	if slot, ok := gsitem.EquipSlot(item.Template.Detail); ok && slot == gsitem.SlotHorse {
		entry.score = [4]int64{
			int64(requirement.ItemValue),
			int64(requirement.Level),
			int64(genreRank[item.Template.Genre]),
			int64(item.Template.Level),
		}
		return entry
	}
	entry.score = [4]int64{
		int64(requirement.Level),
		int64(genreRank[item.Template.Genre]),
		int64(item.Template.Level),
		0,
	}
	return entry
}

// equip gửi lệnh mặc một món và chuyển sang trạng thái chờ kết quả.
func (e *Equipper) equip(now time.Time, entry, current candidate, occupied bool, slot uint8) {
	// Tra lại vị trí ô theo id ngay trước khi gửi: ảnh chụp túi có thể đã cũ.
	item, ok := e.inventory.FindID(entry.item.ID)
	if !ok || !gsitem.IsBagRoom(item.Room) {
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	}
	if e.arbiter != nil && !e.arbiter.Acquire("equipper", now) {
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	}
	if e.limiter != nil && !e.limiter.Allow(now) {
		if e.arbiter != nil {
			e.arbiter.Release("equipper")
		}
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	}
	if err := e.send.Send(gsitem.BuildEquip(item.Room, item.X, item.Y, slot)); err != nil {
		if e.arbiter != nil {
			e.arbiter.Release("equipper")
		}
		if SendThrottled(err) {
			e.nextScan = now.Add(taskPollInterval)
			return
		}
		e.log.Error("EQUIP_SEND_FAIL", "slot", gsitem.SlotName(slot), "error", err)
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	}
	fields := []any{
		"slot", gsitem.SlotName(slot),
		"genre", item.Template.Genre,
		"detail", item.Template.Detail,
		"particular", item.Template.Particular,
		"item_level", item.Template.Level,
		"req_level", entry.requiredLevel,
		"char_level", e.lastLevel,
		"known", entry.known,
	}
	if slot == gsitem.SlotHorse {
		fields = append(fields, "item_value", entry.itemValue)
	}
	if occupied {
		fields = append(fields, "replaces_req_level", current.requiredLevel)
		if slot == gsitem.SlotHorse {
			fields = append(fields, "replaces_item_value", current.itemValue)
		}
	}
	e.log.Event("EQUIP_SENT", fields...)

	e.waiting = true
	e.waitingID = item.ID
	e.waitingSlot = slot
	e.waitingSent = now
}

// finish đóng lại một lệnh mặc đang chờ.
func (e *Equipper) finish(now time.Time, success bool, reason string) {
	id := e.waitingID
	if success {
		e.equipped++
		e.log.Event("EQUIP_OK", "slot", gsitem.SlotName(e.waitingSlot))
		delete(e.failures, id)
		// s2c_switchitem và s2c_syncitem không có thứ tự bảo đảm. Giữ cả ô ngoài
		// vòng chọn tới khi inventory xác nhận đúng món đã ở RoomEquip; hết timeout
		// vẫn thử lại để tự chữa trường hợp mất gói đồng bộ.
		item, found := e.inventory.FindID(id)
		if found && item.Room == gsitem.RoomEquip && item.X == e.waitingSlot {
			delete(e.retryAt, id)
			delete(e.pendingSlot, e.waitingSlot)
		} else {
			until := now.Add(e.config.AutoEquipTimeout)
			e.retryAt[id] = until
			e.pendingSlot[e.waitingSlot] = pendingEquipSync{itemID: id, until: until}
		}
		// Vừa đổi đồ xong thì ảnh chụp túi đã khác; rà lại ngay ở nhịp sau để
		// mặc nốt những ô còn lại thay vì đợi hết chu kỳ.
		e.nextScan = now.Add(e.config.AutoEquipDelay)
	} else {
		e.rejected++
		e.failures[id]++
		retryDelay := e.retryDelay(reason, e.failures[id])
		e.retryAt[id] = now.Add(retryDelay)
		e.log.Event("EQUIP_REJECTED",
			"slot", gsitem.SlotName(e.waitingSlot),
			"reason", reason,
			"char_level", e.lastLevel,
			"retry_in", retryDelay)
		e.nextScan = now.Add(e.config.AutoEquipDelay)
	}
	e.waiting = false
	e.waitingID = 0
	if e.arbiter != nil {
		e.arbiter.Release("equipper")
	}
}

// retryDelay phân biệt từ chối thật với lỗi vận chuyển tạm thời. bSuccess=0 có
// thể là điều kiện mặc nên rà lại theo chu kỳ; thiếu result/timeout thường do
// trạng thái khoá thao tác hoặc packet đến trễ, dùng backoff tăng dần để tự chữa
// mà không bắn lặp liên tục.
func (e *Equipper) retryDelay(reason string, failures int) time.Duration {
	if reason == "server_result" {
		return positiveDuration(e.config.AutoEquipInterval, time.Minute)
	}
	delay := positiveDuration(e.config.AutoEquipDelay, 500*time.Millisecond)
	for attempt := 1; attempt < failures && attempt < 6; attempt++ {
		delay *= 2
	}
	if ceiling := positiveDuration(e.config.AutoEquipInterval, time.Minute); delay > ceiling {
		return ceiling
	}
	return delay
}

func positiveDuration(value, fallback time.Duration) time.Duration {
	if value > 0 {
		return value
	}
	return fallback
}

// Stats trả về bộ đếm để in ra định kỳ.
func (e *Equipper) Stats() (equipped, rejected int) {
	if e == nil {
		return 0, 0
	}
	return e.equipped, e.rejected
}

// slotOrder là thứ tự xét các ô trang bị.
//
// Vũ khí để CUỐI CÙNG vì nó luôn có mốc cấp cao nhất trong một bộ: nếu món nào
// phải trượt thì để nó trượt sau cùng, đừng chặn những ô còn lại.
var slotOrder = [...]uint8{
	gsitem.SlotHorse,
	gsitem.SlotHead,
	gsitem.SlotBody,
	gsitem.SlotBelt,
	gsitem.SlotFoot,
	gsitem.SlotCuff,
	gsitem.SlotAmulet,
	gsitem.SlotRing,
	gsitem.SlotNecklace,
	gsitem.SlotPendant,
	gsitem.SlotMask,
	gsitem.SlotBook,
	gsitem.SlotZhen,
	gsitem.SlotSignet,
	gsitem.SlotMantle,
	gsitem.SlotChop,
	gsitem.SlotWeapon,
}
