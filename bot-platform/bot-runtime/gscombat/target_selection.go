package gscombat

import (
	"time"
)

const (
	DefaultTargetCandidateCap = 32
	MaximumTargetCandidateCap = 64
	NeutralMantleRank         = uint16(0x7fff)
	NeutralMatchupRank        = uint8(1)
)

type TargetReason uint8

const (
	TargetReasonUnknown TargetReason = iota
	TargetReasonLeaderLock
	TargetReasonLexicographic
	TargetReasonHeld
)

type ObservationMeta struct {
	Known      bool
	Revision   uint64
	Generation uint64
	ObservedAt time.Time
}

type Uint8Observation struct {
	Value uint8
	Meta  ObservationMeta
}

type Uint16Observation struct {
	Value uint16
	Meta  ObservationMeta
}

type BoolObservation struct {
	Value bool
	Meta  ObservationMeta
}

type PositionObservation struct {
	X    int32
	Y    int32
	Meta ObservationMeta
}

type VitalsObservation struct {
	LifePermille      uint16
	CurrentLife       uint32
	MaxLife           uint32
	AbsoluteLifeKnown bool
	Meta              ObservationMeta
}

type PlayerRelationObservation struct {
	PKMode uint8
	// [FIX_CLIENT_BATTLE_RELATION 2026-09-08] Trong trận chỉ lọc tộc/bang
	// khi NPC bật FLITERTONG, theo nhánh client knpcrelation.cpp:410.
	InBattle           bool
	FilterOrganization bool
	// Protected là m_bProtected của server. fnEnemy loại cặp ngay khi một trong
	// hai bên đang được bảo vệ (knpcrelation.cpp):
	//
	//	if ((npcThis.m_Kind == kind_player && (npcThis.m_FightMode == 0 || npcThis.m_bProtected))
	//	 || (npcTag.m_Kind  == kind_player && (npcTag.m_FightMode  == 0 || npcTag.m_bProtected)))
	//		return FALSE;
	//
	// CHỈ lấy vế m_bProtected, KHÔNG lấy vế m_FightMode. Hai vế này khác hẳn
	// nhau về rủi ro khi đọc từ phía bot: bảo vệ là một trạng thái server đặt và
	// tự hết, còn trạng thái chiến đấu thì Battle:SignUp gọi thẳng
	// pPlayer.SetFightState(0) khi thả người chơi xuống điểm báo danh Tống Kim.
	// Chốt theo m_FightMode ở đây là cả hai phe cùng ở trạng thái 0 lúc vào trận,
	// không ai là địch của ai, và không một đòn nào được đánh trong cả trận Tống
	// Kim. Vế trạng thái chiến đấu cứ để server tự từ chối gói chiêu.
	ProtectedKnown bool
	Protected      bool
	KinID          uint32
	TongID         uint32
	UnionID        uint32

	// Level và CurrentCamp phục vụ đúng một chốt: IsFreshPlayer.
	//
	// fnEnemy loại cặp ngay khi MỘT trong hai bên là "người mới"
	// (knpcrelation.cpp, nhánh người ↔ người):
	//
	//	if ((npcThis.IsFreshPlayer() || npcTag.IsFreshPlayer())) return FALSE;
	//
	// và định nghĩa là (knpc.cpp:1167):
	//
	//	m_Level < FRESHMAN_LIMIT (50)  HOẶC  m_Camp == camp_begin (0)
	//
	// Vế camp chính là "chưa gia nhập môn phái". Người vận hành nhắc đúng điểm
	// này: nhân vật mới lập KHÔNG ai PK được, phải vào môn phái đã.
	Level            uint8
	LevelKnown       bool
	CurrentCamp      uint8
	CurrentCampKnown bool

	Meta ObservationMeta
}

const (
	// freshmanLevelLimit là FRESHMAN_LIMIT của engine (knpcdef.h:36).
	freshmanLevelLimit = 50
	// campBegin là camp_begin (gamedatadef.h:497) — chưa gia nhập môn phái.
	campBegin = 0
)

// freshPlayer sao chép KNpc::IsFreshPlayer (knpc.cpp:1167).
//
// CHỈ kết luận khi đã BIẾT giá trị. Cấp 0 hay camp chưa quan sát được là "chưa
// biết", không phải "người mới" — coi thiếu dữ liệu là người mới sẽ làm rỗng cả
// tập mục tiêu ngay khi một ảnh chụp đến chậm.
func (observation PlayerRelationObservation) freshPlayer() bool {
	if observation.LevelKnown && observation.Level < freshmanLevelLimit {
		return true
	}
	return observation.CurrentCampKnown && observation.CurrentCamp == campBegin
}

// HostilityResolver must interpret current camps for the active game mode. Its
// known result keeps unknown camp/relation fail-closed.
type HostilityResolver func(leaderCurrentCamp, targetCurrentCamp uint8) (hostile bool, known bool)

type TargetCandidate struct {
	NpcID      uint32
	PlayerID   uint32
	Kind       uint8
	MapID      int32
	SubWorldID int32

	KindAllowed bool
	Denied      bool

	// ForceHostile bỏ qua BẢNG DOANH TRẠI cho đúng ứng viên này.
	//
	// Bảng doanh trại là bộ lọc phỏng đoán của phía bot: cùng camp thì coi như
	// không đánh được. Nó sai đúng ở trường hợp quan trọng nhất — một người chơi
	// cùng phe (hoặc một GM ở camp trung lập) bật chế độ PK rồi đánh vào bot.
	// Người đó VỪA đánh mình, nên server đã trả lời câu hỏi "có đánh được nhau
	// không" rồi; giữ bộ lọc phỏng đoán ở đây chỉ làm bot đứng yên chịu đòn.
	//
	// Chỉ bỏ qua bảng doanh trại. Mọi chốt còn lại vẫn nguyên: chết, được bảo
	// hộ, không ở trạng thái đánh được, ngoài tầm leash, và đặc biệt là
	// playerRelationAllowsTarget — chốt đó mới là thứ giữ cho bot không đánh
	// nhầm người cùng tộc, cùng bang hay cùng liên minh.
	ForceHostile bool

	Position           PositionObservation
	CurrentCamp        Uint8Observation
	Dead               BoolObservation
	Protected          BoolObservation
	Attackable         BoolObservation
	Vitals             VitalsObservation
	MantleRank         Uint16Observation
	MatchupRank        Uint8Observation
	PlayerRelation     PlayerRelationObservation
	ActivityPolicyRank uint8

	// TemplateID là id mẫu NPC trong thế giới (quái/boss), chỉ có nghĩa với
	// Kind == 0. Nó cho phép phía hoạt động xếp bậc theo LOẠI quái — ví dụ
	// Bạch Hổ Đường ưu tiên boss đài (2661/2682/2686) hơn quái lính để mở
	// cửa lên tầng — mà không cần thêm một quan sát mới nào.
	TemplateID uint16
}

