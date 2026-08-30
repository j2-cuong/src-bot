package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// Đo NHẤP NHÁY của hiệu ứng aura đúng như người đứng cạnh nhìn thấy.
//
// Có hai tầng aura, và chúng dễ bị lẫn với nhau:
//
//  1. LỰA CHỌN aura — KNpc::m_ActiveAuraID, lưu bền ở task (2062, 4). Bật một
//     lần rồi giữ mãi: sống qua chết/hồi sinh và qua đăng nhập lại, chỉ mất khi
//     tẩy tuỷ hoặc đổi phái. Đây là tầng mà lệnh AURA_ENSURE chạm tới.
//
//  2. HIỆU ỨNG nhìn thấy — StateSpecialId của TRẠNG THÁI mà aura để lại. Trạng
//     thái đó chỉ sống 45 frame (2,5 giây, kfightskill.cpp:221 kẹp sàn cho mọi
//     skill IsAura) và được engine đắp lại mỗi 36 frame (2,0 giây,
//     GAME_NORMALAURA_UPDATE_TIME tại knpc.cpp:99 và vòng lặp ở knpc.cpp:1348).
//     Dự phòng vỏn vẹn 0,5 giây.
//
// Lỡ một nhịp đắp là trạng thái hết hạn, KNpc::BroadCastState phát lại
// NPC_SYNC_STATEINFO thiếu hiệu ứng đó, và mọi người quanh đó thấy aura tắt —
// rồi 2 giây sau nó hiện lại. Lựa chọn aura không hề đổi trong suốt quá trình.
//
// Gói này (s2c_syncnpcstate, opcode 123) được BROADCAST theo region, nên bot
// đọc được hiệu ứng của cả tổ đội chứ không riêng mình — đúng góc nhìn của
// người vận hành đứng cạnh PT.
//
// Bố cục 17 byte, khớp gsprotocol.Size(123):
//
//	[0]      opcode 123
//	[1..12]  WORD m_btStateInfo[MAX_NPC_RECORDER_STATE = 6]  (id hiệu ứng)
//	[13..16] DWORD m_ID                                      (GID của NPC)
const (
	auraVisualStateSlots = 6
	auraVisualIDOffset   = 13
	// auraVisualFlickerFloor loại nhiễu: một hiệu ứng biến mất rồi hiện lại
	// trong vòng nửa giây là do gói tới lệch nhịp, không phải trạng thái hết hạn.
	auraVisualFlickerFloor = 500 * time.Millisecond
	// auraVisualFlickerCeiling phân biệt "lỡ một nhịp đắp" với "aura tắt thật"
	// (chết, đổi map, đổi phái). Quá ngưỡng này thì không còn là nhấp nháy.
	auraVisualFlickerCeiling = 15 * time.Second
	// auraVisualMaxWatched chặn bộ nhớ: chỉ theo dõi chính mình và tổ đội.
	auraVisualMaxWatched = 8
)

type auraVisualEntry struct {
	present map[uint16]bool
	goneAt  map[uint16]time.Time
}

// observeAuraVisualPacket ghi nhận một gói s2c_syncnpcstate. Chỉ ĐO, không sửa
// gì và không chặn gì.
func (b *Bot) observeAuraVisualPacket(packet gsprotocol.Packet, now time.Time) {
	if b == nil || packet.Protocol != gsprotocol.S2CSyncnpcstate {
		return
	}
	if len(packet.Payload) < auraVisualIDOffset+4 {
		return
	}
	npcID := gsprotocol.U32(packet.Payload, auraVisualIDOffset)
	if npcID == 0 || !b.phase6AuraVisualWatch[npcID] {
		return
	}
	incoming := make(map[uint16]bool, auraVisualStateSlots)
	for slot := range auraVisualStateSlots {
		if id := gsprotocol.U16(packet.Payload, 1+slot*2); id != 0 {
			incoming[id] = true
		}
	}
	if b.phase6AuraVisualState == nil {
		b.phase6AuraVisualState = make(map[uint32]*auraVisualEntry, auraVisualMaxWatched)
	}
	entry := b.phase6AuraVisualState[npcID]
	if entry == nil {
		if len(b.phase6AuraVisualState) >= auraVisualMaxWatched {
			return
		}
		entry = &auraVisualEntry{present: map[uint16]bool{}, goneAt: map[uint16]time.Time{}}
		b.phase6AuraVisualState[npcID] = entry
		entry.present = incoming
		return
	}
	for id := range entry.present {
		if !incoming[id] {
			entry.goneAt[id] = now
		}
	}
	for id := range incoming {
		goneAt, missing := entry.goneAt[id]
		if !missing {
			continue
		}
		delete(entry.goneAt, id)
		gap := now.Sub(goneAt)
		if gap < auraVisualFlickerFloor || gap > auraVisualFlickerCeiling {
			continue
		}
		b.phase6AuraVisualFlickers++
		if gap > b.phase6AuraVisualMaxGap {
			b.phase6AuraVisualMaxGap = gap
			b.phase6AuraVisualWorstID = id
			b.phase6AuraVisualWorstNpc = npcID
		}
	}
	entry.present = incoming
}

// refreshAuraVisualWatch giữ danh sách NPC đáng theo dõi: chính bot và những
// đồng đội đang thấy được. Danh sách nhỏ và cố định nên bộ nhớ có trần cứng.
func (b *Bot) refreshAuraVisualWatch(snapshot ServerSnapshot) {
	if b == nil {
		return
	}
	watch := make(map[uint32]bool, auraVisualMaxWatched)
	if selfID := snapshot.Character.NpcID; selfID != 0 {
		watch[selfID] = true
	}
	for _, member := range snapshot.Organization.Team.Members {
		if len(watch) >= auraVisualMaxWatched {
			break
		}
		if member.PlayerID == 0 || member.PlayerID == snapshot.Character.RoleID {
			continue
		}
		if entity, visible := b.world.EntityByPlayerID(member.PlayerID); visible && entity.ID != 0 {
			watch[entity.ID] = true
		}
	}
	b.phase6AuraVisualWatch = watch
	for npcID := range b.phase6AuraVisualState {
		if !watch[npcID] {
			delete(b.phase6AuraVisualState, npcID)
		}
	}
}
