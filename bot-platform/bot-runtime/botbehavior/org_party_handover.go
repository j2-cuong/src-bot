package botbehavior

// Nhường tổ đội cho NGƯỜI CHƠI THẬT.
//
// Luật của người vận hành, chốt 02/09/2026:
//
//	Người chơi chát chữ "PT" — chát riêng cho BẤT KỲ bot nào, hoặc chát thẳng
//	vào kênh tổ đội. Bot ưu tiên đá một thành viên HỆ KIM ra khỏi PT và cho
//	nhân vật đó thoát game luôn, rồi mời người chơi vào và TRAO QUYỀN ĐỘI
//	TRƯỞNG cho họ. Các bot còn lại chuyển sang chế độ theo sau đội trưởng mới.
//
// Vì sao ba bước tách nhau chứ không gộp: mỗi bước là một gói riêng và server
// chỉ chấp nhận bước sau khi bước trước ĐÃ CÓ HIỆU LỰC. Trao quyền đặc biệt khắt
// khe — KPlayerTeamManager_Client::ApplyTeamChangeCaptain (kplayerteammanager_client.cpp:280)
// đòi đích phải ĐANG LÀ THÀNH VIÊN và ĐANG ONLINE. Bắn nó ngay sau lời mời là
// bắn vào một người chưa vào đội, và gói bị vứt im lặng.
//
// Vì thế bước trao quyền chờ BẰNG CHỨNG: người chơi xuất hiện trong danh sách
// thành viên của gói tổ đội. Không đặt hạn chờ theo đồng hồ để "đoán là đã vào".