type TargetFreshnessPolicy struct {
	PositionMaxAge       time.Duration
	LeaderPositionMaxAge time.Duration
	LifeMaxAge           time.Duration
	LockedPositionMaxAge time.Duration
	LockedLifeMaxAge     time.Duration
	CampMaxAge           time.Duration
	StatusMaxAge         time.Duration
	// IdentityMaxAge là hạn tươi mới của những thuộc tính CHỈ có trong gói đồng
	// bộ ĐẦY ĐỦ (s2c_syncnpc, opcode 78) — hiện tại là cờ byProtected.
	//
	// Vì sao phải tách khỏi StatusMaxAge: server KHÔNG gửi gói 78 theo chu kỳ.
	// KRegion::Activate chỉ gọi KNpc::NormalSync mỗi khung hình một con, mà
	// NormalSync gửi opcode 79/80 — hai gói này không mang byProtected. Gói 78
	// chỉ đi khi người chơi BƯỚC VÀO region (KRegion::SendSyncData tại
	// kplayer.cpp:4696) hoặc khi npc đổi thuộc tính. Nghĩa là LastFullSyncAt của
	// một con quái đứng yên KHÔNG BAO GIỜ được làm mới chừng nào bot còn đứng
	// yên tại chỗ.
	//
	// Đo hạn 5 giây của StatusMaxAge lên một mốc thời gian như vậy thì mọi ứng
	// viên đã ở trong tầm nhìn quá 5 giây đều bị gạch — và gạch ĐỒNG LOẠT, vì
	// tất cả chúng cùng chung một mốc là lúc bot vào region. Đo trên log
	// 26/08/2026 16:07-16:30: 14/14 dòng PK_IDLE_NO_TARGET có scan_examined > 0
	// đều mang reject_stale ĐÚNG BẰNG scan_examined (21/21, 22/22, 20/20...)
	// với world_entities lên tới 129. Đội trưởng ShaoKahn thi triển đúng 3 chiêu
	// trong 7,3 giây ngay sau khi tới bãi rồi đứng im 4 phút với
	// TRAINING_SPOT_HOLD remaining_npcs=13 — đúng cửa sổ 5 giây này.
	//
	// Bảo hộ là thuộc tính DANH TÍNH, không phải trạng thái chiến đấu: client
	// gốc giữ m_bProtected cho tới khi npc rời tầm nhìn chứ không hề cho nó hết
	// hạn. Bắn nhầm vào một con vừa được bảo hộ thì server trả NOTARGET và
	// phase6BanTarget loại nó 30 giây — sai lầm đó tự sửa được, còn đứng im thì
	// không.
	//
	// Vì vậy giá trị mặc định là 0 = KHÔNG HẾT HẠN, và đó là kết luận cuối cùng
	// chứ không phải một con số nới rộng thêm một lần nữa.
	//
	// Vì sao không phải "nới lên 5 phút là đủ": server KHÔNG im lặng về thuộc
	// tính này. KNpc::SetProtected (knpc.cpp:11930) phát s2c_protectedstate
	// (opcode 219) ra cả region NGAY mỗi lần cờ đổi, và KProtocolMgr::
	// s2cSyncProtectedState ghi thẳng vào npc tương ứng. Nghĩa là bot được báo
	// mọi lần đổi; tuổi của lần đọc gần nhất không còn là bằng chứng gì cả.
	//
	// Hạn 5 phút của bản trước tạo ra đúng một hạn chót đồng loạt: mọi con quái
	// trong region cùng nhận gói 78 lúc nhân vật BƯỚC VÀO region, nên chúng cùng
	// hết hạn trong một nhịp. Đo trên log 27/08/2026: đội trưởng ShaoKahn vào
	// map 108 lúc 16:13:34, đánh bình thường tới 16:18 (26 đòn trong phút đó),
	// rồi tụt còn 3 / 2 / 2 / 0 đòn ở các phút 16:19 -> 16:22 — mốc gãy rơi vào
	// 16:18:34, đúng 5 phút 00 giây sau khi vào region. Cùng lúc đó
	// PK_IDLE_NO_TARGET ghi scan_examined=20 scan_eligible=0 với
	// reject_stale_identity 10–17. Bãi vẫn đầy quái; chỉ có cái đồng hồ này hết
	// giờ.
	//
	// Đây cũng là lời giải của "đội TâyĐộc lên map là ShaoKahn ngừng đánh": hai
	// đội không hề dính nhau, chúng chỉ tình cờ chạm hạn 5 phút gần nhau.
	IdentityMaxAge       time.Duration
	MantleMaxAge         time.Duration
	MatchupMaxAge        time.Duration
	PlayerRelationMaxAge time.Duration
}

func DefaultTargetFreshnessPolicy() TargetFreshnessPolicy {
	return TargetFreshnessPolicy{
		// [FIX_CLIENT_NO_FRESHNESS_GATE 2026-09-03] MỌI ỨNG VIÊN DÙNG CHUNG MỘT
		// HẠN, VÀ HẠN ĐÓ LÀ HẠN DUY NHẤT ENGINE CÓ.
		//
		// Client KHÔNG có cổng độ tươi nào khi chọn mục tiêu. Đọc thẳng
		// AutoAi::PlayerFindAim (kautoai.cpp:863-1041): nó duyệt
		// SubWorld[..].m_Region[..].m_NpcList và đọc Npc[idx].m_MapX/m_MapY
		// THẲNG TỪ MẢNG NPC CỤC BỘ, xếp theo khoảng cách rồi lấy con gần nhất
		// đi thẳng tới được. Không một dòng nào hỏi "quan sát này cũ bao lâu".
		// Cổng hợp lệ duy nhất là AutoAi::PlayerCanAttack (kautoai.cpp:1045)
		// với đúng bốn phép kiểm: chưa do_death, chưa do_revive, m_dwID > 0;
		// InEyeshot; và quan hệ địch. Hết.
		//
		// Lý do engine làm được thế: một npc chỉ còn nằm trong thế giới của
		// client khi nó được nhắc tới trong vòng MAX_SYNC_TIMES = 120 khung
		// (kregion.h:23, cưỡng chế ở knpc.cpp:758). Quá hạn là npc bị XOÁ HẲN,
		// nên "còn trong danh sách" ĐÃ LÀ phép kiểm độ tươi. Không cần cái thứ
		// hai, và thêm cái thứ hai chặt hơn là tự bịt mắt mình.
		//
		// Hạn 2 giây trước đây chính là cái thứ hai đó, và nó gạch nhầm hàng
		// loạt: server đồng bộ toàn trạng theo vòng tròn, MỖI KHUNG HÌNH CHỈ
		// MỘT NPC (KRegion::Activate, kregion.cpp:526-533), nên trên bãi đông
		// quan sát luôn cũ 5-15 giây. Đo trên log 02/09/2026 map 108:
		// reject_stale_position chiếm 829/897 lần gạch (92,4%) và scan_eligible
		// tụt về 0 — không ứng viên nào được chọn. Đo tiếp trên log 03/09/2026:
		// độ trễ từ lúc vào tầm tới lúc ra chiêu trung bình 1.746-2.019 ms,
		// đúng hiện tượng vận hành báo là "thấy quái ngay bên cạnh mà phản ứng
		// quá chậm".
		//
		// Đặt riêng một hạn dài CHỈ cho mục tiêu đang giữ (bản trước) sửa sai
		// chỗ: nó giữ được con đang đánh dở nhưng vẫn gạch con đứng ngay cạnh,
		// nên bot bám một mục tiêu ngoài tầm trong khi bỏ qua mục tiêu trong
		// tầm — chậm đi chứ không nhanh lên.
		//
		// 120 khung / 18 FPS = 6,667 giây. ĐƠN VỊ LÀ KHUNG, không phải mili-
		// giây: ksubworld.h:225 khai báo m_dwCurrentTime kèm chú thích “当前帧”,
		// ksubworld.cpp:162-167 KSubWorld::Activate() tăng nó đúng một đơn vị
		// mỗi khung, ksubworld.cpp:1768 gán WorldSync.Frame = m_dwCurrentTime,
		// và ksubworldset.h:143 nhận tham số tên dwFrame. Cùng codebase quy đổi
		// ngược bằng chính hằng số đó: kfightpartner.h:28 TIME_BLACK_LAST =
		// GAME_FPS*15, databaseconnection.h:25 emPING_INTERVAL = 10*GAME_FPS,
		// GAME_FPS = 18 tại gamedatadef.h:28. Vì đếm theo khung nên mỗi khung bị
		// mất chỉ KÉO DÀI hạn đó, không rút ngắn — lệch về phía an toàn.
		//
		// Giữ mục tiêu KHÔNG còn dựa vào hạn tuổi nữa mà dựa vào đúng thứ client
		// dùng: HoldNpcID được xếp trước trong proximityLess, và buông ngay khi
		// một cổng GIÁ TRỊ hỏng (chết, ngoài tầm nhìn, sai quan hệ) hoặc khi sổ
		// đen bắt nó — xem phase6BanTarget.
		//
		// [FIX_STALE_GATE_SYNC_CYCLE 2026-09-04] BỎ HẾT CỔNG TUỔI QUAN SÁT
		// (0 = không hết hạn, observationFresh trả true khi maxAge <= 0) —
		// đúng hành vi client: PlayerCanAttack (kautoai.cpp:1045-1057) chỉ hỏi
		// còn sống / trong tầm nhìn / quan hệ địch, KHÔNG hỏi tuổi dữ liệu.
		//
		// Vì sao cổng tuổi là sai lạc có đo đạc: vị trí/máu/camp/đánh-được của
		// npc chỉ được làm mới theo vòng tròn 2×N khung hình của region
		// (kregion.cpp:517-535). Ở vùng luyện cấp đông (đo 03/09/2026: 41-49 bot
		// đồng thời một map, cộng quái) chu kỳ đó lên tới 10-13 giây
		// (sync_window p90 = 13 s) trong khi hạn bot là 5-6,67 s ⇒ ứng viên
		// nhấp nháy trong/ngoài hạng đủ điều kiện theo đúng chu kỳ đồng bộ.
		// Số đo: reject_stale 38-83% mẫu PK_IDLE_NO_TARGET,
		// reject_stale_position 829/897 (92,4%) map 108; in_range_latency_ms
		// lần bắn đầu vào mục tiêu mới p50=1,82 s, p90=6,90 s, bucket ≥8 s chiếm
		// 5.251/57.823 cast — đúng "npc đứng cạnh mà cả team nhìn 5-6 giây".
		//
		// Vì sao an toàn: dữ liệu KHÔNG cần tuổi để đúng. (1) Vị trí: mọi cú đi/
		// chạy/jump của npc đều broadcast TỨC THÌ (s2c_npcwalk/run —
		// knpc.cpp:3231-3277) và tracker cập nhật ngay; quái đứng yên thì vị trí
		// lần-known chính là vị trí hiện tại. (2) Chết: gói chết đi ngay
		// (ProtocolNpcDeath). (3) Ra khỏi tầm nhìn: server gửi xoá
		// (knpc.cpp:748-756). (4) Bắn nhầm con đã đổi trạng thái: server trả
		// NOTARGET và sổ đen 30 giây tự dọn — đúng blacklist của client.
		//
		// Toàn bộ cổng GIÁ TRỊ giữ nguyên: chết, bảo hộ, đánh được, quan hệ,
		// dây xích, tầm với. Bảy hạn dưới đây đồng loạt = 0, không còn phân biệt
		// giữ-mục-têu-vs-ứng-viên-mới theo tuổi.
		PositionMaxAge:       0,
		LeaderPositionMaxAge: 0,
		LifeMaxAge:           0,
		LockedPositionMaxAge: 0,
		LockedLifeMaxAge:     0,
		CampMaxAge:           0,
		StatusMaxAge:         0,
		IdentityMaxAge:       0,
		MantleMaxAge:         5 * time.Minute,
		MatchupMaxAge:        5 * time.Minute,
		PlayerRelationMaxAge: time.Hour,
	}
}

