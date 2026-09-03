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
	// RequireTeamSnapshot makes TeamID=0 actionable only after SELF_INFO proves
	// that the character is not in a team. Runtime enables this login safeguard.
	RequireTeamSnapshot bool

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
	//
	// Mặc định 1. Server CHỈ đòi một tộc: Tong:CanCreateTong nhận danh sách tộc
	// có #anKinId >= 1, và Tong:CreateTong lấy anKinId[1] làm tộc của bang chủ
	// (Gameserver\script\tong\tonglogic.lua). Các tộc còn lại vào bang sau bằng
	// stepTongPostCreate, đúng đường mà tongInviteKins đã dựng sẵn.
	//
	// Vì sao hạ 3 -> 1: đo trên log 18/08/2026, PT lập bang chọn đủ 3 tộc trưởng
	// 19 lần và chết vì assemble_timeout_teardown 16 lần — KHÔNG một bang nào
	// được lập. Bang chủ gửi lời mời vào PT mỗi 2 giây suốt 2 phút mà tộc trưởng
	// được mời không bao giờ trả lời, vì chính lúc đó nó đang đổi GameServer để
	// đi lập tộc của mình (SOAK_SESSION_END reason=gs_exchange, 29 lần). Ba phiên
	// độc lập phải cùng rảnh trong 120 giây là điều kiện gần như không xảy ra.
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
	// EnvoyHoldRadius là bán kính GIỮ, rộng hơn EnvoyRadius, dùng cho các bước
	// SAU khi đội hình đã được xác nhận tới nơi (ensure_cash, create).
	//
	// Vì sao phải có hai bán kính: dùng chung một mốc 600 MPS cho cả "đã tới
	// chưa" lẫn "còn ở đó không" tạo ra một vòng lặp trễ. Xin cấp bạc là một
	// vòng qua cầu ops mất vài giây; chỉ cần nhân vật nhích ra ngoài vành 600
	// trong lúc đó là bước create huỷ và ném cả nghi thức về travel, rồi lại
	// tới, lại xin bạc, lại huỷ.
	//
	// Đo trên log phase12 (15:55-16:44): 72 lần party_at_envoy và 72 lần
	// cash_ready nhưng chỉ 24 lần create_sent, còn 48 lần party_left_envoy —
	// đúng 3 lần tiếp cận cho mỗi tộc lập được, khớp với mô tả "chạy tới NPC rồi
	// quay đầu bỏ chạy, vòng đi vòng lại".
	//
	// Vành giữ KHÔNG nới điều kiện nghiệp vụ: server không kiểm bản đồ lẫn
	// khoảng cách khi lập tộc/bang (RequireYangzhou là chính sách của bot), nên
	// đứng cách Đặc sứ 1.500 MPS vẫn lập được y như đứng cách 600.
	EnvoyHoldRadius float64
	// DriverTemplateID là NPC Xa Phu.
	DriverTemplateID uint16
	// RequireYangzhou bắt buộc đứng ở Dương Châu trước khi lập tộc/bang. Server
	// không kiểm map, đây là chính sách của bot.
	RequireYangzhou bool
	// DispersalMapIDs are safe cities/newbie villages used after organization
	// rituals so normal teams never converge in Yangzhou.
	DispersalMapIDs []int32
	// [FIX_TEAM_RELOCATE_LOOP 2026-09-03] ActivityMapIDs là các bản đồ CHIẾN
	// TRƯỜNG: đứng trong đó thì KHÔNG BAO GIỜ dời đội đi phân tán.
	//
	// Việc dời sinh ra để hạm đội không dồn cục ở Dương Châu sau nghi lễ
	// tộc/bang. Trong một chiến trường thì "dồn cục" là chuyện của server —
	// nó thả cả hai phe xuống cùng một map — và rời map giữa trận là bỏ trận.
	// Tệ hơn, cổng Hậu Doanh của Tống Kim đòi tổ đội khác rỗng
	// (battle_trap.lua:_BaseToOuter), nên dời đội ở đó là khoá chết cả PT
	// trong Hậu Doanh: 4.806 dòng TONG_KIM_REAR_CAMP_GATE_BLOCKED ngày
	// 03/09/2026.
	//
	// 1638 = Gia Dụ Quan (chiến trường Tống Kim).
	ActivityMapIDs []int32
	// This cap applies only to clan provisioning in Yangzhou, never combat.
	MaxConcurrentKinRituals int

	// Các mốc thời gian.
	PartyAssembleTimeout time.Duration
	TravelTimeout        time.Duration
	CashTimeout          time.Duration
	CreateTimeout        time.Duration
	// PartyTeardownTimeout chặn `wait_party_teardown` thành vô hạn.
	//
	// ritualPartyReleased chỉ trả true khi MỌI thành viên online của đội hình cũ
	// đã rời PT. Nếu một lệnh giải tán không bao giờ tới đích — cầu nối ops bão
	// hoà, bot thành viên kẹt WAITING_RECEIPT — thì FSM giữ nguyên mãi, và mọi
	// thành viên trong kin.party bị RoleTaskPending trả "kin_founding_ritual",
	// tức là bị chặn luôn khỏi training. Đo 13/08/2026: 12/24 tộc nằm đúng ở đây.
	PartyTeardownTimeout time.Duration
	// TeardownRequeueInterval là giãn cách giữa hai lần phát lại lệnh giải tán
	// trong lúc chờ. Phát lại mỗi nhịp sẽ giẫm lên lệnh đang bay.
	TeardownRequeueInterval time.Duration
	// LeaderAbsentTimeout là thời gian chờ trước khi kết luận trưởng tộc KHÔNG
	// nằm trong lô bot đang chạy.
	//
	// FSM tộc chỉ chạy khi chính trưởng tộc online (planForRole → kinForLeader),
	// nên một tộc có trưởng không được khởi chạy sẽ nằm im ở wait_self vĩnh viễn
	// mà không log gì. Đo 13/08/2026: catalog có 960 vai nhưng phiên chỉ chạy 300
	// account; 12/24 trưởng tộc nằm ngoài lô (đội 85–90 và 125–130) nên 12 tộc đó
	// không thể lập được — đây là lệch cấu hình, không phải lỗi FSM, và nó phải
	// kêu thành tiếng thay vì im lặng.
	LeaderAbsentTimeout time.Duration
	// RosterStallTimeout là hạn chờ BASEINFO của tộc trước khi chuyển sang mời
	// người mà không cần roster. Xem stepKinPostCreate.
	RosterStallTimeout time.Duration
	SyncTimeout        time.Duration
	InviteInterval     time.Duration
	InviteTTL          time.Duration
	PromoteInterval    time.Duration
	AssistantCooldown  time.Duration
	RefreshInterval    time.Duration
	ActionInterval     time.Duration
	// FriendshipInterval là giãn cách tối thiểu giữa hai lần MỘT nhân vật gửi
	// AddRelation_C2S, để một tộc đông người không dồn cả loạt lệnh vào một nhịp.
	FriendshipInterval time.Duration
	// Process-wide relation write governor. A zero rate disables only this cap.
	FriendshipPacketsPerSecond float64
	FriendshipPacketBurst      int
	// TeamRecreateDelay is the admin-requested quiet period after a full dismiss.
	TeamRecreateDelay time.Duration
}

