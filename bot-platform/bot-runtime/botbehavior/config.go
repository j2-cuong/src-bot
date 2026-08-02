// Package botbehavior chứa toàn bộ hành vi trong game của bot: nhận tổ đội,
// bám theo đội trưởng, đi lại trong map, lên/xuống ngựa và dùng Càn Khôn Phù.
//
// Nguyên tắc chi phối cả package: GameServer là nút cổ chai của hệ thống, nên
// mọi quyết định ở đây đều nhắm giảm việc cho nó. Cụ thể là ba điều:
//
//  1. Chỉ đọc thụ động những gì server đã broadcast, không bao giờ hỏi thêm.
//  2. Khống chế số lần ĐỔI REGION mỗi phút khi đi lang thang, vì mỗi lần bot
//     bước sang region mới là server phải kích hoạt AI của region đó và 8
//     region kề.
//  3. Một chặng một lệnh, không gửi lặp theo chu kỳ.
package botbehavior

import "time"

// Config gom mọi tham số điều chỉnh hành vi. Tất cả đều sửa được ở một chỗ,
// không rải hằng số trong thân hàm, để siết tải về gần 0 mà không phải sửa code.
type Config struct {
	// EnableTeam bật tính năng tự động chấp nhận tổ đội.
	EnableTeam bool
	// TeamWhitelist giới hạn chỉ nhận lời mời từ những tên này. Rỗng nghĩa là
	// nhận của tất cả.
	TeamWhitelist []string
	// TeamReplyDelayMin/Max là khoảng trễ ngẫu nhiên trước khi trả lời lời mời.
	// Người thật không bấm đồng ý trong vài mili giây.
	TeamReplyDelayMin time.Duration
	TeamReplyDelayMax time.Duration

	// EnableMovement bật tính năng đi lại.
	EnableMovement bool
	// IdleMin/IdleMax là thời gian nghỉ ngẫu nhiên giữa hai hành trình khi đi
	// lang thang.
	IdleMin time.Duration
	IdleMax time.Duration
	// LegTimeout là thời gian tối đa chờ đi hết một chặng trước khi coi là kẹt.
	LegTimeout time.Duration
	// StuckSamples là số lần đọc vị trí liên tiếp không đổi thì coi như bị chặn.
	StuckSamples int
	// WanderRadius là bán kính MPS chọn đích khi đi lang thang.
	WanderRadius float64
	// MaxNewRegionsPerMinute giới hạn số region MỚI bot được bước vào mỗi phút
	// KHI ĐI LANG THANG. Bám theo đội trưởng không bị chặn bởi ngân sách này.
	MaxNewRegionsPerMinute int
	// ArriveRadius là bán kính MPS coi như đã tới nơi.
	ArriveRadius float64

	// EnableMount bật việc lên ngựa khi di chuyển.
	EnableMount bool
	// MountWait là thời gian chờ server xác nhận lên ngựa trước khi xuất phát.
	MountWait time.Duration

	// EnableFollowLeader bật chế độ bám theo đội trưởng khi đang trong đội.
	EnableFollowLeader bool
	// FollowDistance là khoảng cách MPS bot cố giữ phía sau đội trưởng.
	FollowDistance float64
	// FollowSpacing là độ lệch ngang tối đa giữa các thành viên, để nhiều bot
	// không chồng lên nhau thành một cột.
	FollowSpacing float64
	// FollowRecheck là chu kỳ xem xét lại tình hình đội trưởng. Xem xét không
	// tốn gói tin nào, chỉ khi quyết định thay đổi mới có lệnh gửi đi.
	FollowRecheck time.Duration
	// FollowRepath là khoảng cách MPS đội trưởng phải rời khỏi đích cũ thì bot
	// mới tính lại đường. Đặt thấp quá là spam lệnh, cao quá là bám lệt bệt.
	// Ngưỡng thật được nới rộng theo khoảng cách còn lại, đây là mức sàn.
	FollowRepath float64
	// FollowRepathInterval là khoảng cách tối thiểu giữa hai lần tính lại đường,
	// để đội trưởng chạy loanh quanh cũng không biến thành một tràng lệnh.
	FollowRepathInterval time.Duration
	// LeaderMemory là thời gian còn tin vào vị trí cuối cùng nhìn thấy của đội
	// trưởng sau khi họ ra khỏi tầm nhìn.
	LeaderMemory time.Duration

	// EnableTeleportItem cho phép dùng Càn Khôn Phù khi đội trưởng ở map khác.
	// Cùng map thì luôn lên ngựa chạy tới, không tiêu phù.
	EnableTeleportItem bool
	// TeleportCooldown là khoảng cách tối thiểu giữa hai lần dùng phù.
	TeleportCooldown time.Duration
	// TeleportDialogTimeout là thời gian chờ hộp thoại chọn đồng đội hiện ra
	// sau khi dùng phù.
	TeleportDialogTimeout time.Duration
	// TeleportTimeout là thời gian chờ đổi map sau khi đã chọn đồng đội.
	TeleportTimeout time.Duration

	// EnableItemGrant cho phép xin GameServer cấp Càn Khôn Phù khi túi hết.
	// Yêu cầu đi qua file trong bot-control, không qua giao thức game, nên
	// người chơi thật không kích hoạt được.
	EnableItemGrant bool
	// GrantCount là số phù xin mỗi lần.
	GrantCount int
	// GrantCooldown là khoảng cách tối thiểu giữa hai lần xin, để một lỗi ở
	// phía nào đó cũng không biến thành vòng lặp xin liên tục.
	GrantCooldown time.Duration
	// GrantWait là thời gian chờ vật phẩm xuất hiện trong túi trước khi cho
	// phép xin lại.
	GrantWait time.Duration
}

// DefaultConfig trả về cấu hình mặc định, cố tình dè dặt về tải.
func DefaultConfig() Config {
	return Config{
		EnableTeam:        true,
		TeamReplyDelayMin: 500 * time.Millisecond,
		TeamReplyDelayMax: 2 * time.Second,

		EnableMovement:         true,
		IdleMin:                15 * time.Second,
		IdleMax:                60 * time.Second,
		LegTimeout:             25 * time.Second,
		StuckSamples:           4,
		WanderRadius:           3000,
		MaxNewRegionsPerMinute: 2,
		ArriveRadius:           96,

		EnableMount: true,
		MountWait:   time.Second,

		EnableFollowLeader:   true,
		FollowDistance:       220,
		FollowSpacing:        140,
		FollowRecheck:        time.Second,
		FollowRepath:         260,
		FollowRepathInterval: 3 * time.Second,
		LeaderMemory:         45 * time.Second,

		EnableTeleportItem:    true,
		TeleportCooldown:      30 * time.Second,
		TeleportDialogTimeout: 15 * time.Second,
		TeleportTimeout:       30 * time.Second,

		EnableItemGrant: true,
		GrantCount:      5,
		GrantCooldown:   5 * time.Minute,
		GrantWait:       30 * time.Second,
	}
}