type TargetSelectionInput struct {
	Generation       uint64
	SnapshotRevision uint64
	BuiltAt          time.Time

	MapID              int32
	SubWorldID         int32
	LeaderNpcID        uint32
	MemberNpcIDs       []uint32
	SelfPosition       PositionObservation
	LeaderPosition     PositionObservation
	LeaderCurrentCamp  Uint8Observation
	SelfPlayerRelation PlayerRelationObservation

	AnchorX         int32
	AnchorY         int32
	HardLeashRadius uint32
	SafeCastMax     uint32
	ApproachBudget  uint32
	LeaderLockNpcID uint32

	// ExcludedNpcIDs loại tạm các thực thể khỏi danh sách ứng viên (spec 04
	// §2.1: mục tiêu server trả NOTARGET/TARGERERR bị cấm 30 giây).
	ExcludedNpcIDs []uint32
	// HoldNpcID là mục tiêu đang giữ. Khi có một mục tiêu hợp lệ tốt hơn theo
	// bộ so sánh, bộ chọn chỉ đổi sang nó nếu đã giữ quá SwitchGrace và nó
	// thắng mục tiêu hiện tại ở tiêu chí tỉ lệ máu với biên SwitchHPBand ‰
	// (gấp đôi LifeStep, spec 04 §6) — tránh nhảy qua nhảy lại giữa hai con
	// máu xấp xỉ nhau.
	HoldNpcID    uint32
	HoldSince    time.Time
	SwitchGrace  time.Duration
	SwitchHPBand uint16

	CandidateCap     int
	HPTieBand        uint16
	MantleTieBand    uint16
	LifeAbsTieBand   uint32
	ApproachTieBand  uint32
	Freshness        TargetFreshnessPolicy
	ResolveHostility HostilityResolver
	Candidates       []TargetCandidate
	Workspace        *TargetSelectionWorkspace
}

type TargetKey struct {
	LeaderLockRank     uint8
	ActivityPolicyRank uint8
	LifeClass          uint16
	MantleClass        uint16
	AbsoluteLifeClass  uint16
	AbsoluteLife       uint32
	ApproachClass      uint16
	MatchupRank        uint8
	NpcID              uint32
}

type TargetSelectionResult struct {
	Generation       uint64
	SnapshotRevision uint64
	BuiltAt          time.Time
	Candidate        TargetCandidate
	Key              TargetKey
	Reason           TargetReason
	Examined         int
	Eligible         int
	Ranked           int
	Capped           bool
	// Reject nói VÌ SAO không chọn được ai. Không có nó thì "SelectTarget trả về
	// không có mục tiêu" và "quanh đây trống trơn" là cùng một dòng log trống,
	// và bốn phiên liên tiếp đã không truy ra được thủ phạm vì đúng chỗ này.
	Reject TargetRejectTally
	// InputReject là lý do CẢ VÒNG CHỌN bị bỏ, trước khi xét ứng viên nào. Rỗng
	// nghĩa là đầu vào hợp lệ.
	InputReject string
}

// TargetRejectTally đếm ứng viên bị gạch theo từng cổng, theo đúng thứ tự các
// cổng chạy trong validTargetCandidate. Một ứng viên chỉ được tính MỘT lần, ở
// cổng đầu tiên gạch nó.
type TargetRejectTally struct {
	// Identity: id rỗng, chính đội trưởng/đồng đội, sai map, bị Denied, bị ban.
	Identity int
	// Stale: một quan sát bắt buộc đã quá hạn tươi mới, hoặc xác/được bảo hộ/
	// không đánh được. Đây là TỔNG của sáu ô dưới đây.
	//
	// Sáu ô con là bài học của chính vòng này: "reject_stale=21/21" nói rằng cả
	// 21 ứng viên bị gạch, nhưng KHÔNG nói bị gạch ở trường nào — mà sáu trường
	// đó cần sáu cách sửa khác hẳn nhau. Vòng trước phải suy luận từ mã nguồn
	// server mới ra được thủ phạm là byProtected; một dòng log nói thẳng thì
	// không cần suy luận.
	Stale int
	// StalePosition: toạ độ ứng viên quá hạn (gói 79/80 chưa tới lượt).
	StalePosition int
	// StaleCamp: doanh trại hiện tại quá hạn.
	StaleCamp int
	// StaleIdentity: thuộc tính chỉ có trong gói đồng bộ đầy đủ đã quá
	// IdentityMaxAge. Xem TargetFreshnessPolicy.IdentityMaxAge.
	StaleIdentity int
	// StaleVitals: máu/trạng thái sống chết quá hạn, hoặc chưa từng nhận được.
	StaleVitals int
	// DeadOrProtected: quan sát còn MỚI và nói rõ ứng viên đã chết hoặc đang
	// được bảo hộ. Đây là gạch ĐÚNG, không phải thiếu dữ liệu.
	DeadOrProtected int
	// Unattackable: quan sát còn mới và nói rõ không đánh được (người chơi
	// ngoài chế độ chiến đấu, npc chưa có máu).
	Unattackable int
	// Hostility: bảng doanh trại nói không phải địch, hoặc chưa biết.
	Hostility int
	// Relation: người chơi nhưng quan hệ PK không cho đánh (cùng bang/tộc/liên
	// minh, chế độ luyện tập...).
	Relation int
	// Leash: ngoài dây xích quanh đội trưởng VÀ ngoài tầm chiêu của chính mình.
	Leash int
	// Approach: xa hơn quãng nhân vật được phép tiến vào.
	Approach int

	// [FIX_REJECT_TALLY_SPLIT 2026-09-04] BA Ô CẮT NGANG: cùng một lần gạch
	// được ghi hai chiều — TRƯỜNG nào (sáu ô trên) và LÝ DO nào (ba ô dưới).
	//
	// Vì sao cần: observationFresh trả false vì bốn nguyên nhân khác hẳn nhau
	// nhưng tại cổng vị trí tất cả đổ chung vào StalePosition. Đo trên log
	// 03/09/2026: reject_stale_position = 9.372 — không ai biết bao nhiêu phần
	// trong đó là "quá tuổi" (sửa bằng hạn tuổi) và bao nhiêu là "sai thế hệ"
	// (sửa bằng cách bớt đăng nhập lại: 1.275 LOGIN_OK/29 phút, mỗi lượt là một
	// thế hệ mới). Hai con số đó đòi hai cách sửa hoàn toàn khác nhau, nên gộp
	// chúng lại là tự bịt mắt mình.
	//
	// StaleUnknown + StaleGeneration + StaleAge = tổng số lần gạch VÌ TUỔI/ĐỘ
	// TIN CẬY của quan sát. Nó KHÔNG bằng Stale: Stale còn gồm cả những lần
	// gạch vì GIÁ TRỊ (đã chết, được bảo hộ, MaxLife == 0, không đánh được).

	// StaleUnknown: chưa từng nhận quan sát này (Known=false, Revision=0,
	// ObservedAt rỗng), hoặc quan sát mang mốc thời gian SAU lúc dựng ảnh chụp.
	// Cách sửa: xin lại gói đồng bộ, không phải nới hạn tuổi.
	StaleUnknown int
	// StaleGeneration: quan sát thuộc thế hệ giao tranh khác — bot vừa đổi map
	// hoặc vừa đăng nhập lại nên tracker đã cuộn Generation. Cách sửa: bớt số
	// lần phiên bị dựng lại, không phải nới hạn tuổi.
	StaleGeneration int
	// StaleAge: quan sát hợp lệ nhưng đã quá maxAge. ĐÂY là ô duy nhất mà việc
	// chỉnh hạn tuổi có tác dụng. Sau [FIX_FRESHNESS_SINGLE_SOURCE 2026-09-04]
	// bảy hạn đều là 0 (không hết hạn) nên ô này phải về 0; còn khác 0 nghĩa là
	// có một chính sách khác đang được truyền vào từ nơi khác.
	StaleAge int
}