// DefaultConfig trả về cấu hình mặc định, khớp hằng số của server đang chạy.
func DefaultConfig() Config {
	return Config{
		ReplaceOffice: false,

		KinPartySize:      1,
		TongPartySize:     1,
		KinCreateMinLevel: 50,
		KinInviteMinLevel: 10,
		ServerKinCap:      42,
		TongKinCap:        4,

		CashCreateKin:  500000,
		CashCreateTong: 3000000,

		YangzhouMapID:   26,
		EnvoyTemplateID: 2606,
		EnvoyX:          50368,
		EnvoyY:          107968,
		// 600 -> 800: vành đứng quanh NPC Đặc sứ được nới ra để tộc trưởng không
		// chồng hình lên nhau (traveler.envoySlot rải lục giác 120 MPS, rộng nhất
		// 480 MPS). Bán kính này chỉ là chốt "đã tập kết" của FSM; server KHÔNG
		// kiểm khoảng cách khi lập tộc/lập bang, nên nới nó không đổi kết quả gói.
		EnvoyRadius:             800,
		EnvoyHoldRadius:         1800,
		DriverTemplateID:        2597,
		RequireYangzhou:         true,
		DispersalMapIDs:         []int32{1, 2, 3, 4, 5, 6, 7, 8, 23, 24, 25, 27, 28, 29},
		ActivityMapIDs:          []int32{1638},
		MaxConcurrentKinRituals: 8,

		PartyAssembleTimeout:       120 * time.Second,
		TravelTimeout:              180 * time.Second,
		CashTimeout:                60 * time.Second,
		CreateTimeout:              45 * time.Second,
		PartyTeardownTimeout:       150 * time.Second,
		TeardownRequeueInterval:    30 * time.Second,
		LeaderAbsentTimeout:        10 * time.Minute,
		RosterStallTimeout:         45 * time.Second,
		SyncTimeout:                30 * time.Second,
		InviteInterval:             3 * time.Second,
		InviteTTL:                  5 * time.Minute,
		PromoteInterval:            time.Second,
		AssistantCooldown:          time.Hour,
		RefreshInterval:            10 * time.Second,
		ActionInterval:             2 * time.Second,
		FriendshipInterval:         3 * time.Second,
		FriendshipPacketsPerSecond: 12,
		FriendshipPacketBurst:      4,
		TeamRecreateDelay:          10 * time.Minute,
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
	if config.TongPartySize < 1 || config.TongPartySize > 6 {
		return configError("TongPartySize phải trong khoảng 1..6")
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
	if len(config.DispersalMapIDs) == 0 {
		return configError("DispersalMapIDs must not be empty")
	}
	for _, mapID := range config.DispersalMapIDs {
		if mapID <= 0 || mapID == config.YangzhouMapID {
			return configError("DispersalMapIDs must contain positive maps other than Yangzhou")
		}
	}
	if config.MaxConcurrentKinRituals < 1 {
		return configError("MaxConcurrentKinRituals must be at least 1")
	}
	if config.FriendshipInterval < 0 {
		return configError("FriendshipInterval phải >= 0")
	}
	if config.FriendshipPacketsPerSecond < 0 {
		return configError("FriendshipPacketsPerSecond phải >= 0")
	}
	if config.FriendshipPacketsPerSecond > 0 && config.FriendshipPacketBurst < 1 {
		return configError("FriendshipPacketBurst phải >= 1 khi bật governor")
	}
	return nil
}

type configError string

func (err configError) Error() string { return "organization: " + string(err) }
