// Package organization điều phối việc lập tộc và bang hội cho toàn bộ đàn bot.
//
// Vì sao phải là MỘT bộ điều phối dùng chung chứ không phải logic trong từng
// phiên: chọn ba người đi lập tộc cùng tộc trưởng đòi hỏi nhìn thấy trạng thái
// của nhiều phiên cùng lúc — ai đang online, ai đủ cấp, ai đã có tộc. Mỗi phiên
// chỉ nhìn được chính nó.
//
// Cách dùng: mỗi bot gọi Coordinator.Plan trong nhịp Tick của mình, nhận về tối
// đa một việc phải làm, rồi TỰ gửi gói qua socket của chính nó. Coordinator
// không bao giờ giữ socket và không tự gửi gì — như vậy không có chuyện một
// goroutine lạ chen gói vào giữa luồng của phiên khác.
package organization

import "time"

// Config gom mọi tham số của phần tổ chức.
//
// Các con số ép cứng (server figure, tên hàm RPC) KHÔNG nằm ở đây: chúng là
// hằng số compile-time trong gsscript, vì server không kiểm khoảng hợp lệ và
// một giá trị sai lọt từ file cấu hình sẽ gán chức vụ bừa.
type Config struct {
	// Enabled là công tắc tổng. Tắt thì coordinator không cấp việc gì, nhưng vẫn
	// đọc và ghi log trạng thái tộc/bang quan sát được.
	Enabled bool
	// TeamEnabled cho phép dựng và duy trì PT ổn định theo catalog tài khoản.
	// PT nghi thức lập Tộc/Bang vẫn do CreateEnabled điều khiển.
	TeamEnabled bool
	// RequireTeamSnapshot makes TeamID=0 actionable only after SELF_INFO proves
	// that the character is not in a team. Runtime enables this login safeguard.
	RequireTeamSnapshot bool
	// CreateEnabled cho phép gửi CreateKin / CreateTong.
	CreateEnabled bool
	// InviteEnabled cho phép mời vào tộc / mời tộc vào bang và tự chấp nhận.
	InviteEnabled bool
	// PromotionEnabled cho phép chuyển thành viên ký danh lên chính thức.
	PromotionEnabled bool
	// OfficeEnabled cho phép bổ nhiệm tộc phó và phó bang chủ.
	OfficeEnabled bool
	// TravelEnabled cho phép tộc trưởng/bang chủ tự đi Dương Châu.
	TravelEnabled bool
	// CashGrantEnabled cho phép xin cấp bạc.
	CashGrantEnabled bool
	// FriendshipEnabled cho phép mọi thành viên trong cùng tộc tự kết bạn
	// (hảo hữu) với nhau. Server không đòi điều kiện này để lập tộc/mời (kiểm
	// tra độ thân mật đã bị comment — xem docs/phase3/01-kiem-chung.md §2.3),
	// đây là chính sách RIÊNG của bot theo yêu cầu nghiệp vụ.
	FriendshipEnabled bool

	// ReplaceOffice cho phép thay người đang giữ chức vụ khác cấu hình.
	//
	// Mặc định TẮT. Server tự hạ người cũ khi bổ nhiệm người mới, nên bật cờ này
	// nghĩa là chấp nhận việc bot cướp chức của một nhân vật ngoài dự kiến.
	ReplaceOffice bool

	// KinPartySize là số người TỐI THIỂU trong PT nghi thức lập tộc, gồm cả
	// tộc trưởng. Coordinator vẫn gom thêm thành viên online+rảnh thuộc PT cấu
	// hình của tộc trưởng, tối đa 6; mặc định 1 nên không chờ người offline.
	KinPartySize int
	// TongPartySize là số tộc trưởng trong PT nghi thức lập bang, gồm cả bang chủ.
	TongPartySize int
	// KinCreateMinLevel là cấp tối thiểu để lập tộc ($GS kinnpc.lua).
	KinCreateMinLevel byte
	// KinInviteMinLevel là cấp tối thiểu để được mời vào tộc.
	KinInviteMinLevel byte
	// ServerKinCap là giới hạn thành viên một tộc phía server (MEMBER_LIMITED).
	ServerKinCap int
	// TongKinCap là số tộc tối đa một bang (MAX_KIN_NUM).
	TongKinCap int

	// CashCreateKin / CashCreateTong là số bạc phải mang trên người.
	CashCreateKin  uint64
	CashCreateTong uint64

	// Toạ độ điểm tập kết: NPC Đặc sứ Võ Lâm Minh Chủ ở Dương Châu.
	YangzhouMapID   int32
	EnvoyTemplateID uint16
	EnvoyX          int32
	EnvoyY          int32
	// EnvoyRadius là bán kính MPS coi như đã tập kết xong.
	EnvoyRadius float64
	// DriverTemplateID là NPC Xa Phu.
	DriverTemplateID uint16
	// RequireYangzhou bắt buộc đứng ở Dương Châu trước khi lập tộc/bang. Server
	// không kiểm map, đây là chính sách của bot.
	RequireYangzhou bool

	// Các mốc thời gian.
	PartyAssembleTimeout time.Duration
	TravelTimeout        time.Duration
	CashTimeout          time.Duration
	CreateTimeout        time.Duration
	SyncTimeout          time.Duration
	InviteInterval       time.Duration
	InviteTTL            time.Duration
	PromoteInterval      time.Duration
	AssistantCooldown    time.Duration
	RefreshInterval      time.Duration
	ActionInterval       time.Duration
	// FriendshipInterval là giãn cách tối thiểu giữa hai lần MỘT nhân vật gửi
	// AddRelation_C2S, để một tộc đông người không dồn cả loạt lệnh vào một nhịp.
	FriendshipInterval time.Duration
	// TeamRecreateDelay is the admin-requested quiet period after a full dismiss.
	TeamRecreateDelay time.Duration
}