// [FIX_REJECT_TALLY_SPLIT 2026-09-04] staleReason phân loại VÌ SAO một quan sát
// không dùng được. Bốn nhánh của observationFresh nay có tên.
type staleReason uint8

const (
	staleReasonNone staleReason = iota
	staleReasonUnknown
	staleReasonGeneration
	staleReasonAge
)

// noteStale ghi chiều LÝ DO của một lần gạch. Gọi kèm ô TRƯỜNG tương ứng.
// staleReasonNone nghĩa là ứng viên bị gạch vì GIÁ TRỊ chứ không vì tuổi —
// không ô nào tăng, và đó là câu trả lời đúng.
func (t *TargetRejectTally) noteStale(reason staleReason) {
	switch reason {
	case staleReasonUnknown:
		t.StaleUnknown++
	case staleReasonGeneration:
		t.StaleGeneration++
	case staleReasonAge:
		t.StaleAge++
	}
}

type rankedTarget struct {
	candidate             TargetCandidate
	distanceSquared       uint64
	leaderDistanceSquared uint64
	approachCost          uint32
	mantleEffective       uint16
	absoluteEffective     uint32
	key                   TargetKey
}

// TargetSelectionWorkspace keeps all bounded scratch storage on the owning
// bot. One workspace must not be used concurrently by multiple selectors.
type TargetSelectionWorkspace struct {
	bounded         [MaximumTargetCandidateCap]rankedTarget
	mantleKnown     [MaximumTargetCandidateCap]uint64
	absoluteKnown   [MaximumTargetCandidateCap]uint64
	medianOrder     [MaximumTargetCandidateCap]uint64
	lifeValues      [MaximumTargetCandidateCap]tieValue
	mantleValues    [MaximumTargetCandidateCap]tieValue
	absoluteValues  [MaximumTargetCandidateCap]tieValue
	approachValues  [MaximumTargetCandidateCap]tieValue
	tieOrder        [MaximumTargetCandidateCap]tieValue
	lifeClasses     [MaximumTargetCandidateCap]uint16
	mantleClasses   [MaximumTargetCandidateCap]uint16
	absoluteClasses [MaximumTargetCandidateCap]uint16
	approachClasses [MaximumTargetCandidateCap]uint16
}

// SelectTarget filters into a bounded nearest set before median and ranking
// work. The caller remains responsible for supplying a spatially bounded query.
func SelectTarget(input TargetSelectionInput) (TargetSelectionResult, bool) {
	result := TargetSelectionResult{
		Generation: input.Generation, SnapshotRevision: input.SnapshotRevision,
		BuiltAt: input.BuiltAt, Examined: len(input.Candidates),
	}
	if reject := selectionInputReject(input); reject != "" {
		result.InputReject = reject
		return result, false
	}
	policy := normalizeFreshnessPolicy(input.Freshness)
	capLimit := normalizeCandidateCap(input.CandidateCap)
	lockedID := input.LeaderLockNpcID
	workspace := input.Workspace
	if workspace == nil {
		workspace = &TargetSelectionWorkspace{}
	}

	bounded := &targetMaxHeap{
		lockedNpcID: lockedID,
		heldNpcID:   input.HoldNpcID,
		targets:     workspace.bounded[:0:capLimit],
	}
	for _, candidate := range input.Candidates {
		distanceSquared, leaderDistanceSquared, valid := validTargetCandidate(input, policy, candidate,
			candidate.NpcID == lockedID, &result.Reject)
		if !valid {
			continue
		}
		result.Eligible++
		entry := rankedTarget{
			candidate: candidate, distanceSquared: distanceSquared,
			leaderDistanceSquared: leaderDistanceSquared,
		}
		if bounded.Len() < capLimit {
			bounded.Push(entry)
			continue
		}
		if proximityLess(entry, bounded.targets[0], lockedID, input.HoldNpcID) {
			bounded.targets[0] = entry
			bounded.FixRoot()
		}
	}
	if bounded.Len() == 0 {
		return result, false
	}
	result.Capped = result.Eligible > bounded.Len()
	result.Ranked = bounded.Len()

	ranked := bounded.targets
	prepareTargetKeys(ranked, input, workspace)
	sortRankedTargets(ranked)
	winner := ranked[0]
	result.Candidate = winner.candidate
	result.Key = winner.key
	result.Reason = TargetReasonLexicographic
	if winner.candidate.NpcID == lockedID {
		result.Reason = TargetReasonLeaderLock
	}
	if held, keep := applyTargetHoldPolicy(ranked, input, winner); keep {
		result.Candidate = held.candidate
		result.Key = held.key
		result.Reason = TargetReasonHeld
	}
	return result, true
}

// applyTargetHoldPolicy giữ mục tiêu hiện tại khi ứng viên tốt hơn chưa "tốt
// hơn hẳn" (spec 04 §6): phải thắng bậc tỉ lệ máu với biên gấp đôi LifeStep,
// và mục tiêu hiện tại phải đã được giữ ít nhất SwitchGrace. Hoà thì giữ.
func applyTargetHoldPolicy(ranked []rankedTarget, input TargetSelectionInput, winner rankedTarget) (rankedTarget, bool) {
	if input.HoldNpcID == 0 || winner.candidate.NpcID == input.HoldNpcID ||
		winner.candidate.NpcID == input.LeaderLockNpcID {
		return rankedTarget{}, false
	}
	holdIndex := -1
	for index := range ranked {
		if ranked[index].candidate.NpcID == input.HoldNpcID {
			holdIndex = index
			break
		}
	}
	if holdIndex < 0 {
		return rankedTarget{}, false
	}
	if input.HoldSince.IsZero() || input.SwitchGrace <= 0 ||
		input.BuiltAt.Before(input.HoldSince.Add(input.SwitchGrace)) {
		return ranked[holdIndex], true
	}
	band := input.SwitchHPBand
	if band == 0 {
		return ranked[holdIndex], true
	}
	holdPermille := ranked[holdIndex].candidate.Vitals.LifePermille
	if winner.candidate.Vitals.LifePermille >= holdPermille {
		return ranked[holdIndex], true
	}
	if holdPermille-winner.candidate.Vitals.LifePermille < band {
		return ranked[holdIndex], true
	}
	return rankedTarget{}, false
}

// CompareTargetKeys returns a total deterministic ordering. Tie classes are
// frozen before this comparator runs, so it never reads clocks or mutable state.
func CompareTargetKeys(left, right TargetKey) int {
	switch {
	case left.LeaderLockRank != right.LeaderLockRank:
		return compareUnsigned(uint64(left.LeaderLockRank), uint64(right.LeaderLockRank))
	case left.ActivityPolicyRank != right.ActivityPolicyRank:
		return compareUnsigned(uint64(left.ActivityPolicyRank), uint64(right.ActivityPolicyRank))
	case left.LifeClass != right.LifeClass:
		return compareUnsigned(uint64(left.LifeClass), uint64(right.LifeClass))
	case left.MantleClass != right.MantleClass:
		return compareUnsigned(uint64(left.MantleClass), uint64(right.MantleClass))
	case left.AbsoluteLifeClass != right.AbsoluteLifeClass:
		return compareUnsigned(uint64(left.AbsoluteLifeClass), uint64(right.AbsoluteLifeClass))
	case left.ApproachClass != right.ApproachClass:
		return compareUnsigned(uint64(left.ApproachClass), uint64(right.ApproachClass))
	case left.MatchupRank != right.MatchupRank:
		return compareUnsigned(uint64(left.MatchupRank), uint64(right.MatchupRank))
	default:
		return compareUnsigned(uint64(left.NpcID), uint64(right.NpcID))
	}
}

// selectionInputReject trả về TÊN của điều kiện đầu vào bị hỏng, rỗng nếu hợp
// lệ. Trả tên chứ không trả bool: khi cả vòng chọn bị bỏ thì đây là thông tin
// duy nhất giải thích được vì sao nhân vật đứng nhìn địch.
func selectionInputReject(input TargetSelectionInput) string {
	policy := normalizeFreshnessPolicy(input.Freshness)
	switch {
	case input.Generation == 0:
		return "generation_zero"
	case input.SnapshotRevision == 0:
		return "snapshot_revision_zero"
	case input.BuiltAt.IsZero():
		return "built_at_zero"
	case input.HardLeashRadius == 0:
		return "leash_radius_zero"
	case input.ResolveHostility == nil:
		return "hostility_resolver_missing"
	case !observationFresh(input.SelfPosition.Meta, input.Generation, input.BuiltAt, policy.PositionMaxAge):
		return "self_position_stale"
	case !observationFresh(input.LeaderPosition.Meta, input.Generation, input.BuiltAt, policy.LeaderPositionMaxAge):
		return "leader_position_stale"
	case !observationFresh(input.LeaderCurrentCamp.Meta, input.Generation, input.BuiltAt, policy.CampMaxAge):
		return "leader_camp_stale"
	}
	return ""
}

