// Package gstong đọc và dựng các gói bang hội (Tong) của GameServer.
//
// Hai message cần dùng, theo enum KE_PTC_TONG_MSG trong
// $OLDSRC\gameworld\include\gc_core\kgc_tongprotocoldef.h:
//
//	0 BASEINFO      TongID, tên bang, tộc bang chủ, phe
//	3 ALL_KIN_INFO  danh sách tộc kèm btTongFigure — NGUỒN SỰ THẬT của chức vụ
//
// Gói xin danh sách tộc lại mang message 4 (MEMBER_INFO). Đó không phải nhầm
// lẫn: client gốc gửi KPtcTongMemberSortInfo với msgId = MEMBER_INFO
// ($OLDSRC ktongmanager_client.cpp:347) và server trả lời bằng ALL_KIN_INFO
// ($OLDSRC kgc_tongmanager_gs.cpp:741).
package gstong

import (
	"errors"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

// Id hai protocol bang hội.
const (
	ProtocolS2C uint8 = 209 // s2c_tong
	ProtocolC2S uint8 = 174 // c2s_tong
)

// Message id.
const (
	MessageBaseInfo   uint8 = 0
	MessageAllKinInfo uint8 = 3
	MessageMemberInfo uint8 = 4
)

// Figure là chức vụ của một TỘC trong bang ($GS\script\tong\tongdef.lua:56).
//
// KHÔNG trùng numbering với enum accounts.TongOffice của Go. Mọi chuyển đổi
// phải đi qua bảng ánh xạ tường minh, không ép kiểu.
type Figure uint8

const (
	FigureElder      Figure = 0 // trưởng lão thường, nhiều tộc cùng giữ được
	FigureMaster     Figure = 1 // bang chủ
	FigureViceMaster Figure = 2 // phó bang chủ
	// 3..7 là trưởng lão chuyên trách, 8..15 tuỳ biến. Bot không đụng tới.
)

// Name trả về tên tiếng Việt của chức vụ, dùng cho log.
func (f Figure) Name() string {
	switch f {
	case FigureElder:
		return "truong_lao"
	case FigureMaster:
		return "bang_chu"
	case FigureViceMaster:
		return "pho_bang_chu"
	}
	return "chuyen_trach"
}

// Kiểu cập nhật của một tộc trong ALL_KIN_INFO (KE_TONG_MEMBER_UPDATE_TYPE).
const (
	updateMin  uint8 = 0
	updateBase uint8 = 1
)

// Kích thước các phần cố định.
const (
	kinFixedSize       = 43 // dwKinId..nKinDataVar
	memberMinSize      = 9  // KOneTongMemberMinInfo
	memberBaseFixed    = 25 // KOneTongMemberInfo chưa tính tên
	deletedKinSkipSize = kinFixedSize + memberBaseFixed + 1
)

// ErrShort báo packet ngắn hơn cấu trúc yêu cầu.
var ErrShort = errors.New("gstong: packet quá ngắn")

// BaseInfo là thông tin cơ bản của bang (message 0).
type BaseInfo struct {
	DataVersion int32
	TongID      gsscript.TongID
	Name        string
	MasterKinID gsscript.KinID
	Camp        gsscript.Camp
}

// KinMember là một thành viên của một tộc trong danh sách bang.
type KinMember struct {
	MemberID gsscript.KinMemberID
	Online   bool
	Figure   uint8 // chức vụ trong TỘC: 1 trưởng, 2 phó, 3 chính thức...
	Name     string
}

// KinEntry là một tộc trong bang.
type KinEntry struct {
	KinID       gsscript.KinID
	Name        string
	TongFigure  Figure
	MemberCount int
	DataVersion int32
	Members     []KinMember
	// Deleted đánh dấu bản ghi báo tộc đã rời bang (nKinDataVar == -1). Đường
	// xin đầy đủ không sinh loại này.
	Deleted bool
}

// Captain trả về tộc trưởng của tộc — chính là target hợp lệ duy nhất của
// ApointAssistant.
func (entry KinEntry) Captain() (KinMember, bool) {
	for _, member := range entry.Members {
		if member.Figure == 1 {
			return member, true
		}
	}
	return KinMember{}, false
}

// AllKinInfo là danh sách tộc trong bang (message 3).
type AllKinInfo struct {
	SelfPower int32
	Kins      []KinEntry
}

// Find tra một tộc theo id.
func (info AllKinInfo) Find(kinID gsscript.KinID) (KinEntry, bool) {
	for _, entry := range info.Kins {
		if entry.KinID == kinID && !entry.Deleted {
			return entry, true
		}
	}
	return KinEntry{}, false
}

// FindName tra một tộc theo tên.
func (info AllKinInfo) FindName(name string) (KinEntry, bool) {
	for _, entry := range info.Kins {
		if entry.Name == name && !entry.Deleted {
			return entry, true
		}
	}
	return KinEntry{}, false
}

// Count trả về số tộc thật sự đang thuộc bang.
func (info AllKinInfo) Count() int {
	count := 0
	for _, entry := range info.Kins {
		if !entry.Deleted {
			count++
		}
	}
	return count
}

// SubMessage trả về message id của một gói bang hội.
func SubMessage(payload []byte) (uint8, bool) {
	if len(payload) < 4 {
		return 0, false
	}
	return payload[3], true
}

// ParseBaseInfo đọc KTongPtcBaseInfo (125 byte).
//
// Struct kế thừa KTongPtcBaseMinInfo nên phần thống kê nằm TRƯỚC id và tên:
//
//	[31..34] nDataVar  [35..38] dwTongId  [39..70] szTong[32]
//	[71..102] szUnion[32]  [103..106] nPresidentKinId
//	[107..110] nPresidentMemberId  [111..114] nMasterKinId  [115] btCamp
func ParseBaseInfo(payload []byte) (BaseInfo, error) {
	if len(payload) < 116 {
		return BaseInfo{}, ErrShort
	}
	return BaseInfo{
		DataVersion: gsprotocol.I32(payload, 31),
		TongID:      gsscript.TongID(gsprotocol.U32(payload, 35)),
		Name:        gsprotocol.CString(payload, 39, 32),
		MasterKinID: gsscript.KinID(gsprotocol.U32(payload, 111)),
		Camp:        gsscript.Camp(gsprotocol.U8(payload, 115)),
	}, nil
}

// ParseAllKinInfo đọc KTongPtcAllKinInfo.
//
//	[4] btSortDataType  [5] btKinCount  [6..9] nSelfPow  [10..13] dwTotalStock
//	[14..] btKinCount bản ghi OneKinInfo
func ParseAllKinInfo(payload []byte) (AllKinInfo, error) {
	const headerSize = 14
	if len(payload) < headerSize {
		return AllKinInfo{}, ErrShort
	}
	info := AllKinInfo{SelfPower: gsprotocol.I32(payload, 6)}
	kinCount := int(gsprotocol.U8(payload, 5))

	offset := headerSize
	for index := 0; index < kinCount; index++ {
		entry, used, err := parseKin(payload[offset:])
		if err != nil {
			return info, err
		}
		info.Kins = append(info.Kins, entry)
		offset += used
	}
	return info, nil
}

func parseKin(data []byte) (KinEntry, int, error) {
	if len(data) < kinFixedSize {
		return KinEntry{}, 0, ErrShort
	}
	entry := KinEntry{
		KinID:       gsscript.KinID(gsprotocol.U32(data, 0)),
		Name:        gsprotocol.CString(data, 4, 32),
		TongFigure:  Figure(gsprotocol.U8(data, 36)),
		MemberCount: int(gsprotocol.U8(data, 37)),
		DataVersion: gsprotocol.I32(data, 39),
	}
	updateType := gsprotocol.U8(data, 38)

	// Tộc đã rời bang: server chỉ ghi id và version -1 nhưng vẫn nhích con trỏ
	// qua trọn sizeof(OneKinInfo), nên phía đọc phải nhích đúng bằng đó.
	if entry.DataVersion == -1 {
		entry.Deleted = true
		if len(data) < deletedKinSkipSize {
			return entry, 0, ErrShort
		}
		return entry, deletedKinSkipSize, nil
	}

	offset := kinFixedSize
	for index := 0; index < entry.MemberCount; index++ {
		member, used, err := parseKinMember(data[offset:], updateType)
		if err != nil {
			return entry, 0, err
		}
		entry.Members = append(entry.Members, member)
		offset += used
	}
	return entry, offset, nil
}

// parseKinMember đọc một thành viên. Kích thước bản ghi PHỤ THUỘC btUpdateType:
// bản rút gọn chỉ có 9 byte và không mang tên lẫn chức vụ.
func parseKinMember(data []byte, updateType uint8) (KinMember, int, error) {
	if len(data) < memberMinSize {
		return KinMember{}, 0, ErrShort
	}
	member := KinMember{
		MemberID: gsscript.KinMemberID(gsprotocol.U32(data, 0)),
		Online:   gsprotocol.U8(data, 4) != 0,
	}
	if updateType == updateMin {
		return member, memberMinSize, nil
	}
	if len(data) < memberBaseFixed+1 {
		return KinMember{}, 0, ErrShort
	}
	nameEnd := memberBaseFixed
	for nameEnd < len(data) && data[nameEnd] != 0 {
		nameEnd++
	}
	if nameEnd >= len(data) {
		return KinMember{}, 0, ErrShort
	}
	member.Figure = gsprotocol.U8(data, 9)
	member.Name = string(data[memberBaseFixed:nameEnd])
	return member, nameEnd + 1, nil
}

// BuildRefresh dựng gói xin thông tin cơ bản của bang (8 byte).
// dataVersion = -1 buộc server gửi bản đầy đủ.
func BuildRefresh(dataVersion int32) []byte {
	packet := make([]byte, 8)
	packet[0] = ProtocolC2S
	gsprotocol.PutU16(packet, 1, 7)
	packet[3] = MessageBaseInfo
	gsprotocol.PutI32(packet, 4, dataVersion)
	return packet
}

// BuildRequestAllKins dựng gói xin TOÀN BỘ danh sách tộc (6 byte).
//
//	[3] = 4 (MEMBER_INFO)  [4] btSortDataType = 0  [5] btKinCount = 0
//
// btKinCount = 0 nghĩa là "tôi chưa biết tộc nào", nên server trả bản đầy đủ
// (btUpdateType = BASE) cho mọi tộc thay vì bản rút gọn.
func BuildRequestAllKins() []byte {
	packet := make([]byte, 6)
	packet[0] = ProtocolC2S
	gsprotocol.PutU16(packet, 1, 5)
	packet[3] = MessageMemberInfo
	return packet
}