// DefaultConfig trả về cấu hình mặc định, khớp hằng số của server đang chạy.
func DefaultConfig() Config {
	return Config{
		Enabled:           false,
		TeamEnabled:       true,
		CreateEnabled:     true,
		InviteEnabled:     true,
		PromotionEnabled:  true,
		OfficeEnabled:     true,
		TravelEnabled:     true,
		CashGrantEnabled:  true,
		FriendshipEnabled: true,
		ReplaceOffice:     false,

		KinPartySize:      1,
		TongPartySize:     3,
		KinCreateMinLevel: 50,
		KinInviteMinLevel: 10,
		ServerKinCap:      42,
		TongKinCap:        4,

		CashCreateKin:  500000,
		CashCreateTong: 3000000,

		YangzhouMapID:    26,
		EnvoyTemplateID:  2606,
		EnvoyX:           50368,
		EnvoyY:           107968,
		EnvoyRadius:      600,
		DriverTemplateID: 2597,
		RequireYangzhou:  true,

		PartyAssembleTimeout: 120 * time.Second,
		TravelTimeout:        180 * time.Second,
		CashTimeout:          60 * time.Second,
		CreateTimeout:        45 * time.Second,
		SyncTimeout:          30 * time.Second,
		InviteInterval:       3 * time.Second,
		InviteTTL:            5 * time.Minute,
		PromoteInterval:      time.Second,
		AssistantCooldown:    time.Hour,
		RefreshInterval:      10 * time.Second,
		ActionInterval:       2 * time.Second,
		FriendshipInterval:   3 * time.Second,
		TeamRecreateDelay:    10 * time.Minute,
	}
}

// Validate chặn những cấu hình chắc chắn không bao giờ chạy được.
//
// Kiểm ở lúc khởi động chứ không lúc chạy: một PT hai người thì server từ chối
// trong im lặng, và không có cách nào phân biệt với hàng chục lý do thất bại
// khác khi đọc log.
func (config Config) Validate() error {
	if config.KinPartySize < 1 || config.KinPartySize > 6 {
		return configError("KinPartySize phải trong khoảng 1..6")
	}
	if config.TongPartySize < 3 || config.TongPartySize > 6 {
		return configError("TongPartySize phải trong khoảng 3..6")
	}
	if config.ServerKinCap < 1 {
		return configError("ServerKinCap phải >= 1")
	}
	if config.TongKinCap < 1 {
		return configError("TongKinCap phải >= 1")
	}
	if config.TeamRecreateDelay < 0 {
		return configError("TeamRecreateDelay phải >= 0")
	}
	if config.FriendshipInterval < 0 {
		return configError("FriendshipInterval phải >= 0")
	}
	return nil
}

type configError string

func (err configError) Error() string { return "organization: " + string(err) }