func validTargetCandidate(input TargetSelectionInput, policy TargetFreshnessPolicy,
	candidate TargetCandidate, locked bool, tally *TargetRejectTally) (uint64, uint64, bool) {

	if candidate.NpcID == 0 || candidate.NpcID == input.LeaderNpcID || memberNpcID(input.MemberNpcIDs, candidate.NpcID) ||
		candidate.Denied || !candidate.KindAllowed ||
		candidate.MapID != input.MapID || candidate.SubWorldID != input.SubWorldID ||
		excludedNpcID(input.ExcludedNpcIDs, candidate.NpcID) {
		tally.Identity++
		return 0, 0, false
	}
	// [FIX_TARGET_HOLD 2026-09-03] MỤC TIÊU ĐANG ĐÁNH DỞ CŨNG LÀ MỤC TIÊU ĐÃ
	// CAM KẾT, ngang hàng với khoá của đội trưởng.
	//
	// Client làm gì (kautoai.cpp:370-425, AutoAi::RunAutoAttack): còn mục tiêu
	// thì chỉ hỏi PlayerCanAttack — sống, chưa hồi sinh, trong tầm nhìn, quan hệ
	// địch (kautoai.cpp:1045). KHÔNG có một cổng tuổi quan sát nào. Nó chỉ buông
	// mục tiêu khi TargetCircle::IsDoIt trả false, mà điều kiện đó là đánh
	// AI_TIMES_ADDBLACK = 15 nhịp AI liên tiếp không tụt máu (kautoai.cpp:40).
	//
	// Bot thì ngược lại: mục tiêu đang đánh dở phải qua PositionMaxAge 2 giây
	// mỗi nhịp. Mà một con quái ĐỨNG YÊN đánh nhau tại chỗ không sinh gói sự
	// kiện nào, còn gói toàn trạng thì đi theo vòng tròn 2×N khung hình cho
	// region có N npc (KRegion::Activate, kregion.cpp:526-533). Nên đúng con
	// đang bị đánh là con hay quá hạn nhất, bị gạch khỏi danh sách, và
	// applyTargetHoldPolicy không tìm thấy nó trong ranked nên buông luôn.
	// Nhịp sau bot nhắm con khác — con nào vừa có gói mới.
	//
	// Đo trên log 03/09/2026, một nhân vật Thiên Vương (7ceb3ca9d735), 20:25:22
	// → 20:26:02: 15 lần ra chiêu vào 9 mục tiêu khác nhau (6377, 6378, 6380,
	// 6381, 6368, 6374, 6353, 6375, 6389), không con nào chết. Đó chính là mục
	// 7 của vận hành: "dùng mỗi Đoạn Hồn Thích lao vào NPC rồi không làm gì
	// nữa" — Đoạn Hồn Thích là chiêu lao tới (tầm 550), nên mỗi lần đổi mục
	// tiêu là một cú lao sang con mới.
	//
	// Chỉ nới TUỔI của quan sát cho đúng một ứng viên. Mọi cổng GIÁ TRỊ giữ
	// nguyên: chết, được bảo hộ, không đánh được, sai quan hệ, ngoài dây xích.
	// Con quái chết mà bot chưa nhận gói thì server trả NOTARGET và sổ ban 30
	// giây dọn nó — đúng cơ chế blacklist 3 giây của client.
	if input.HoldNpcID != 0 && candidate.NpcID == input.HoldNpcID {
		locked = true
	}
	positionMaxAge := policy.PositionMaxAge
	lifeMaxAge := policy.LifeMaxAge
	if locked {
		positionMaxAge = policy.LockedPositionMaxAge
		lifeMaxAge = policy.LockedLifeMaxAge
	}
	// Sáu cổng tươi mới, mỗi cổng ghi vào ô riêng của nó. Thứ tự giữ nguyên như
	// cũ nên một ứng viên vẫn chỉ bị tính đúng một lần, ở cổng đầu tiên gạch nó.
	//
	// Bảo hộ dùng IdentityMaxAge chứ không dùng StatusMaxAge: nó là thuộc tính
	// chỉ có trong gói đồng bộ đầy đủ, mà gói đó không đi theo chu kỳ. Xem ghi
	// chú dài ở TargetFreshnessPolicy.IdentityMaxAge.
	//
	// KẺ VỪA ĐÁNH MÌNH KHÔNG PHẢI QUA CỔNG TUỔI CỦA QUAN SÁT.
	//
	// ForceHostile chỉ được đặt cho đúng một npc id: kẻ vừa nhắm chiêu vào bot
	// hoặc vào đồng đội (phase6_targeting.go, khối defenseTarget/
	// retaliationTarget). Với đúng ứng viên đó, bot có bằng chứng TRỰC TIẾP và
	// mới hơn mọi gói đồng bộ vùng — gói chiêu thức 93/133 vừa bay tới mình — và
	// bằng chứng ấy đã bị chặn thời hạn riêng bởi selfDefenseRetaliationWindow.
	//
	// VÌ SAO PHẢI NỚI: server đồng bộ npc theo vòng tròn, mỗi khung hình một
	// con, nên trên bản đồ đông thì vị trí quan sát được luôn cũ 5–15 giây,
	// trong khi PositionMaxAge là 2 giây và LockedPositionMaxAge là 5 giây. Hệ
	// quả đo được trên log 02/09/2026, map 108: reject_stale_position = 829
	// trong tổng số 897 lần gạch (92,4%), mọi cổng khác gần như bằng 0 —
	// scan_eligible tụt về 0 nên KHÔNG ứng viên nào được chọn, kể cả người chơi
	// đang giết bot. Hai nhân vật PT004 đổi chế độ PK xong rồi đứng chịu đòn tới
	// chết mà không bắn một chiêu: CưuMaTrí chết sau 8,2 giây, MộDungPhục sau 54
	// giây, cả hai đều 0 dòng COMBAT_CAST_SENT trong quãng đó.
	//
	// Chỉ nới TUỔI của quan sát. Mọi cổng GIÁ TRỊ giữ nguyên: còn máu, máu hợp
	// lệ, chưa chết, không được bảo hộ, đánh được. Vị trí cũ vẫn là ước lượng
	// tốt nhất đang có, và Mover sẽ vẽ lại tuyến khi gói mới về.
	ageGated := !candidate.ForceHostile
	// [FIX_REJECT_TALLY_SPLIT 2026-09-04] reason gom lý do trượt của cổng vừa
	// gạch ứng viên. Vẫn giữ nguyên thứ tự sáu cổng nên một ứng viên chỉ được
	// tính đúng một lần, ở cổng đầu tiên gạch nó.
	reason := staleReasonNone
	switch {
	case ageGated && !observationFreshInto(candidate.Position.Meta, input.Generation, input.BuiltAt, positionMaxAge, &reason):
		tally.Stale++
		tally.StalePosition++
		tally.noteStale(reason)
		return 0, 0, false
	case ageGated && !observationFreshInto(candidate.CurrentCamp.Meta, input.Generation, input.BuiltAt, policy.CampMaxAge, &reason):
		tally.Stale++
		tally.StaleCamp++
		tally.noteStale(reason)
		return 0, 0, false
	case ageGated && !observationFreshInto(candidate.Vitals.Meta, input.Generation, input.BuiltAt, lifeMaxAge, &reason),
		ageGated && !observationFreshInto(candidate.Dead.Meta, input.Generation, input.BuiltAt, policy.StatusMaxAge, &reason),
		candidate.Vitals.MaxLife == 0, candidate.Vitals.LifePermille > 1000:
		tally.Stale++
		tally.StaleVitals++
		// MaxLife == 0 và LifePermille > 1000 là cổng GIÁ TRỊ: reason còn
		// staleReasonNone và noteStale không tăng ô nào — đúng như vậy.
		tally.noteStale(reason)
		return 0, 0, false
	case ageGated && !observationFreshInto(candidate.Protected.Meta, input.Generation, input.BuiltAt, policy.IdentityMaxAge, &reason):
		tally.Stale++
		tally.StaleIdentity++
		tally.noteStale(reason)
		return 0, 0, false
	case candidate.Dead.Value, candidate.Protected.Value:
		tally.Stale++
		tally.DeadOrProtected++
		return 0, 0, false
	case ageGated && !observationFreshInto(candidate.Attackable.Meta, input.Generation, input.BuiltAt, policy.StatusMaxAge, &reason),
		!candidate.Attackable.Value:
		tally.Stale++
		tally.Unattackable++
		tally.noteStale(reason)
		return 0, 0, false
	}
	// [FIX_PVP_CAMP_TABLE 2026-09-08] BẢNG CAMP LÀ LUẬT CỦA QUÁI, KHÔNG PHẢI
	// CỦA NGƯỜI.
	//
	// knpcrelation.cpp chia fnEnemy thành ba nhánh. Chỉ hai nhánh có quái mới
	// dùng ms_RelationTable[kind][kind][camp][camp]. Nhánh NGƯỜI ↔ NGƯỜI
	// (:378-500) không hỏi bảng đó một lần nào: nó đi thẳng vào chuỗi PK flag,
	// và camp chỉ được hỏi qua fnCamp (:85-92, so m_CurrentCamp bằng nhau) khi
	// CẢ HAI bên đang ở emKPK_STATE_CAMP.
	//
	// Áp bảng camp cho người là cấm PK ngay khi hai bên cùng giá trị camp — mà
	// trong Tống Kim đó là mặc định. Đo trên log 2026-09-07, AChâu lúc
	// 21:39:50.661 sau khi vừa giết KhangMẫn:
	//
	//	enemy_seen=106 allies_seen=129 scan_examined=64 scan_eligible=0
	//	reject_hostility=31 reject_relation=23 enemy_pk=0 enemy_fight=1
	//
	// Thấy 106 người, xét 64, lọt 0 — 31 người bị gạch ở đúng cổng camp này.
	// Đó là 159,5 giây đứng im mà vận hành nhìn thấy trong game.
	if !candidate.ForceHostile && candidate.Kind != 1 {
		hostile, known := input.ResolveHostility(input.LeaderCurrentCamp.Value, candidate.CurrentCamp.Value)
		if !known || !hostile {
			tally.Hostility++
			return 0, 0, false
		}
	}
	if candidate.Kind == 1 {
		if !playerRelationAllowsTarget(input.SelfPlayerRelation, candidate.PlayerRelation,
			input.Generation, input.BuiltAt, policy.PlayerRelationMaxAge) {
			// ForceHostile là kẻ ĐANG RA TAY đánh mình. Server đã xác thực đòn đó
			// qua fnEnemy trước khi cho bắn — tức kẻ tấn công chắc chắn không ở
			// chế độ Hoà Bình, nên việc chờ độ tươi của PKMode qua gói 74
			// round-robin (2-10 giây) chỉ là quãng đứng chịu đòn. Vẫn phải qua
			// rào cản tổ chức tĩnh bên dưới: cùng tộc/bang/liên minh thì engine
			// cấm hẳn quan hệ địch, phản đòn vào họ chỉ tạo ra gói bị vứt.
			if !candidate.ForceHostile ||
				!playerOrganizationAllowsTarget(input.SelfPlayerRelation, candidate.PlayerRelation) {
				tally.Relation++
				return 0, 0, false
			}
		}
	}
	leashDistanceSquared := squaredDistance(input.AnchorX, input.AnchorY, candidate.Position.X, candidate.Position.Y)
	hardLeashSquared := saturatingSquare(uint64(input.HardLeashRadius))
	selfDistanceSquared := squaredDistance(
		input.SelfPosition.X, input.SelfPosition.Y, candidate.Position.X, candidate.Position.Y,
	)
	// Dây xích quanh đội trưởng cấm ĐI, không cấm ĐÁNH.
	//
	// Mục đích của nó là giữ đội hình: không ai được bỏ đội chạy đi đuổi một con
	// quái ở đầu kia bãi. Nhưng thứ đã nằm SẴN trong tầm chiêu thì không phải đuổi
	// gì cả — gạch nó đi chỉ có nghĩa là đứng nhìn một mục tiêu đang ở trong tầm
	// với, và đó đúng là điều người vận hành mô tả ở mục 7 và mục 8.
	//
	// Cùng một luật đã áp cho cổng tập hợp đội hình (xem
	// phase6CastContextBlockReason): ĐỨNG TẠI VỊ TRÍ, CÓ ĐỊCH TRONG TẦM THÌ ĐÁNH.
	withinOwnReach := input.SafeCastMax > 0 &&
		selfDistanceSquared <= saturatingSquare(uint64(input.SafeCastMax))
	if leashDistanceSquared > hardLeashSquared && !withinOwnReach {
		tally.Leash++
		return 0, 0, false
	}
	if input.ApproachBudget > 0 && input.SafeCastMax > 0 {
		maxApproach := uint64(input.SafeCastMax) + uint64(input.ApproachBudget)
		if selfDistanceSquared > saturatingSquare(maxApproach) {
			tally.Approach++
			return 0, 0, false
		}
	}
	return selfDistanceSquared, leashDistanceSquared, true
}

