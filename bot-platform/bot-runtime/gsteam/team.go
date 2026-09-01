// Package gsteam dựng và phân tích các gói tổ đội (PT) của GameServer.
//
// Cả hai chiều đều dùng chung một khung: [0] id protocol, [1..2] wLength,
// [3] btMsgID (mã lệnh con), từ [4] trở đi là dữ liệu. wLength luôn bằng
// sizeof(struct) - 1 nên tổng kích thước packet = 1 + wLength.
//
// Package này chỉ làm việc với byte: không mở socket, không giữ trạng thái
// mạng. Nơi gọi tự quyết định khi nào gửi.
package gsteam

import (
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// Id hai protocol tổ đội. Cả hai đều là loại biến độ dài.
const (
	ProtocolS2C uint8 = 109 // s2c_team
	ProtocolC2S uint8 = 83  // c2s_team
)

// Mã lệnh con chiều server -> client (enumTEAM_SYNC_*).
const (
	SyncInfo         uint8 = 1  // thông tin đội của người khác
	SyncSelfInfo     uint8 = 2  // thông tin đội của chính mình, có dwTeamID
	SyncCreateOK     uint8 = 4  // tạo đội thành công
	SyncGetApply     uint8 = 7  // có người xin vào đội của mình
	SyncAddMember    uint8 = 8  // có thành viên mới vào đội
	SyncSelfAdd      uint8 = 9  // chính mình đã được thêm vào đội
	SyncLeave        uint8 = 10 // có thành viên rời đội
	SyncChangeLeader uint8 = 11 // đổi đội trưởng
	SyncInviteAdd    uint8 = 13 // có người mời mình vào đội
	SyncMemberState  uint8 = 18 // đổi trạng thái thành viên (online/level/map)
)

// Mã lệnh con chiều client -> server (enumTEAM_COMMAND_*).
const (
	CommandApplyInfo     uint8 = 1  // hỏi thông tin đội
	CommandCreate        uint8 = 2  // tạo đội
	CommandApplyJoin     uint8 = 4  // xin vào đội người khác
	CommandAcceptMember  uint8 = 6  // đồng ý cho người khác vào đội mình
	CommandLeave         uint8 = 7  // rời đội
	CommandKickMember    uint8 = 8  // đá một thành viên khỏi đội (chỉ đội trưởng)
	CommandChangeCaptain uint8 = 9  // trao quyền đội trưởng (chỉ đội trưởng)
	CommandDismiss       uint8 = 10 // giải tán đội (chỉ đội trưởng)
	CommandInviteAdd     uint8 = 11 // mời người khác vào đội theo PlayerID
	CommandInviteAddName uint8 = 12 // mời người khác vào đội theo TÊN
	CommandReplyInvite   uint8 = 13 // trả lời lời mời
)

// MaxMember là số thành viên tối đa một đội (KD_MAX_TEAM_MEMBER).
const MaxMember = 6

// nameSize là độ dài cố định của trường tên nhân vật trong packet.
const nameSize = 32

// Invite là lời mời vào đội nhận được từ server (S2C_TEAM_INVITE_ADD).
type Invite struct {
	LeaderID uint32 // playerID của người mời, chính là đội trưởng
	Name     string // tên người mời
}

// JoinRequest là yêu cầu xin vào đội do người khác gửi tới, khi bot làm đội trưởng
// (S2C_TEAM_APPLY_ADD).
type JoinRequest struct {
	PlayerID uint32
	Name     string
}

// Member là một dòng thành viên trong gói thông tin đội của chính mình.
type Member struct {
	PlayerID uint32
	Level    uint8
	Online   bool
	MapID    uint32
	Name     string
}

// SelfInfo là thông tin đội của chính bot (S2C_TEAM_SELF_INFO). Đây là bằng
// chứng DUY NHẤT đáng tin cho biết bot đã thực sự ở trong đội.
type SelfInfo struct {
	TeamID  uint32
	Members []Member
}

// CreateResult is the acknowledgement sent after this character creates a
// team. Unlike SyncSelfInfo, it only carries the new server TeamID.
type CreateResult struct {
	TeamID uint32
}

// MemberState là cập nhật trạng thái một thành viên (S2C_TEAM_MEMBER_STATE).
// Trường MapID cho biết đồng đội đang ở map nào, dùng để quyết định đi bộ hay
// phải dùng Càn Khôn Phù.
type MemberState struct {
	PlayerID uint32
	Online   bool
	Level    uint8
	MapID    uint32
}

// SubMessage trả về mã lệnh con của một packet tổ đội; false nếu packet quá ngắn.
func SubMessage(payload []byte) (uint8, bool) {
	if len(payload) < 4 {
		return 0, false
	}
	return payload[3], true
}

// ParseInvite đọc lời mời vào đội. Bố cục: [4..7] nIdx, [8..39] szName.
func ParseInvite(payload []byte) (Invite, bool) {
	if len(payload) < 8 {
		return Invite{}, false
	}
	return Invite{
		LeaderID: gsprotocol.U32(payload, 4),
		Name:     gsprotocol.CString(payload, 8, nameSize),
	}, true
}

// ParseJoinRequest đọc yêu cầu xin vào đội. Bố cục giống lời mời:
// [4..7] dwTarPlayerID, [8..39] szName.
func ParseJoinRequest(payload []byte) (JoinRequest, bool) {
	if len(payload) < 8 {
		return JoinRequest{}, false
	}
	return JoinRequest{
		PlayerID: gsprotocol.U32(payload, 4),
		Name:     gsprotocol.CString(payload, 8, nameSize),
	}, true
}

// ParseSelfInfo đọc thông tin đội của chính bot.
// Bố cục: [4] btState, [5..8] dwTeamID, [9..12] dwSharedFlag, rồi 6 bản ghi
// thành viên 46 byte: dwPlayerID(4) btLevel btSex btFaction btOnline wRoleNo(2)
// dwMapId(4) szNpcName(32).
func ParseSelfInfo(payload []byte) (SelfInfo, bool) {
	const memberSize = 46
	const memberBase = 13
	if len(payload) < memberBase {
		return SelfInfo{}, false
	}
	info := SelfInfo{TeamID: gsprotocol.U32(payload, 5)}
	for index := 0; index < MaxMember; index++ {
		offset := memberBase + index*memberSize
		if offset+memberSize > len(payload) {
			break
		}
		playerID := gsprotocol.U32(payload, offset)
		if playerID == 0 {
			continue
		}
		info.Members = append(info.Members, Member{
			PlayerID: playerID,
			Level:    gsprotocol.U8(payload, offset+4),
			Online:   gsprotocol.U8(payload, offset+7) != 0,
			MapID:    gsprotocol.U32(payload, offset+10),
			Name:     gsprotocol.CString(payload, offset+14, nameSize),
		})
	}
	return info, true
}

// ParseCreateResult reads S2C_TEAM_CREATE_TEAM_SUCCESS. Layout:
// [4..7] dwTeamID.
func ParseCreateResult(payload []byte) (CreateResult, bool) {
	if len(payload) < 8 {
		return CreateResult{}, false
	}
	result := CreateResult{TeamID: gsprotocol.U32(payload, 4)}
	return result, result.TeamID != 0
}

// ParseMemberState đọc cập nhật trạng thái một thành viên.
// Bố cục: [4..7] nPlayerId, [8] btOnline, [9] btLevel, [10..13] dwMapId.
func ParseMemberState(payload []byte) (MemberState, bool) {
	if len(payload) < 14 {
		return MemberState{}, false
	}
	return MemberState{
		PlayerID: gsprotocol.U32(payload, 4),
		Online:   gsprotocol.U8(payload, 8) != 0,
		Level:    gsprotocol.U8(payload, 9),
		MapID:    gsprotocol.U32(payload, 10),
	}, true
}

// ParseAddMember reads S2C_TEAM_ADD_MEMBER. Layout after the 4-byte team
// header: level, sex, faction, online, roleNo(2), mapID(4), playerID(4), name(32).
func ParseAddMember(payload []byte) (Member, bool) {
	if len(payload) < 50 {
		return Member{}, false
	}
	return Member{
		PlayerID: gsprotocol.U32(payload, 14),
		Level:    gsprotocol.U8(payload, 4),
		Online:   gsprotocol.U8(payload, 7) != 0,
		MapID:    gsprotocol.U32(payload, 10),
		Name:     gsprotocol.CString(payload, 18, nameSize),
	}, true
}

// ParseLeave đọc playerID của thành viên vừa rời đội.
func ParseLeave(payload []byte) (uint32, bool) {
	if len(payload) < 8 {
		return 0, false
	}
	return gsprotocol.U32(payload, 4), true
}

// BuildApplyInfo asks the server to resend this character's complete team
// state. targetNPCID is the current NPC dwID from s2c_synccurplayer; the server
// rejects the request when it does not match the caller's live NPC.
func BuildApplyInfo(targetNPCID uint32) []byte {
	packet := newPacket(8, CommandApplyInfo)
	gsprotocol.PutU32(packet, 4, targetNPCID)
	return packet
}

// BuildReplyInvite dựng gói trả lời lời mời vào đội (C2S_TEAM_REPLY_INVITE).
// Tổng 9 byte: [4] btResult (1 đồng ý / 0 từ chối), [5..8] nPlayerID của người mời.
func BuildReplyInvite(leaderID uint32, accept bool) []byte {
	packet := newPacket(9, CommandReplyInvite)
	if accept {
		packet[4] = 1
	}
	gsprotocol.PutU32(packet, 5, leaderID)
	return packet
}

// BuildAcceptMember dựng gói đồng ý cho người khác vào đội của bot
// (C2S_ACCEPT_TEAM_MEMBER). Tổng 12 byte: [4..7] dwPlayerID, [8..11] bAccept.
// Chú ý bAccept là kiểu BOOL của Windows nên chiếm 4 byte chứ không phải 1.
func BuildAcceptMember(playerID uint32, accept bool) []byte {
	packet := newPacket(12, CommandAcceptMember)
	gsprotocol.PutU32(packet, 4, playerID)
	if accept {
		gsprotocol.PutU32(packet, 8, 1)
	}
	return packet
}

// BuildLeave dựng gói rời đội (C2S_APPLY_LEAVE_TEAM). Tổng 8 byte, tham số bỏ trống.
func BuildLeave() []byte {
	return newPacket(8, CommandLeave)
}

// BuildCreate dựng gói tạo đội (C2S_CREATE_TEAM). Tổng 8 byte, tham số bỏ trống.
//
// Server có thể tự tạo đội khi nhận lời mời từ người chưa có đội, nhưng FSM vẫn
// gửi lệnh này tường minh: có một bước riêng thì mới có timeout riêng và log
// riêng, thay vì đoán xem việc mời đã kéo theo việc tạo hay chưa.
func BuildCreate() []byte {
	return newPacket(8, CommandCreate)
}

// BuildInvite dựng gói mời vào đội theo PlayerID. Tổng 8 byte: [4..7] PlayerID.
func BuildInvite(playerID uint32) []byte {
	packet := newPacket(8, CommandInviteAdd)
	gsprotocol.PutU32(packet, 4, playerID)
	return packet
}

// BuildInviteByName dựng gói mời vào đội theo TÊN nhân vật.
// Tổng 36 byte: [4..35] chuỗi 32 byte đệm NUL.
//
// Đây là đường chính khi lập tộc/bang: coordinator biết tên từ bảng tài khoản
// nhưng chưa chắc biết PlayerID của người đang ở GameServer khác, còn server thì
// tự tra tên hộ.
func BuildInviteByName(name string) []byte {
	packet := newPacket(4+nameSize, CommandInviteAddName)
	gsprotocol.PutCString(packet, 4, nameSize, name)
	return packet
}

// BuildKickMember dựng gói ĐÁ một thành viên khỏi đội. Tổng 8 byte, giống hệt
// BuildInvite: [4..7] là PlayerID đích (C2S_TEAM_KICK_MEMBER, kprotocol.h:465).
//
// Chỉ ĐỘI TRƯỞNG gửi được. Server tự từ chối nếu người gửi không phải đội trưởng
// hoặc đích không thuộc đội.
func BuildKickMember(playerID uint32) []byte {
	packet := newPacket(8, CommandKickMember)
	gsprotocol.PutU32(packet, 4, playerID)
	return packet
}

// BuildChangeCaptain dựng gói TRAO QUYỀN đội trưởng. Tổng 8 byte:
// [4..7] PlayerID người nhận (C2S_TEAM_CHANGE_CAPTAIN, kprotocol.h:471).
//
// Bốn điều kiện server kiểm, đọc từ KPlayerTeamManager_Client::ApplyTeamChangeCaptain
// (kplayerteammanager_client.cpp:280) — sai một cái là gói bị vứt:
//
//	1. người gửi PHẢI đang là đội trưởng;
//	2. đích KHÔNG được là chính mình;
//	3. đích PHẢI đang là thành viên của đội;
//	4. đích PHẢI đang ONLINE.
//
// Số hiệu lệnh con lấy từ enumTEAM_COMMAND_* (kprotocoldef.h:523) và đã ĐỐI CHIẾU
// CHÉO với các hằng số sẵn có ở tệp này — Dismiss 10, InviteAdd 11,
// InviteAddByName 12, ReplyInvite 13 đều khớp, nên phép đếm không lệch.
func BuildChangeCaptain(playerID uint32) []byte {
	packet := newPacket(8, CommandChangeCaptain)
	gsprotocol.PutU32(packet, 4, playerID)
	return packet
}

// BuildDismiss dựng gói giải tán đội. Tổng 8 byte, tham số bỏ trống.
//
// Chỉ dùng để dọn PT nghi thức khi việc lập tộc/bang thất bại. Lập thành công
// thì chính server giải tán đội (KTeam.DisbandTeam trong OnKinNameResult_GS2).
func BuildDismiss() []byte {
	return newPacket(8, CommandDismiss)
}

// newPacket cấp phát một packet tổ đội chiều client với header đã điền sẵn:
// id protocol, wLength = size-1 và mã lệnh con.
func newPacket(size int, subMessage uint8) []byte {
	packet := make([]byte, size)
	packet[0] = ProtocolC2S
	gsprotocol.PutU16(packet, 1, uint16(size-1))
	packet[3] = subMessage
	return packet
}