import (
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gschat"
	"kiemthe/bot-platform/bot-runtime/gsteam"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

const (
	// partyHandoverKeyword là nội dung DUY NHẤT được nhận.
	partyHandoverKeyword = "pt"

	// seriesMetal là hệ KIM (series_metal = 1, gamedatadef.h:479).
	seriesMetal uint8 = 1

	// partyHandoverWindow là thời gian tối đa chờ người chơi vào đội sau lời
	// mời. Quá hạn thì bỏ lời xin, KHÔNG thử lại — người chơi chát lại là xong.
	partyHandoverWindow = 2 * time.Minute

	// partyHandoverPause là quãng tạm dừng việc tầng tổ chức dựng lại PT cấu
	// hình sau khi đã nhường đội.
	//
	// Bắt buộc phải có: nếu không, Coordinator thấy PT lệch cấu hình và lập lại
	// đội cũ — đá người chơi ra khỏi chính cái đội vừa trao cho họ.
	partyHandoverPause = 60 * time.Minute
)

// partyHandover là một lượt nhường đội đang chạy.
type partyHandover struct {
	playerName string
	playerID   uint32
	invitedAt  time.Time
	promoted   bool
}

// notePartyHandoverRequest nhận lời xin "PT" từ người chơi.
//
// Nhận cả chát riêng lẫn chát tổ đội, và nhận ở BẤT KỲ bot nào — không bắt người
// chơi phải tìm đúng đội trưởng, vì họ không nhìn thấy ai là đội trưởng.
func (b *Bot) notePartyHandoverRequest(message gschat.Message, now time.Time) bool {
	if b == nil || b.log == nil || b.team == nil {
		return false
	}
	// CHỈ CHÁT MẬT. Kênh tổ đội cố ý không nhận.
	//
	// Một tin trên kênh tổ đội tới MỌI thành viên, nên mỗi bot nghe được sẽ tự
	// chạy cùng một việc — hậu quả là nhiều PT cùng đá người chỉ vì một câu chát.
	// Chát mật tới đúng một bot, nên phạm vi tự đúng một PT.
	if message.Command != gschat.CommandPrivate {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(message.Text), partyHandoverKeyword) {
		return false
	}
	// Tự xác nhận MÌNH là người nhận. Gói chát mật mang sẵn tên người nhận, và
	// server chỉ giao cho đúng người đó — nhưng chốt lại ở đây là hàng rào cuối
	// chống đúng cái hỏng nặng nhất của luồng này: một câu chát làm NHIỀU PT
	// cùng đá người. Rẻ, và không phụ thuộc vào việc tin có bị nhân bản ở tầng
	// nào phía dưới hay không.
	if !strings.EqualFold(strings.TrimSpace(message.Receiver), strings.TrimSpace(b.role)) {
		return false
	}
	sender := strings.TrimSpace(message.Sender)
	if sender == "" || message.SourcePlayerID == 0 {
		b.log.Debug("ORG_PARTY_HANDOVER_IGNORED", "reason", "sender_identity_unknown")
		return true
	}
	if b.organizer != nil && b.organizer.RoleInCatalog(sender) {
		// Bot của chính hạm đội: đã có đội hình cấu hình riêng.
		return true
	}
	if b.handover.playerID != 0 && now.Sub(b.handover.invitedAt) < partyHandoverWindow {
		// Đang nhường cho người khác. KHÔNG xếp hàng: một PT chỉ nhường được một
		// lần, và hàng đợi ở đây chỉ đẻ ra lời mời chồng nhau.
		b.log.Debug("ORG_PARTY_HANDOVER_BUSY", "sender", sender,
			"in_flight", b.handover.playerName)
		return true
	}
	if b.selfIsTeamLeader() {
		b.startPartyHandover(sender, message.SourcePlayerID, now)
		return true
	}
	// KHÔNG phải đội trưởng: cả ba gói (đá / mời / trao quyền) đều đòi quyền đội
	// trưởng, nên bot này không tự làm được. Chuyển việc cho đội trưởng của
	// CHÍNH PT MÌNH — đúng một PT hành động, không phải mọi PT nghe thấy.
	//
	// Chuyển bằng sổ dùng chung của tiến trình nên không tốn gói nào.
	if b.organizer == nil || !b.organizer.AssignPartyHandover(sender, message.SourcePlayerID) {
		b.log.Debug("ORG_PARTY_HANDOVER_SKIPPED", "reason", "no_leader_to_assign",
			"sender", sender)
		return true
	}
	b.log.Event("ORG_PARTY_HANDOVER_FORWARDED", "sender", sender,
		"player_id", message.SourcePlayerID, "outbound", false)
	return true
}

// startPartyHandover chạy bước MỘT: dọn chỗ rồi mời.
func (b *Bot) startPartyHandover(playerName string, playerID uint32, now time.Time) {
	// Chốt phòng thủ, không thừa: một bot có thể là đội trưởng CẤU HÌNH mà không
	// còn là đội trưởng THẬT (quyền đã chuyển cho người khác). Cả ba gói dưới
	// đây đều đòi quyền đội trưởng và bị server từ chối im lặng nếu không có —
	// ba gói chết cho một lời xin.
	if !b.selfIsTeamLeader() {
		b.log.Debug("ORG_PARTY_HANDOVER_ABORTED", "reason", "self_not_leader",
			"player", playerName)
		return
	}
	if kicked, ok := b.pickMetalMemberToDrop(); ok {
		if err := b.send.Send(gsteam.BuildKickMember(kicked.PlayerID)); err != nil {
			b.log.Debug("ORG_PARTY_HANDOVER_KICK_FAILED", "target", kicked.Name, "error", err)
		} else {
			b.log.Event("ORG_PARTY_HANDOVER_KICKED", "target", kicked.Name,
				"target_player_id", kicked.PlayerID, "series", "metal", "outbound", true)
			// Cho nhân vật đó thoát game luôn, đúng luật vận hành. Đánh dấu ở
			// sổ dùng chung để chính phiên của nó tự kết thúc — bot này không
			// điều khiển được phiên của bot khác.
			b.requestFleetLogoff(kicked.Name, "party_handover_metal_dropped")
		}
	}
	if err := b.send.Send(gsteam.BuildInviteByName(playerName)); err != nil {
		b.log.Debug("ORG_PARTY_HANDOVER_INVITE_FAILED", "player", playerName, "error", err)
		return
	}
	b.handover = partyHandover{playerName: playerName, playerID: playerID, invitedAt: now}
	// Giữ tầng tổ chức im lặng NGAY, không đợi tới lúc trao quyền: nếu nó dựng
	// lại PT cấu hình trong lúc người chơi đang vào thì lời mời thành vô nghĩa.
	if b.organizer != nil {
		b.organizer.HoldConfiguredTeamPaused(now.Add(partyHandoverPause))
	}
	b.log.Event("ORG_PARTY_HANDOVER_INVITED", "player", playerName,
		"player_id", playerID, "outbound", true)
}

// tickPartyHandover chạy bước HAI: thấy người chơi đã vào đội thì trao quyền.
//
// Gọi mỗi nhịp. Rẻ: thoát ngay khi không có lượt nhường nào đang chạy.
func (b *Bot) tickPartyHandover(now time.Time) {
	if b == nil || b.team == nil {
		return
	}
	// Nhận việc được PT của mình chuyển sang, nếu có. Chỉ đội trưởng mới nhận.
	if b.handover.playerID == 0 && b.organizer != nil && b.selfIsTeamLeader() {
		if request, taken := b.organizer.TakePartyHandover(); taken {
			b.startPartyHandover(request.PlayerName, request.PlayerID, now)
		}
	}
	if b.handover.playerID == 0 || b.handover.promoted {
		return
	}
	if now.Sub(b.handover.invitedAt) > partyHandoverWindow {
		b.log.Event("ORG_PARTY_HANDOVER_EXPIRED", "player", b.handover.playerName,
			"outbound", false)
		b.handover = partyHandover{}
		return
	}
	// BẰNG CHỨNG, không phải phỏng đoán: người chơi phải có mặt trong danh sách
	// thành viên do gói tổ đội đưa về, và phải ONLINE — đúng hai điều kiện server
	// kiểm ở ApplyTeamChangeCaptain.
	member, found := b.findTeamMember(b.handover.playerID, b.handover.playerName)
	if !found || !member.Online {
		return
	}
	if !b.selfIsTeamLeader() {
		// Đã mất quyền đội trưởng giữa chừng: không còn gì để trao.
		b.handover = partyHandover{}
		return
	}
	if err := b.send.Send(gsteam.BuildChangeCaptain(member.PlayerID)); err != nil {
		b.log.Debug("ORG_PARTY_HANDOVER_PROMOTE_FAILED", "player", b.handover.playerName,
			"error", err)
		return
	}
	b.handover.promoted = true
	b.log.Event("ORG_PARTY_HANDOVER_PROMOTED", "player", b.handover.playerName,
		"player_id", member.PlayerID, "outbound", true)
	// Từ đây các bot còn lại tự bám người chơi: TeamState đọc đội trưởng từ gói
	// SyncChangeLeader của server, nên chế độ theo sau chuyển mục tiêu mà không
	// cần ai bảo. Xem visibleTeamLeader.
}

// pickMetalMemberToDrop chọn một thành viên HỆ KIM để nhường chỗ.
//
// KHÔNG BAO GIỜ chọn người mà bot chưa xác định được hệ. Ảnh chụp thế giới có
// thể thiếu — server chỉ đồng bộ một npc mỗi khung hình cho mỗi region — và đá
// nhầm một đồng đội không phải hệ Kim là mất một người vô cớ. Không tìm được ai
// thì thôi, chỉ mời thêm; PT còn chỗ thì người chơi vẫn vào được.
func (b *Bot) pickMetalMemberToDrop() (gsteam.Member, bool) {
	if b == nil || b.team == nil || b.world == nil {
		return gsteam.Member{}, false
	}
	self, selfKnown := b.world.Self()
	for _, member := range b.team.Members() {
		if member.PlayerID == 0 {
			continue
		}
		if selfKnown && member.PlayerID == self.PlayerID {
			// Không tự đá mình: bot này đang là đội trưởng và còn phải trao quyền.
			continue
		}
		entity, known := b.worldEntityByPlayerID(member.PlayerID)
		if !known || entity.Series != seriesMetal {
			continue
		}
		return member, true
	}
	return gsteam.Member{}, false
}

// findTeamMember tra một thành viên theo PlayerID, lùi về tra theo TÊN.
//
// Lùi về tên là cần thiết: PlayerID của một người vừa vào đội có thể chưa kịp
// tới bot (xem playerid-cua-chinh-bot-co-the-bang-0), trong khi tên thì gói tổ
// đội luôn mang.
func (b *Bot) findTeamMember(playerID uint32, name string) (gsteam.Member, bool) {
	if b == nil || b.team == nil {
		return gsteam.Member{}, false
	}
	for _, member := range b.team.Members() {
		if playerID != 0 && member.PlayerID == playerID {
			return member, true
		}
		if name != "" && strings.EqualFold(strings.TrimSpace(member.Name), strings.TrimSpace(name)) {
			return member, true
		}
	}
	return gsteam.Member{}, false
}

// worldEntityByPlayerID tra thực thể theo PlayerID.
func (b *Bot) worldEntityByPlayerID(playerID uint32) (gsworld.Entity, bool) {
	if b == nil || b.world == nil || playerID == 0 {
		return gsworld.Entity{}, false
	}
	self, known := b.world.Self()
	if known && self.PlayerID == playerID {
		return self, true
	}
	for _, entity := range b.world.NearbyEntities(gsworld.NearbyEntityQuery{
		Anchor: self.Position, Radius: phase6HardLeashRadius,
		Limit: gsworld.MaximumNearbyEntityLimit,
	}) {
		if entity.PlayerID == playerID {
			return entity, true
		}
	}
	return gsworld.Entity{}, false
}

// selfIsTeamLeader cho biết chính bot này đang là đội trưởng.
//
// Ba gói của luồng nhường đội — đá, mời, trao quyền — đều CHỈ đội trưởng gửi
// được, và server từ chối im lặng nếu không phải. Hỏi trước còn hơn bắn rồi mất.
func (b *Bot) selfIsTeamLeader() bool {
	if b == nil || b.team == nil || b.world == nil {
		return false
	}
	leaderID := b.team.LeaderID()
	if leaderID == 0 {
		return false
	}
	self, known := b.world.Self()
	return known && self.PlayerID != 0 && self.PlayerID == leaderID
}

// requestFleetLogoff yêu cầu một nhân vật KHÁC của hạm đội thoát game.
//
// Bot này không điều khiển được phiên của bot kia, nên nó chỉ ghi yêu cầu vào sổ
// dùng chung của Coordinator; chính phiên của nhân vật đó đọc và tự kết thúc.
// Không có gói tin nào tham gia.
func (b *Bot) requestFleetLogoff(role, reason string) {
	if b == nil || b.organizer == nil {
		return
	}
	b.organizer.RequestLogoff(role, reason)
	if b.log != nil {
		b.log.Event("ORG_FLEET_LOGOFF_REQUESTED", "role", role, "reason", reason,
			"outbound", false)
	}
}