func playerRelationAllowsTarget(self, target PlayerRelationObservation, generation uint64,
	builtAt time.Time, maxAge time.Duration) bool {
	if !observationFresh(self.Meta, generation, builtAt, maxAge) ||
		!observationFresh(target.Meta, generation, builtAt, maxAge) {
		return false
	}
	// [FIX_PK_CLIENT_RELATION 2026-09-09] Client cho Đồ Sát đánh Luyện Công
	// (knpcrelation.cpp:514); chỉ CAMP/TONG/UNION loại mục tiêu PRACTISE.
	// Các rào bảo vệ, tân thủ và tổ chức bên dưới vẫn giữ nguyên.
	if self.PKMode == 0 || (target.PKMode == 0 && self.PKMode != 3) {
		return false
	}
	if self.PKMode > 4 {
		return false
	}
	// CỔNG TRẠNG THÁI CHIẾN ĐẤU — vế mà bản trước thiếu hẳn.
	//
	// fnEnemy đòi CẢ HAI bên đang ở trạng thái chiến đấu và không được bảo vệ.
	// Thiếu vế này, tập mục tiêu người chơi của bot rộng hơn tập mà server cho
	// phép đánh: bot thấy "địch" ở một người chỉ đang đứng đó, rồi tự chuyển chế
	// độ PK để đánh người ấy. Đúng hiện tượng vận hành báo — "các nhân vật đánh
	// nhau um củ tỏi trên Hoàng Lăng Đoàn Thị, tự động bật PK mặc dù đối phương
	// vẫn chưa tấn công mình".
	//
	// Người đang được BẢO VỆ thì server từ chối mọi quan hệ địch với họ, nên
	// chọn họ làm mục tiêu chỉ tạo ra một gói chiêu bị vứt. Chỉ kết luận khi đã
	// biết chắc: chưa biết thì không được coi là đang được bảo vệ, vì như thế
	// một ảnh chụp thiếu trường sẽ làm rỗng cả tập mục tiêu.
	if target.ProtectedKnown && target.Protected {
		return false
	}
	// NGƯỜI MỚI KHÔNG PK ĐƯỢC, cả hai chiều.
	//
	// Nhân vật chưa gia nhập môn phái (camp 0) hoặc dưới cấp 50 thì fnEnemy trả
	// FALSE, nên nhắm vào họ chỉ tạo ra một gói chiêu bị vứt — và nếu CHÍNH bot
	// còn mới thì nó không đánh được ai cả, kể cả đánh trả.
	if self.freshPlayer() || target.freshPlayer() {
		return false
	}
	if playerOrganizationFriendly(self, target) {
		return false
	}
	return playerPKFlagAllowsTarget(self, target)
}

// playerPKFlagAllowsTarget sao chép CHUỖI CỜ PK của engine, knpcrelation.cpp
// :465-500 — đoạn quyết định cuối cùng của nhánh người ↔ người:
//
//	PRACTISE      -> FALSE (đã chặn ở trên, giữ lại cho đủ bảng)
//	CAMP  + tag CAMP     -> địch KHI VÀ CHỈ KHI m_CurrentCamp khác nhau (fnCamp)
//	CAMP  + tag khác     -> địch
//	TONG / UNION         -> địch (tag PRACTISE đã bị chặn ở trên)
//	BUTCHER              -> địch với mọi ai
//
// Vế camp chỉ xuất hiện ở ĐÚNG một ô của bảng này. Chưa biết camp của một
// trong hai bên thì KHÔNG kết luận là bạn: coi thiếu dữ liệu là cùng doanh
// trại chính là cách tập mục tiêu người bị làm rỗng trong Tống Kim.
func playerPKFlagAllowsTarget(self, target PlayerRelationObservation) bool {
	const (
		pkPractise = 0
		pkCamp     = 1
		pkTong     = 2
		pkButcher  = 3
		pkUnion    = 4
	)
	switch self.PKMode {
	case pkPractise:
		return false
	case pkCamp:
		if target.PKMode != pkCamp {
			return true
		}
		if !self.CurrentCampKnown || !target.CurrentCampKnown {
			return true
		}
		return self.CurrentCamp != target.CurrentCamp
	case pkTong, pkUnion, pkButcher:
		return true
	default:
		return false
	}
}

