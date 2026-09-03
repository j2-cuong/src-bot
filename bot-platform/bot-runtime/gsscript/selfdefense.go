package gsscript

import "fmt"

// Bridge tự vệ: bật/tắt TRẠNG THÁI CHIẾN ĐẤU (m_FightMode) của chính bot.
//
// Vì sao phải đi bằng script call: engine JX1 không có protocol C2S nào bật
// m_FightMode. Trên server thật, trạng thái này chỉ được đặt bởi script sự kiện
// (me.SetFightState — kluaplayer.cpp:11526; ví dụ battle_trap.lua:101 của Tống
// Kim, MapsBosHoangKim.lua:17). Mà fnEnemy đòi CẢ HAI bên cùng FightMode=1 mới
// coi nhau là địch (knpcrelation.cpp:275) và cast skill đòi
// `m_FightMode || PeaceCanUse` (knpc.cpp:2666) — bot bị đánh mà đang đứng nghi
// ngời thì không bao giờ đánh trả nổi dù PK mode đã chuyển sang Bang.
//
// Phía server là botai/bot_selfdefense.lua, chỉ làm đúng một việc
// me.SetFightState(0/1) cho chính người gọi (idempotent, có rate-limit).

const commandSelfDefense = "BotSelfDefenseCmd"

// SelfDefenseActionFightOn bật trạng thái chiến đấu.
const SelfDefenseActionFightOn = "FIGHT_ON"

// SelfDefenseActionFightOff tắt trạng thái chiến đấu (về Luyện Công).
const SelfDefenseActionFightOff = "FIGHT_OFF"

// BuildSelfDefenseFightState dựng {"BotSelfDefenseCmd", action, reason}.
//
// reason là nhãn chẩn đoán đi vào log server (đã giới hạn ký tự an toàn), không
// mang dữ liệu điều khiển: hành động chỉ là ON/OFF, kết quả tin cậy được đo bằng
// việc cast có còn bị FightState từ chối hay không.
func BuildSelfDefenseFightState(on bool, reason string) ([]byte, error) {
	if len(reason) > 80 {
		return nil, fmt.Errorf("gsscript: lý do tự vệ quá dài (%d ký tự)", len(reason))
	}
	action := SelfDefenseActionFightOff
	if on {
		action = SelfDefenseActionFightOn
	}
	return BuildCall(Table(Str(commandSelfDefense), Str(action), Str(reason)))
}
