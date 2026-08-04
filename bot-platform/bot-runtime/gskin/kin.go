// Package gskin đọc và dựng các gói tộc (Kin) của GameServer.
//
// Ba message quan trọng, theo enum KE_PTC_KIN_MSG trong
// $OLDSRC\gameworld\include\gc_core\kgc_kinprotocoldef.h:
//
//	0 BASEINFO     danh sách thành viên đầy đủ — NGUỒN SỰ THẬT
//	2 CLIENTEXCUTE callback Lua, chỉ để đánh thức FSM
//	4 KINSTATE     KinID / MemberID / TongID / chức vụ của chính mình
//
// Bản ghi thành viên có ĐỘ DÀI THAY ĐỔI: 19 byte cố định rồi tới tên kết thúc
// NUL. Client gốc đi tuần tự bằng `szName + strlen + 1`
// ($OLDSRC kkinmanager_client.cpp:193), và parser ở đây cũng vậy — nhân chỉ số
// theo một kích thước cố định sẽ đọc lệch ngay từ thành viên thứ hai.
package gskin

import (
	"errors"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

// Id hai protocol tộc.
const (
	ProtocolS2C uint8 = 208 // s2c_kin
	ProtocolC2S uint8 = 173 // c2s_kin
)

// Message id.
const (
	MessageBaseInfo      uint8 = 0
	MessageMinInfo       uint8 = 1
	MessageClientExecute uint8 = 2
	MessageKinState      uint8 = 4
)

// Figure là chức vụ trong tộc ($GS\script\kin\kindef.lua:53).
type Figure uint8

const (
	FigureNone      Figure = 0
	FigureCaptain   Figure = 1 // tộc trưởng
	FigureAssistant Figure = 2 // tộc phó
	FigureRegular   Figure = 3 // thành viên chính thức
	FigureSigned    Figure = 4 // thành viên ký danh
	FigureRetire    Figure = 5 // thành viên danh dự
)

// Name trả về tên tiếng Việt của chức vụ, dùng cho log.
func (f Figure) Name() string {
	switch f {
	case FigureCaptain:
		return "toc_truong"
	case FigureAssistant:
		return "toc_pho"
	case FigureRegular:
		return "chinh_thuc"
	case FigureSigned:
		return "ky_danh"
	case FigureRetire:
		return "danh_du"
	}
	return "khong"
}

// memberFixedSize là phần cố định của KPtcKinMemberInfo, chưa tính tên.
const memberFixedSize = 19

// ErrShort báo packet ngắn hơn cấu trúc yêu cầu.
var ErrShort = errors.New("gskin: packet quá ngắn")

// Member là một dòng trong danh sách thành viên tộc.
type Member struct {
	MemberID gsscript.KinMemberID
	PlayerID gsscript.PlayerID
	Online   bool
	Figure   Figure
	Level    uint8
	Name     string
}

// BaseInfo là bản chụp đầy đủ của một tộc (message 0).
type BaseInfo struct {
	DataVersion uint16
	KinID       gsscript.KinID
	Name        string
	Camp        gsscript.Camp
	MemberCount int
	Members     []Member
}

// Captain trả về tộc trưởng trong danh sách.
func (info BaseInfo) Captain() (Member, bool) { return info.findFigure(FigureCaptain) }

// Assistant trả về tộc phó hiện tại, nếu có.
func (info BaseInfo) Assistant() (Member, bool) { return info.findFigure(FigureAssistant) }

func (info BaseInfo) findFigure(figure Figure) (Member, bool) {
	for _, member := range info.Members {
		if member.Figure == figure {
			return member, true
		}
	}
	return Member{}, false
}

// FindPlayer tra một thành viên theo PlayerID thật.
func (info BaseInfo) FindPlayer(playerID gsscript.PlayerID) (Member, bool) {
	for _, member := range info.Members {
		if member.PlayerID == playerID {
			return member, true
		}
	}
	return Member{}, false
}

// FindName tra một thành viên theo tên nhân vật, phân biệt hoa thường đúng như
// server lưu.
func (info BaseInfo) FindName(name string) (Member, bool) {
	for _, member := range info.Members {
		if member.Name == name {
			return member, true
		}
	}
	return Member{}, false
}

// Occupancy trả về số thành viên tính vào giới hạn của server: chính thức cộng
// ký danh, đúng công thức Kin:_CheckMemberCount.
func (info BaseInfo) Occupancy() int {
	count := 0
	for _, member := range info.Members {
		switch member.Figure {
		case FigureCaptain, FigureAssistant, FigureRegular, FigureSigned:
			count++
		}
	}
	return count
}

// State là trạng thái tộc của chính bot (message 4), đúng 26 byte.
type State struct {
	KinID    gsscript.KinID
	MemberID gsscript.KinMemberID
	TongID   gsscript.TongID
	Figure   Figure
}

// SubMessage trả về message id của một gói tộc.
func SubMessage(payload []byte) (uint8, bool) {
	if len(payload) < 4 {
		return 0, false
	}
	return payload[3], true
}

// ParseState đọc KPtcSelfKinState.
//
//	[4..7] KinId  [8..11] KinMemberId  [12..15] TongId
//	[16..19] UnionId  [20..23] ApplyQuitTime  [24] Figure  [25] QuitVote
func ParseState(payload []byte) (State, error) {
	if len(payload) < 26 {
		return State{}, ErrShort
	}
	return State{
		KinID:    gsscript.KinID(gsprotocol.U32(payload, 4)),
		MemberID: gsscript.KinMemberID(gsprotocol.U32(payload, 8)),
		TongID:   gsscript.TongID(gsprotocol.U32(payload, 12)),
		Figure:   Figure(gsprotocol.U8(payload, 24)),
	}, nil
}

// ParseBaseInfo đọc KPtcKinInfo.
//
//	[4..5] wDataVer  [6..9] dwKinId  [10..41] szKin[32]
//	[42..45] nTotalRepute  [46..49] nSelfRepute
//	[50] btCamp  [51] btMemberCount  [52] btQuitVote  [53..56] dwApplyQuitTime
//	[57..] danh sách thành viên, rồi chuỗi thông báo tộc
func ParseBaseInfo(payload []byte) (BaseInfo, error) {
	const headerSize = 57
	if len(payload) < headerSize {
		return BaseInfo{}, ErrShort
	}
	info := BaseInfo{
		DataVersion: gsprotocol.U16(payload, 4),
		KinID:       gsscript.KinID(gsprotocol.U32(payload, 6)),
		Name:        gsprotocol.CString(payload, 10, 32),
		Camp:        gsscript.Camp(gsprotocol.U8(payload, 50)),
		MemberCount: int(gsprotocol.U8(payload, 51)),
	}

	offset := headerSize
	for index := 0; index < info.MemberCount; index++ {
		member, used, err := parseMember(payload[offset:])
		if err != nil {
			// Danh sách cắt giữa chừng: giữ những gì đã đọc được và báo lỗi lên,
			// nơi gọi sẽ xin lại thay vì tin vào một roster thiếu.
			return info, err
		}
		info.Members = append(info.Members, member)
		offset += used
	}
	return info, nil
}

func parseMember(data []byte) (Member, int, error) {
	if len(data) < memberFixedSize+1 {
		return Member{}, 0, ErrShort
	}
	nameEnd := memberFixedSize
	for nameEnd < len(data) && data[nameEnd] != 0 {
		nameEnd++
	}
	if nameEnd >= len(data) {
		return Member{}, 0, ErrShort
	}
	member := Member{
		MemberID: gsscript.KinMemberID(gsprotocol.U32(data, 0)),
		PlayerID: gsscript.PlayerID(gsprotocol.U32(data, 4)),
		Online:   gsprotocol.U8(data, 8) != 0,
		Figure:   Figure(gsprotocol.U8(data, 9)),
		Level:    gsprotocol.U8(data, 12),
		Name:     string(data[memberFixedSize:nameEnd]),
	}
	return member, nameEnd + 1, nil
}

// ParseClientExecute đọc phần Lua trong message 2.
//
//	[3] = 2, [4..] buffer dài wProtocolSize - 3
//
// Kích thước lấy đúng công thức của client gốc:
// wProtocolSize - sizeof(KPtcKinClientExcute) + 2, với sizeof = 5.
func ParseClientExecute(payload []byte) (gsscript.Value, error) {
	if len(payload) < 4 {
		return gsscript.Value{}, ErrShort
	}
	size := int(gsprotocol.U16(payload, 1))
	end := 4 + (size - 3)
	if size < 3 || end > len(payload) {
		return gsscript.Value{}, ErrShort
	}
	return gsscript.Decode(payload[4:end])
}

// BuildRefresh dựng gói xin lại thông tin tộc (KPtcApplySelfKinInfo, 8 byte).
//
// dataVersion = -1 buộc server gửi BASEINFO đầy đủ. Đây là đường DUY NHẤT đáng
// tin sau Member2Regular: nhánh đó không tăng KinDataVer, nên xin bằng version
// hiện tại chỉ nhận lại MININFO và roster cũ.
func BuildRefresh(dataVersion int32) []byte {
	packet := make([]byte, 8)
	packet[0] = ProtocolC2S
	gsprotocol.PutU16(packet, 1, 7)
	packet[3] = MessageBaseInfo
	gsprotocol.PutI32(packet, 4, dataVersion)
	return packet
}

// BuildRefreshFull là BuildRefresh(-1), viết riêng cho dễ đọc ở nơi gọi.
func BuildRefreshFull() []byte { return BuildRefresh(-1) }