// playerOrganizationAllowsTarget là rào cản tổ chức TĨNH cho mục tiêu
// ForceHostile: cùng tộc/bang/liên minh thì engine cấm hẳn quan hệ địch
// (knpcrelation.cpp:576-594 áp trước bảng PK mode), nên phản đòn vào họ chỉ
// tạo ra một gói chiêu bị vứt. Chỉ chặn khi CẢ HAI vế đều khai báo cùng một tổ
// chức — id bằng 0 nghĩa là "chưa biết", không phải "không thuộc tổ chức nào".
//
// IsFreshPlayer (knpc.cpp:1167) là rào cản HAI CHIỀU: chính bot còn mới (dưới
// cấp 50 hoặc chưa vào môn phái) thì server vứt mọi đòn PvP của nó, nên bỏ
// qua vế self ở đây là đốt gói chiêu đúng lúc đang bị đánh.
func playerOrganizationAllowsTarget(self, target PlayerRelationObservation) bool {
	if self.freshPlayer() || target.freshPlayer() {
		return false
	}
	if playerOrganizationFriendly(self, target) {
		return false
	}
	if target.ProtectedKnown && target.Protected {
		return false
	}
	return true
}

func playerOrganizationFriendly(self, target PlayerRelationObservation) bool {
	if self.InBattle && !self.FilterOrganization {
		return false
	}
	return self.KinID != 0 && self.KinID == target.KinID ||
		self.TongID != 0 && self.TongID == target.TongID ||
		self.UnionID != 0 && self.UnionID == target.UnionID
}

func prepareTargetKeys(targets []rankedTarget, input TargetSelectionInput, workspace *TargetSelectionWorkspace) {
	mantleKnown := workspace.mantleKnown[:0]
	absoluteKnown := workspace.absoluteKnown[:0]
	policy := normalizeFreshnessPolicy(input.Freshness)
	for index := range targets {
		candidate := &targets[index].candidate
		if observationFresh(candidate.MantleRank.Meta, input.Generation, input.BuiltAt, policy.MantleMaxAge) {
			mantleKnown = append(mantleKnown, uint64(candidate.MantleRank.Value))
		}
		if candidate.Vitals.AbsoluteLifeKnown && observationFresh(candidate.Vitals.Meta, input.Generation, input.BuiltAt, policy.LifeMaxAge) {
			absoluteKnown = append(absoluteKnown, uint64(candidate.Vitals.CurrentLife))
		}
	}
	mantleMedian, hasMantle := integerMedian(mantleKnown, workspace.medianOrder[:0])
	if !hasMantle {
		mantleMedian = uint64(NeutralMantleRank)
	}
	absoluteMedian, hasAbsolute := integerMedian(absoluteKnown, workspace.medianOrder[:0])
	if !hasAbsolute {
		absoluteMedian = 0
	}

	lifeValues := workspace.lifeValues[:len(targets)]
	mantleValues := workspace.mantleValues[:len(targets)]
	absoluteValues := workspace.absoluteValues[:len(targets)]
	approachValues := workspace.approachValues[:len(targets)]
	for index := range targets {
		target := &targets[index]
		candidate := target.candidate
		target.mantleEffective = uint16(mantleMedian)
		if observationFresh(candidate.MantleRank.Meta, input.Generation, input.BuiltAt, policy.MantleMaxAge) {
			target.mantleEffective = candidate.MantleRank.Value
		}
		target.absoluteEffective = uint32(absoluteMedian)
		if candidate.Vitals.AbsoluteLifeKnown && observationFresh(candidate.Vitals.Meta, input.Generation, input.BuiltAt, policy.LifeMaxAge) {
			target.absoluteEffective = candidate.Vitals.CurrentLife
		}
		distance := integerSquareRoot(target.distanceSquared)
		if distance > uint64(input.SafeCastMax) {
			difference := distance - uint64(input.SafeCastMax)
			if difference > uint64(^uint32(0)) {
				target.approachCost = ^uint32(0)
			} else {
				target.approachCost = uint32(difference)
			}
		}
		lifeValues[index] = tieValue{value: uint64(candidate.Vitals.LifePermille), npcID: candidate.NpcID, index: index}
		mantleValues[index] = tieValue{value: uint64(target.mantleEffective), npcID: candidate.NpcID, index: index}
		absoluteValues[index] = tieValue{value: uint64(target.absoluteEffective), npcID: candidate.NpcID, index: index}
		approachValues[index] = tieValue{value: uint64(target.approachCost), npcID: candidate.NpcID, index: index}
	}
	lifeClasses := assignAnchoredTieClasses(lifeValues, uint64(input.HPTieBand),
		workspace.tieOrder[:0], workspace.lifeClasses[:len(targets)])
	mantleClasses := assignAnchoredTieClasses(mantleValues, uint64(input.MantleTieBand),
		workspace.tieOrder[:0], workspace.mantleClasses[:len(targets)])
	absoluteClasses := assignAnchoredTieClasses(absoluteValues, uint64(input.LifeAbsTieBand),
		workspace.tieOrder[:0], workspace.absoluteClasses[:len(targets)])
	approachClasses := assignAnchoredTieClasses(approachValues, uint64(input.ApproachTieBand),
		workspace.tieOrder[:0], workspace.approachClasses[:len(targets)])
	for index := range targets {
		candidate := targets[index].candidate
		matchup := NeutralMatchupRank
		if observationFresh(candidate.MatchupRank.Meta, input.Generation, input.BuiltAt, policy.MatchupMaxAge) {
			matchup = candidate.MatchupRank.Value
		}
		lockRank := uint8(1)
		if candidate.NpcID == input.LeaderLockNpcID {
			lockRank = 0
		}
		targets[index].key = TargetKey{
			LeaderLockRank: lockRank, ActivityPolicyRank: candidate.ActivityPolicyRank,
			LifeClass: lifeClasses[index], MantleClass: mantleClasses[index],
			AbsoluteLifeClass: absoluteClasses[index], AbsoluteLife: targets[index].absoluteEffective,
			ApproachClass: approachClasses[index],
			MatchupRank:   matchup, NpcID: candidate.NpcID,
		}
	}
}

type tieValue struct {
	value uint64
	npcID uint32
	index int
}

// Anchored classes preserve transitivity without origin-based buckets. Each
// class is anchored at its lowest frozen value; a new class starts only after
// that anchor's band is exceeded.
func assignAnchoredTieClasses(values []tieValue, band uint64, ordered []tieValue, classes []uint16) []uint16 {
	ordered = append(ordered[:0], values...)
	sortTieValues(ordered)
	classes = classes[:len(values)]
	clear(classes)
	if len(ordered) == 0 {
		return classes
	}
	anchor := ordered[0].value
	class := uint16(0)
	for _, value := range ordered {
		if value.value > anchor && value.value-anchor > band {
			if class != ^uint16(0) {
				class++
			}
			anchor = value.value
		}
		classes[value.index] = class
	}
	return classes
}

type targetMaxHeap struct {
	lockedNpcID uint32
	heldNpcID   uint32
	targets     []rankedTarget
}

func (targets targetMaxHeap) Len() int { return len(targets.targets) }

func (targets *targetMaxHeap) Push(value rankedTarget) {
	targets.targets = append(targets.targets, value)
	for child := len(targets.targets) - 1; child > 0; {
		parent := (child - 1) / 2
		if !targets.worse(child, parent) {
			break
		}
		targets.targets[parent], targets.targets[child] = targets.targets[child], targets.targets[parent]
		child = parent
	}
}

func (targets *targetMaxHeap) FixRoot() {
	for parent := 0; ; {
		left := parent*2 + 1
		if left >= len(targets.targets) {
			return
		}
		worst := left
		right := left + 1
		if right < len(targets.targets) && targets.worse(right, left) {
			worst = right
		}
		if !targets.worse(worst, parent) {
			return
		}
		targets.targets[parent], targets.targets[worst] = targets.targets[worst], targets.targets[parent]
		parent = worst
	}
}

func (targets *targetMaxHeap) worse(left, right int) bool {
	return proximityLess(targets.targets[right], targets.targets[left], targets.lockedNpcID, targets.heldNpcID)
}

