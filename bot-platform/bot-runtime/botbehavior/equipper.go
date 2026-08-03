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
// Quyết định "món nào tốt hơn" dựa trên YÊU CẦU CẤP đọc từ setting của server
// (package gsequip), không phải trên chỉ số. Đó chính là trục mà game dùng để
// phân mốc trang bị, và nó có sẵn dữ liệu chính xác — trong khi so chỉ số thì
// phải cộng cả cường hoá, ngọc và bộ, sai một chỗ là bot tự cởi đồ tốt ra.
type Equipper struct {
	config    Config
	log       *botlog.Logger
	send      Sender
	character *gschar.Tracker
	inventory *gsitem.Inventory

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

	// rejectedAt nhớ cấp độ lúc server từ chối một món. Thử lại ở đúng cấp đó
	// chỉ tốn gói; lên cấp rồi mới có nghĩa.
	rejectedAt map[uint32]byte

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
	item  gsitem.Item
	score [3]int
	known bool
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

	return &Equipper{
		config:     config,
		log:        log,
		send:       send,
		character:  character,
		inventory:  inventory,
		rejectedAt: make(map[uint32]byte),
	}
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

// Tick rà lại túi đồ theo chu kỳ và mặc món tốt hơn nếu có.
func (e *Equipper) Tick(now time.Time) {
	if e == nil || !e.config.EnableAutoEquip {
		return
	}
	if e.waiting {
		if now.Sub(e.waitingSent) < e.config.AutoEquipTimeout {
			return
		}
		e.finish(now, false, "timeout")
		return
	}

	state := e.character.State()
	if !state.HasLevel {
		return // chưa biết cấp thì chưa so được điều kiện mặc
	}
	// Lên cấp là lúc DUY NHẤT một món từng bị từ chối có thể mặc được. Rà lại
	// ngay thay vì đợi hết chu kỳ, và xoá sổ đen để cho chúng cơ hội mới.
	if state.Level != e.lastLevel {
		if e.started {
			e.log.Event("EQUIP_LEVEL_CHANGED", "from", e.lastLevel, "to", state.Level)
		}
		e.lastLevel = state.Level
		e.started = true
		clear(e.rejectedAt)
		e.nextScan = time.Time{}
	}
	if now.Before(e.nextScan) {
		return
	}
	e.nextScan = now.Add(e.config.AutoEquipInterval)
	e.scan(now, state)
}

// scan tìm ô trang bị đầu tiên có món tốt hơn trong túi và gửi lệnh mặc.
//
// Mỗi nhịp chỉ xử lý MỘT ô: lệnh mặc làm đổi vị trí ô của cả hai món liên quan,
// nên mọi tính toán dựa trên ảnh chụp túi cũ đều hết hiệu lực ngay sau đó.
func (e *Equipper) scan(now time.Time, state gschar.State) {
	who := characterFor(state)

	worn := make(map[uint8]candidate)
	best := make(map[uint8]candidate)
	for _, item := range e.inventory.Snapshot() {
		if !gsitem.IsEquipGenre(item.Template.Genre) {
			continue
		}
		slot, ok := gsitem.EquipSlot(item.Template.Detail)
		if !ok {
			continue
		}
		switch {
		case item.Room == gsitem.RoomEquip:
			// Ô X của phòng trang bị chính là số hiệu ô, tin theo server chứ
			// không suy lại từ DetailType.
			worn[item.X] = scoreCandidate(item, who)
		case gsitem.IsBagRoom(item.Room):
			if level, seen := e.rejectedAt[item.ID]; seen && level >= state.Level {
				continue
			}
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
		}
		// Ô trống thì món lạ vẫn đáng mặc: không biết yêu cầu của nó không có
		// nghĩa là không mặc được, mà mặc hụt cũng chỉ tốn đúng một gói.
		e.equip(now, entry, current, occupied, target)
		return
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
	}
	return who
}

// scoreCandidate chấm điểm một món: yêu cầu cấp trước, rồi tới độ quý, rồi tới
// bậc đồ.
//
// Điểm -1 ở vị trí đầu nghĩa là nhân vật KHÔNG mặc được món này.
//
// Hàm cấp package chứ không phải method: Onboarder cũng cần đúng thang điểm này
// để chọn một món cho mỗi ô, và hai nơi chấm điểm khác nhau thì bot sẽ tự cởi ra
// mặc vào giữa hai lần rà.
func scoreCandidate(item gsitem.Item, who gsequip.Character) candidate {
	requirement, known := gsequip.Lookup(item.Template.Genre, item.Template.Detail,
		item.Template.Particular, item.Template.Level)
	entry := candidate{item: item, known: known}
	if known && !requirement.Allows(who) {
		entry.score = [3]int{-1, 0, 0}
		return entry
	}
	entry.score = [3]int{
		int(requirement.Level),
		genreRank[item.Template.Genre],
		int(item.Template.Level),
	}
	return entry
}

// equip gửi lệnh mặc một món và chuyển sang trạng thái chờ kết quả.
func (e *Equipper) equip(now time.Time, entry, current candidate, occupied bool, slot uint8) {
	// Tra lại vị trí ô theo id ngay trước khi gửi: ảnh chụp túi có thể đã cũ.
	item, ok := e.inventory.FindID(entry.item.ID)
	if !ok || !gsitem.IsBagRoom(item.Room) {
		return
	}
	if err := e.send.Send(gsitem.BuildEquip(item.Room, item.X, item.Y, slot)); err != nil {
		e.log.Error("EQUIP_SEND_FAIL", "slot", gsitem.SlotName(slot), "error", err)
		return
	}
	fields := []any{
		"slot", gsitem.SlotName(slot),
		"genre", item.Template.Genre,
		"detail", item.Template.Detail,
		"particular", item.Template.Particular,
		"item_level", item.Template.Level,
		"req_level", entry.score[0],
		"char_level", e.lastLevel,
		"known", entry.known,
	}
	if occupied {
		fields = append(fields, "replaces_req_level", current.score[0])
	}
	e.log.Event("EQUIP_SENT", fields...)

	e.waiting = true
	e.waitingID = item.ID
	e.waitingSlot = slot
	e.waitingSent = now
}

// finish đóng lại một lệnh mặc đang chờ.
func (e *Equipper) finish(now time.Time, success bool, reason string) {
	if success {
		e.equipped++
		e.log.Event("EQUIP_OK", "slot", gsitem.SlotName(e.waitingSlot))
		// Vừa đổi đồ xong thì ảnh chụp túi đã khác; rà lại ngay ở nhịp sau để
		// mặc nốt những ô còn lại thay vì đợi hết chu kỳ.
		e.nextScan = now.Add(e.config.AutoEquipDelay)
	} else {
		e.rejected++
		// Ghi sổ theo CẤP HIỆN TẠI: lý do bị từ chối gần như luôn là thiếu cấp
		// hoặc sai giới tính (TestInvalid), và chỉ lên cấp mới đổi được kết quả.
		e.rejectedAt[e.waitingID] = e.lastLevel
		e.log.Event("EQUIP_REJECTED",
			"slot", gsitem.SlotName(e.waitingSlot),
			"reason", reason,
			"char_level", e.lastLevel,
			"hint", "thường là thiếu cấp hoặc sai giới tính; sẽ thử lại khi lên cấp")
		e.nextScan = now.Add(e.config.AutoEquipDelay)
	}
	e.waiting = false
	e.waitingID = 0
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
