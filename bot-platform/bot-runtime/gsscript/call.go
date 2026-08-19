package gsscript

import (
	"fmt"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// Id hai protocol gọi script.
const (
	ProtocolC2S uint8 = 169 // c2s_scriptcall
	ProtocolS2C uint8 = 204 // s2c_scriptcall
)

// BuildCall dựng gói c2s_scriptcall mang một giá trị Lua.
//
// Khung khớp chính xác với KSCRIPT_REMOTECALL: wProtocolSize = len(buffer) + 2,
// tổng kích thước = wProtocolSize + 1. Server giải mã đúng
// `wProtocolSize - sizeof(wProtocolSize)` byte ($OLDSRC kprotocolmgr.cpp:5274).
func BuildCall(value Value) ([]byte, error) {
	buffer, err := Encode(value)
	if err != nil {
		return nil, err
	}
	packet := make([]byte, 3+len(buffer))
	packet[0] = ProtocolC2S
	gsprotocol.PutU16(packet, 1, uint16(len(buffer)+2))
	copy(packet[3:], buffer)
	return packet, nil
}

// ParseCall đọc phần Lua trong một gói s2c_scriptcall.
func ParseCall(payload []byte) (Value, error) {
	if len(payload) < 3 {
		return Value{}, ErrTruncated
	}
	size := int(gsprotocol.U16(payload, 1))
	if size < 2 {
		return Value{}, fmt.Errorf("gsscript: wProtocolSize=%d quá nhỏ", size)
	}
	end := 3 + (size - 2)
	if end > len(payload) {
		// Khung ngoài đã được gsprotocol.Stream cắt đúng, nên tình huống này là
		// dấu hiệu bảng kích thước lệch chứ không phải gói chưa về đủ.
		return Value{}, fmt.Errorf("gsscript: gói khai báo %d byte nhưng chỉ có %d", size-2, len(payload)-3)
	}
	return Decode(payload[3:end])
}

// -----------------------------------------------------------------------------
// Allowlist lệnh. Mỗi lệnh một hàm dựng riêng, tham số có kiểu riêng.
//
// KHÔNG có hàm nào nhận tên hàm Lua dạng chuỗi tự do. Đó là chủ ý: kênh này gọi
// thẳng vào dispatcher c2s của server, nên một API "gửi lệnh bất kỳ" lộ ra
// admin HTTP là mở toang cả server.
// -----------------------------------------------------------------------------

const (
	commandKin            = "KinCmd"
	commandTong           = "TongCmd"
	commandRelation       = "RelationCmd"
	commandUnlimitedTrans = "UseUnlimitedTrans"
)

// BuildUseUnlimitedTrans builds the official client call used by the unlimited
// teleport talisman. The GS validates both the destination and item ownership.
func BuildUseUnlimitedTrans(mapID int32) ([]byte, error) {
	if mapID <= 0 {
		return nil, fmt.Errorf("gsscript: teleport map id must be positive, got %d", mapID)
	}
	return BuildCall(Table(Str(commandUnlimitedTrans), Int(mapID)))
}

// relationTypeTmpFriend là Player.emKPLAYERRELATION_TYPE_TMPFRIEND của server
// ($GS\script\player\define.lua): quan hệ MỘT CHIỀU, A thêm B làm hảo hữu.
// Cả hai bên cùng thêm nhau thì server tự nâng thành BIDFRIEND (hai chiều) —
// không có bước xác nhận riêng như lời mời tộc/bang.
const relationTypeTmpFriend int32 = 0

// BuildKinCreate dựng {"KinCmd", "CreateKin", kinName, camp}.
//
// Giữ dạng cũ cho caller tương thích. Luồng cần đối chiếu callback phải dùng
// BuildKinCreateAttempt để tránh nhận nhầm kết quả của một lần gửi trước.
func BuildKinCreate(name string, camp Camp) ([]byte, error) {
	if err := validateKinCreate(name, camp); err != nil {
		return nil, err
	}
	return BuildCall(Table(Str(commandKin), Str("CreateKin"), Str(name), Int(int32(camp))))
}

// BuildKinCreateAttempt dựng {"KinCmd", "CreateKin", kinName, camp, attempt}.
// attempt phải dương và được GS/GC trả nguyên vẹn trong CreateKinResult_C2.
func BuildKinCreateAttempt(name string, camp Camp, attempt int32) ([]byte, error) {
	if err := validateKinCreate(name, camp); err != nil {
		return nil, err
	}
	if attempt <= 0 {
		return nil, fmt.Errorf("gsscript: Kin create attempt phải dương, nhận %d", attempt)
	}
	return BuildCall(Table(Str(commandKin), Str("CreateKin"), Str(name),
		Int(int32(camp)), Int(attempt)))
}

func validateKinCreate(name string, camp Camp) error {
	if !camp.Valid() {
		return fmt.Errorf("gsscript: camp %d không hợp lệ (phải 1..3)", camp)
	}
	if name == "" {
		return fmt.Errorf("gsscript: tên tộc rỗng")
	}
	return nil
}

// BuildKinInvite dựng {"KinCmd", "InviteAdd", targetPlayerID, targetName}.
//
// Tên nhân vật giúp server định tuyến lời mời đến đúng GS và đối chiếu PlayerID.
func BuildKinInvite(target PlayerID, targetName string) ([]byte, error) {
	if target == 0 {
		return nil, fmt.Errorf("gsscript: PlayerID đích bằng 0")
	}
	if targetName == "" {
		return nil, fmt.Errorf("gsscript: tên nhân vật đích rỗng")
	}
	return BuildCall(Table(Str(commandKin), Str("InviteAdd"),
		Uint32(uint32(target)), Str(targetName)))
}

// BuildKinInviteReply dựng {"KinCmd", "InviteAddReply", kinID, inviterMemberID, 1}.
//
// inviter là Kin MemberID của NGƯỜI MỜI, không phải PlayerID: server dùng nó để
// gọi cKin.GetMember(nInvitorId).
func BuildKinInviteReply(kin KinID, inviter KinMemberID, accept bool) ([]byte, error) {
	if kin == 0 || inviter == 0 {
		return nil, fmt.Errorf("gsscript: kinID=%d memberID=%d không hợp lệ", kin, inviter)
	}
	return BuildCall(Table(Str(commandKin), Str("InviteAddReply"),
		Uint32(uint32(kin)), Uint32(uint32(inviter)), Int(boolToInt(accept))))
}

// BuildKinMember2Regular dựng {"KinCmd", "Member2Regular", kinID, memberID}.
func BuildKinMember2Regular(kin KinID, member KinMemberID) ([]byte, error) {
	if kin == 0 || member == 0 {
		return nil, fmt.Errorf("gsscript: kinID=%d memberID=%d không hợp lệ", kin, member)
	}
	return BuildCall(Table(Str(commandKin), Str("Member2Regular"),
		Uint32(uint32(kin)), Uint32(uint32(member))))
}

// BuildKinSetAssistant dựng {"KinCmd", "SetAssistant", memberID}.
//
// MỘT tham số: server lấy kinID từ chính người gọi (me.GetKinMember).
func BuildKinSetAssistant(member KinMemberID) ([]byte, error) {
	if member == 0 {
		return nil, fmt.Errorf("gsscript: memberID bằng 0")
	}
	return BuildCall(Table(Str(commandKin), Str("SetAssistant"), Uint32(uint32(member))))
}

// BuildKinFireAssistant dựng {"KinCmd", "FireAssistant", memberID}.
//
// Chỉ dùng khi chính sách cho phép thay tộc phó; mặc định bot không gọi.
func BuildKinFireAssistant(member KinMemberID) ([]byte, error) {
	if member == 0 {
		return nil, fmt.Errorf("gsscript: memberID bằng 0")
	}
	return BuildCall(Table(Str(commandKin), Str("FireAssistant"), Uint32(uint32(member))))
}

// BuildTongCreate dựng {"TongCmd", "CreateTong", tongName, camp}.
func BuildTongCreate(name string, camp Camp) ([]byte, error) {
	if !camp.Valid() {
		return nil, fmt.Errorf("gsscript: camp %d không hợp lệ (phải 1..3)", camp)
	}
	if name == "" {
		return nil, fmt.Errorf("gsscript: tên bang rỗng")
	}
	return BuildCall(Table(Str(commandTong), Str("CreateTong"), Str(name), Int(int32(camp))))
}

// BuildTongInvite dựng {"TongCmd", "InviteAdd", targetKinLeaderPlayerID}.
func BuildTongInvite(target PlayerID) ([]byte, error) {
	if target == 0 {
		return nil, fmt.Errorf("gsscript: PlayerID đích bằng 0")
	}
	return BuildCall(Table(Str(commandTong), Str("InviteAdd"), Uint32(uint32(target))))
}

// BuildTongAdmitKin dựng {"TongCmd", "JoinReply", kinID, captainMemberID, 1} —
// đường ĐƯA THẲNG một tộc vào bang, do chính bang chủ gửi.
//
// Vì sao phải có đường này thay cho cặp InviteAdd/InviteAddReply: cả hai vế của
// lời mời đều đi qua KPlayer.GetPlayerObjById(nPlayerId), mà hàm đó CHỈ tìm
// được người chơi đang nằm trên CÙNG MỘT GameServer. Tong:InviteAdd_GS1 trả về 0
// trong im lặng khi không tìm thấy (tonglogic_gs.lua:528-531), nên bang chủ
// không hề biết lời mời rơi mất.
//
// Đo trên phase16 (19/08/2026, 02:33-02:57): 39 lần ORG_INVITE_SENT type=tong,
// ĐÚNG 2 lần ORG_INVITE_ACCEPTED type=tong và 0 lần ORG_INVITE_REJECTED. Không
// có lời từ chối nào nghĩa là callback Tong:InviteAdd_C2 chưa từng tới nơi, chứ
// không phải tới rồi bị loại. Với 8 GameServer và tộc trưởng đã phân tán về
// thôn nhà sau nghi thức, xác suất trùng máy chủ đúng bằng 1/8 — 39 * 1/8 ~ 5,
// khớp với 2 lần thành công quan sát được. Đây chính là hiện tượng người vận
// hành mô tả: "không vào được bang nếu không phải trong tộc của bang chủ".
//
// Tong:JoinReply_GS1(nKinId, nMemberId, nAccept) thì KHÔNG cần thế. Trên nhánh
// chấp nhận (nAccept == 1) nó chỉ đọc KKin.GetKin(nKinId) — dữ liệu tộc do
// GameCenter đồng bộ cho mọi GameServer — rồi kiểm quyền của CHÍNH bang chủ
// (CheckSelfRight ... POW_RECRUIT), kiểm người được nêu là tộc trưởng/tộc phó
// (Kin:HaveFigure(nKinId, nMemberId, 2)), kiểm trần MAX_KIN_NUM, và gọi
// GCExcute{"Tong:KinAdd_GC", nTongId, nKinId}. Biến cPlayer chỉ được dùng trong
// nhánh TỪ CHỐI để nhắn tin, nên nó không chặn gì ở đây.
//
// Hệ quả: tộc trưởng đích không cần online, không cần cùng máy chủ, và không
// cần bấm chấp nhận. Nơi gọi vẫn phải tự chứng minh tộc đó nằm trong cấu hình
// của bang và chưa thuộc bang nào — server không kiểm hộ điều đó ở đây.
func BuildTongAdmitKin(kin KinID, captain KinMemberID) ([]byte, error) {
	if kin == 0 || captain == 0 {
		return nil, fmt.Errorf("gsscript: kinID=%d captainMemberID=%d không hợp lệ", kin, captain)
	}
	return BuildCall(Table(Str(commandTong), Str("JoinReply"),
		Uint32(uint32(kin)), Uint32(uint32(captain)), Int(1)))
}

// BuildTongInviteReply dựng {"TongCmd", "InviteAddReply", inviterPlayerID, 1}.
//
// Khác hẳn bên tộc: tham số là PLAYERID của người mời, vì server gọi
// KPlayer.GetPlayerObjById(nPlayerId) rồi đọc cPlayer.dwTongId.
func BuildTongInviteReply(inviter PlayerID, accept bool) ([]byte, error) {
	if inviter == 0 {
		return nil, fmt.Errorf("gsscript: PlayerID người mời bằng 0")
	}
	return BuildCall(Table(Str(commandTong), Str("InviteAddReply"),
		Uint32(uint32(inviter)), Int(boolToInt(accept))))
}

// tongFigureViceMaster là server figure của Phó bang chủ (Tong.CAPTAIN_VICEMASTER).
//
// Hằng số compile-time, cố ý KHÔNG cho cấu hình: server không kiểm khoảng hợp lệ
// của tham số này, nên một con số sai lọt từ file cấu hình sẽ gán chức vụ bừa.
const tongFigureViceMaster int32 = 2

// BuildTongSetViceMaster dựng {"TongCmd", "ApointAssistant", 2, kinID, captainMemberID}.
//
// Tên hàm giữ nguyên lỗi chính tả MỘT chữ 'p' của server; đổi thành
// "AppointAssistant" là dispatcher không tìm thấy và lệnh rơi vào im lặng.
//
// captain là Kin MemberID của TỘC TRƯỞNG tộc đích, đọc từ ALL_KIN_INFO. Nơi gọi
// phải chứng minh trước rằng tộc đó thuộc đúng bang của mình: server bỏ kiểm tra
// đó (xem docs/phase3/01-kiem-chung.md §2.6).
func BuildTongSetViceMaster(kin KinID, captain KinMemberID) ([]byte, error) {
	if kin == 0 || captain == 0 {
		return nil, fmt.Errorf("gsscript: kinID=%d captainMemberID=%d không hợp lệ", kin, captain)
	}
	return BuildCall(Table(Str(commandTong), Str("ApointAssistant"),
		Int(tongFigureViceMaster), Uint32(uint32(kin)), Uint32(uint32(captain))))
}

// BuildRelationAddFriend dựng {"RelationCmd", "AddRelation_C2S", targetName, 0}.
//
// Server: Relation:AddRelation_C2S(szDstName, nType, nRole) đăng ký ở
// Relation.tbc2sFun["AddRelation_C2S"], dispatch qua c2s:RelationCmd
// ($GS\script\misc\c2scall.lua:330) — cùng cơ chế scriptcall với KinCmd/TongCmd.
//
// nRole bỏ trống: hàm Lua tự mặc định 1 (chủ vị) khi không truyền. Không cần
// target đã online theo catalog — server tự từ chối bằng tin nhắn
// "không có trên mạng" nếu sai, bot không tự đoán trạng thái đó.
func BuildRelationAddFriend(targetName string) ([]byte, error) {
	return BuildRelationAddFriendRequest(targetName, 0)
}

// BuildRelationAddFriendRequest adds a positive request identity to the normal
// Relation RPC. Patched GS/GC scripts echo it in Relation:BotAddResult_C2 so a
// delayed result cannot complete a newer retry or reconnect generation.
func BuildRelationAddFriendRequest(targetName string, requestID uint32) ([]byte, error) {
	if targetName == "" {
		return nil, fmt.Errorf("gsscript: tên người nhận hảo hữu rỗng")
	}
	if requestID == 0 {
		return BuildCall(Table(Str(commandRelation), Str("AddRelation_C2S"),
			Str(targetName), Int(relationTypeTmpFriend)))
	}
	return BuildCall(Table(Str(commandRelation), Str("AddRelation_C2S"),
		Str(targetName), Int(relationTypeTmpFriend), Int(1), Uint32(requestID)))
}

// BuildOrganizationMembershipQuery asks GS for the caller's authoritative Kin
// and Tong identity. It replaces the unsafe inference that packet silence after
// login means KinID=0.
func BuildOrganizationMembershipQuery(requestID uint32) ([]byte, error) {
	if requestID == 0 {
		return nil, fmt.Errorf("gsscript: membership request id bằng 0")
	}
	return BuildCall(Table(Str(commandRelation), Str("BotMembershipQuery_C2S"),
		Uint32(requestID)))
}

func boolToInt(value bool) int32 {
	if value {
		return 1
	}
	return 0
}

// -----------------------------------------------------------------------------
// Callback nhận về
// -----------------------------------------------------------------------------

// Callback là một lời gọi script từ server, đã tách tên hàm khỏi tham số.
type Callback struct {
	// Name là phần tử đầu tiên, ví dụ "Kin:InviteAdd_C2".
	Name string
	// Args là các phần tử còn lại.
	Args []Value
	// Raw giữ nguyên giá trị đã giải mã, dùng cho log.
	Raw Value
}

// CallbackEvent is the immutable dispatch view of one decoded server script
// callback. Consumers receive accessors rather than the decoded slices so one
// subscriber cannot mutate data observed by another subscriber.
type CallbackEvent struct {
	callback Callback
}

// ParseCallback decodes protocol 204 exactly once and returns a fan-out-safe
// event. A structurally valid Lua value that is not a callback is rejected.
func ParseCallback(payload []byte) (CallbackEvent, error) {
	value, err := ParseCall(payload)
	if err != nil {
		return CallbackEvent{}, err
	}
	event, ok := CallbackEventFromValue(value)
	if !ok {
		return CallbackEvent{}, fmt.Errorf("gsscript: decoded value is not a callback: %s", value.String())
	}
	return event, nil
}

// CallbackEventFromValue wraps an already-decoded callback, including the
// script payload embedded in the Kin protocol, without decoding it again.
func CallbackEventFromValue(value Value) (CallbackEvent, bool) {
	callback, ok := AsCallback(value)
	if !ok {
		return CallbackEvent{}, false
	}
	return CallbackEvent{callback: callback}, true
}

func (event CallbackEvent) Name() string { return event.callback.Name }

func (event CallbackEvent) Int(index int) (int32, bool) {
	return event.callback.Int(index)
}

func (event CallbackEvent) Uint32(index int) (uint32, bool) {
	return event.callback.Uint32(index)
}

func (event CallbackEvent) String(index int) (string, bool) {
	return event.callback.String(index)
}

// DebugString is bounded by Value.String and is intended only for diagnostics.
func (event CallbackEvent) DebugString() string {
	return event.callback.Raw.String()
}

// Int đọc tham số thứ index (đếm từ 0) dưới dạng số nguyên.
func (c Callback) Int(index int) (int32, bool) {
	if index < 0 || index >= len(c.Args) {
		return 0, false
	}
	return valueAsInt32(c.Args[index])
}

// Uint32 reads IDs that the server may encode as Lua numbers above MaxInt32.
func (c Callback) Uint32(index int) (uint32, bool) {
	if index < 0 || index >= len(c.Args) {
		return 0, false
	}
	return valueAsUint32(c.Args[index])
}

// String đọc tham số thứ index dưới dạng chuỗi.
func (c Callback) String(index int) (string, bool) {
	if index < 0 || index >= len(c.Args) || c.Args[index].Kind != KindString {
		return "", false
	}
	return c.Args[index].Str, true
}

// AsCallback diễn giải một giá trị đã giải mã thành lời gọi hàm. Server luôn gửi
// dạng {"Ten:Ham", tham số...}.
func AsCallback(value Value) (Callback, bool) {
	if value.Kind != KindTable || len(value.Array) == 0 {
		return Callback{}, false
	}
	name, ok := value.StringField(0)
	if !ok {
		return Callback{}, false
	}
	return Callback{Name: name, Args: value.Array[1:], Raw: value}, true
}