func proximityLess(left, right rankedTarget, lockedNpcID, heldNpcID uint32) bool {
	leftLockRank := uint8(1)
	rightLockRank := uint8(1)
	if lockedNpcID != 0 && left.candidate.NpcID == lockedNpcID {
		leftLockRank = 0
	}
	if lockedNpcID != 0 && right.candidate.NpcID == lockedNpcID {
		rightLockRank = 0
	}
	if leftLockRank != rightLockRank {
		return leftLockRank < rightLockRank
	}
	leftHoldRank := uint8(1)
	rightHoldRank := uint8(1)
	if heldNpcID != 0 && left.candidate.NpcID == heldNpcID {
		leftHoldRank = 0
	}
	if heldNpcID != 0 && right.candidate.NpcID == heldNpcID {
		rightHoldRank = 0
	}
	if leftHoldRank != rightHoldRank {
		return leftHoldRank < rightHoldRank
	}
	if left.distanceSquared != right.distanceSquared {
		return left.distanceSquared < right.distanceSquared
	}
	return left.candidate.NpcID < right.candidate.NpcID
}

func normalizeCandidateCap(value int) int {
	if value <= 0 {
		return DefaultTargetCandidateCap
	}
	if value > MaximumTargetCandidateCap {
		return MaximumTargetCandidateCap
	}
	return value
}

func normalizeFreshnessPolicy(policy TargetFreshnessPolicy) TargetFreshnessPolicy {
	defaults := DefaultTargetFreshnessPolicy()
	if policy.PositionMaxAge <= 0 {
		policy.PositionMaxAge = defaults.PositionMaxAge
	}
	if policy.LeaderPositionMaxAge <= 0 {
		policy.LeaderPositionMaxAge = defaults.LeaderPositionMaxAge
	}
	if policy.LifeMaxAge <= 0 {
		policy.LifeMaxAge = defaults.LifeMaxAge
	}
	if policy.LockedPositionMaxAge <= 0 {
		policy.LockedPositionMaxAge = defaults.LockedPositionMaxAge
	}
	if policy.LockedLifeMaxAge <= 0 {
		policy.LockedLifeMaxAge = defaults.LockedLifeMaxAge
	}
	if policy.CampMaxAge <= 0 {
		policy.CampMaxAge = defaults.CampMaxAge
	}
	if policy.StatusMaxAge <= 0 {
		policy.StatusMaxAge = defaults.StatusMaxAge
	}
	// IdentityMaxAge CỐ Ý không có đường lấp mặc định: 0 ở đây có nghĩa là
	// "không hết hạn", và đó là giá trị đúng. Lấp nó bằng một mặc định dương sẽ
	// dựng lại đúng cái hạn chót đồng loạt đã mô tả ở
	// TargetFreshnessPolicy.IdentityMaxAge.
	if policy.MantleMaxAge <= 0 {
		policy.MantleMaxAge = defaults.MantleMaxAge
	}
	if policy.MatchupMaxAge <= 0 {
		policy.MatchupMaxAge = defaults.MatchupMaxAge
	}
	if policy.PlayerRelationMaxAge <= 0 {
		policy.PlayerRelationMaxAge = defaults.PlayerRelationMaxAge
	}
	return policy
}

// observationFresh nhận maxAge <= 0 là "quan sát này KHÔNG hết hạn".
//
// Không phải mọi thuộc tính đều được server đẩy theo chu kỳ. Thuộc tính nào chỉ
// đổi khi server chủ động báo đổi thì tuổi của nó không nói lên điều gì: nó
// đúng cho tới lúc có gói sau, và không có gói sau nghĩa là nó vẫn đúng. Đo một
// thứ như thế bằng đồng hồ chỉ tạo ra một hạn chót để mọi ứng viên cùng rụng.
// Xem TargetFreshnessPolicy.IdentityMaxAge.
//
// Ba chốt còn lại giữ nguyên và chúng mới là chốt thật: phải BIẾT, phải thuộc
// đúng thế hệ giao tranh, và phải quan sát trước thời điểm dựng ảnh chụp.
func observationFresh(meta ObservationMeta, generation uint64, builtAt time.Time, maxAge time.Duration) bool {
	return observationStaleReason(meta, generation, builtAt, maxAge) == staleReasonNone
}

// [FIX_REJECT_TALLY_SPLIT 2026-09-04] observationStaleReason là bản có tên của
// observationFresh. Cùng một phép kiểm, cùng một thứ tự — chỉ khác ở chỗ nó nói
// ra ứng viên trượt ở nhánh nào. observationFresh gọi thẳng vào đây nên không
// có chuyện hai tầng lệch nhau (CLAUDE.md §5.2).
func observationStaleReason(meta ObservationMeta, generation uint64, builtAt time.Time, maxAge time.Duration) staleReason {
	if !meta.Known || meta.Revision == 0 || meta.ObservedAt.IsZero() {
		return staleReasonUnknown
	}
	if meta.Generation != generation {
		return staleReasonGeneration
	}
	// Quan sát mang mốc SAU lúc dựng ảnh chụp là dữ liệu chưa thuộc về vòng này,
	// không phải dữ liệu cũ — xếp cùng nhóm "chưa biết".
	if meta.ObservedAt.After(builtAt) {
		return staleReasonUnknown
	}
	if maxAge <= 0 {
		return staleReasonNone
	}
	if builtAt.Sub(meta.ObservedAt) > maxAge {
		return staleReasonAge
	}
	return staleReasonNone
}

// observationFreshInto trả lời hệt observationFresh nhưng ghi lý do trượt vào
// *reason. Nhận con trỏ thay vì trả thêm giá trị để giữ nguyên hình dạng câu
// switch ở validTargetCandidate — đây là đường chạy nóng (mỗi nhịp, mỗi ứng
// viên, 300 nhân vật) nên không được sinh rác.
func observationFreshInto(meta ObservationMeta, generation uint64, builtAt time.Time,
	maxAge time.Duration, reason *staleReason) bool {

	got := observationStaleReason(meta, generation, builtAt, maxAge)
	if got != staleReasonNone {
		*reason = got
	}
	return got == staleReasonNone
}

func memberNpcID(memberIDs []uint32, npcID uint32) bool {
	for _, memberID := range memberIDs {
		if memberID == npcID {
			return true
		}
	}
	return false
}

func excludedNpcID(excludedIDs []uint32, npcID uint32) bool {
	for _, excludedID := range excludedIDs {
		if excludedID == npcID {
			return true
		}
	}
	return false
}

func integerMedian(values []uint64, ordered []uint64) (uint64, bool) {
	if len(values) == 0 {
		return 0, false
	}
	ordered = append(ordered[:0], values...)
	sortUint64s(ordered)
	middle := len(ordered) / 2
	if len(ordered)%2 != 0 {
		return ordered[middle], true
	}
	lower := ordered[middle-1]
	return lower + (ordered[middle]-lower)/2, true
}

func sortRankedTargets(values []rankedTarget) {
	for index := 1; index < len(values); index++ {
		value := values[index]
		position := index
		for position > 0 && CompareTargetKeys(value.key, values[position-1].key) < 0 {
			values[position] = values[position-1]
			position--
		}
		values[position] = value
	}
}

func sortTieValues(values []tieValue) {
	for index := 1; index < len(values); index++ {
		value := values[index]
		position := index
		for position > 0 && tieValueLess(value, values[position-1]) {
			values[position] = values[position-1]
			position--
		}
		values[position] = value
	}
}

func tieValueLess(left, right tieValue) bool {
	if left.value != right.value {
		return left.value < right.value
	}
	return left.npcID < right.npcID
}

func sortUint64s(values []uint64) {
	for index := 1; index < len(values); index++ {
		value := values[index]
		position := index
		for position > 0 && value < values[position-1] {
			values[position] = values[position-1]
			position--
		}
		values[position] = value
	}
}

func squaredDistance(leftX, leftY, rightX, rightY int32) uint64 {
	deltaX := absoluteInt64(int64(leftX) - int64(rightX))
	deltaY := absoluteInt64(int64(leftY) - int64(rightY))
	return saturatingAdd(saturatingSquare(deltaX), saturatingSquare(deltaY))
}

func absoluteInt64(value int64) uint64 {
	if value < 0 {
		return uint64(-value)
	}
	return uint64(value)
}

func saturatingSquare(value uint64) uint64 {
	maximum := ^uint64(0)
	if value != 0 && value > maximum/value {
		return maximum
	}
	return value * value
}

func saturatingAdd(left, right uint64) uint64 {
	maximum := ^uint64(0)
	if maximum-left < right {
		return maximum
	}
	return left + right
}

func integerSquareRoot(value uint64) uint64 {
	var result uint64
	var bit uint64 = 1 << 62
	for bit > value {
		bit >>= 2
	}
	for bit != 0 {
		if value >= result+bit {
			value -= result + bit
			result = (result >> 1) + bit
		} else {
			result >>= 1
		}
		bit >>= 2
	}
	return result
}

func compareUnsigned(left, right uint64) int {
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}
