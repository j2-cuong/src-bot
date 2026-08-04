package gsscript

// Năm loại ID trong luồng tộc/bang đều là số nguyên 32 bit, và ba trong số đó
// thường xuyên bị dùng lẫn vì trông giống hệt nhau. Khai báo kiểu riêng để trình
// biên dịch chặn việc truyền nhầm — đây là lớp bảo vệ rẻ nhất và chắc nhất.
//
// Bảng đối chiếu đầy đủ ở docs/phase3/02-payload-protocol.md §3.
type (
	// PlayerID là mã người chơi thật, lấy từ dwOwnerId trong KNPC_SYNC. Dùng để
	// mời vào tổ đội, mời vào tộc, mời tộc vào bang.
	PlayerID uint32

	// KinID là mã tộc, lấy từ KINSTATE hoặc BASEINFO.
	KinID uint32

	// KinMemberID là mã thành viên NỘI BỘ trong một tộc
	// (KPtcKinMemberInfo.nMemberId). Nó KHÔNG phải PlayerID.
	KinMemberID uint32

	// TongID là mã bang hội.
	TongID uint32
)

// Camp là trận doanh của nhân vật: 1 Tống, 2 Kim, 3 trung lập. 0 nghĩa là chưa
// chọn phe, và server từ chối mọi thao tác lập tộc/lập bang khi camp bằng 0.
type Camp uint8

// Valid cho biết camp đã đủ điều kiện lập tộc/lập bang chưa.
func (c Camp) Valid() bool { return c >= 1 && c <= 3 }
