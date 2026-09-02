package botbehavior

import (
	"fmt"
	"math"
	"time"

	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsmove"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	phase6SurvivalMedicinePermille = uint16(900)
	phase6SurvivalRetreatPermille  = uint16(300)
	phase6SurvivalResumePermille   = uint16(800)

	// phase6SurvivalPlayerRetreatPermille là ngưỡng lui chân khi kẻ đánh mình là
	// NGƯỜI CHƠI, chứ không phải quái.
	//
	// Vì sao phải có một ngưỡng RIÊNG thay vì bỏ hẳn ngưỡng: hai hỏng hóc đối
	// nghịch đã đo được trên cùng một lượt soak 02/09/2026.
	//
	//   - Giữ nguyên 300‰ cho người chơi thì không kịp. MộDungPhục chết 54 giây
	//     sau đòn đầu và cú khinh công duy nhất bắn lúc còn 130‰, đúng 11 giây
	//     trước khi chết; CưuMaTrí chết sau 8,2 giây. Người chơi dồn sát thương
	//     nhanh hơn hẳn quái nên mốc viết cho quái luôn tới muộn.
	//
	//   - Bỏ hẳn ngưỡng thì hỏng nặng hơn. Bản chạy lúc 20:16 làm đúng thế —
	//     "đang bị người chơi đánh" cho đi thẳng qua cả cổng máu lẫn cổng xác
	//     nhận sát thương — và PT001 sinh 1.127 dòng COMBAT_SURVIVAL_RETREAT
	//     trong 11 phút, 1.027 dòng trong số đó ở ĐÚNG 1000‰ máu đầy,
	//     attacker_npc_id=0, hai dòng liền nhau cách 21 ms. Đó là "nó nhảy liên
	//     tục ... chạy xong bỏ bãi train luôn" ở mục 2 của báo cáo.
	//
	// 600‰ là mốc "đã ăn đủ đòn để biết mình đang thua", không phải mốc "có
	// người vừa chạm vào mình". Nó cho khinh công sớm hơn 300‰ đúng một nửa cây
	// máu — thừa cho quãng 8,2 giây ngắn nhất đo được — mà vẫn đòi mất máu THẬT
	// nên máu đầy thì không bao giờ chạy.
	phase6SurvivalPlayerRetreatPermille = uint16(600)

	phase6SurvivalPriority   = 2248 // Aura maintenance remains the absolute combat invariant at 2250.
	phase6SurvivalUseTimeout = 3 * time.Second
	// phase6SurvivalUseFloor là giãn cách giữa hai bình thuốc.
	//
	// Hồi chiêu thật của server chỉ 6 khung hình ở 18 FPS (CDType 1), tức ~333
	// ms — nhưng đó là TRẦN DƯỚI của giao thức, không phải nhịp nên dùng. Vận
	// hành chốt 1 giây mỗi bình (02/09/2026): uống dồn không cứu được nhân vật
	// đang bị burst, nó chỉ đốt sạch túi thuốc. ShaoKahn bắn 3 viên trong 0,1
	// giây rồi chết sau 0,9 giây.
	phase6SurvivalUseFloor       = time.Second
	phase6SurvivalUseQuarantine  = 4 * time.Second
	phase6SurvivalGrantCooldown  = 60 * time.Second
	phase6SurvivalGrantRetry     = 5 * time.Second
	phase6SurvivalJumpRetry      = 1200 * time.Millisecond
	phase6SurvivalJumpSettle     = 700 * time.Millisecond
	phase6SurvivalJumpDistance   = 820.0
	phase6SurvivalReturnRadius   = 180
	phase6SurvivalThreatRadius   = uint32(1400)
	phase6SurvivalThreatScanCap  = 16
	phase6SurvivalMaxRetreatJump = 3
)

type phase6SurvivalMode uint8

const (
	phase6SurvivalNormal phase6SurvivalMode = iota
	phase6SurvivalRetreating
	phase6SurvivalRecovering
	phase6SurvivalReturning
)

func (mode phase6SurvivalMode) String() string {
	switch mode {
	case phase6SurvivalRetreating:
		return "RETREATING"
	case phase6SurvivalRecovering:
		return "RECOVERING"
	case phase6SurvivalReturning:
		return "RETURNING"
	default:
		return "NORMAL"
	}
}

// phase6SurvivalRuntime is intentionally role-local. Every party member owns
// its medicine decision; a dead or disconnected leader cannot strand the team.
type phase6SurvivalRuntime struct {
	mode       phase6SurvivalMode
	generation uint64
	mapID      int32
	startedAt  time.Time

	returnPoint mapdata.Point
	returnSet   bool

	jumpFrom   mapdata.Point
	jumpTarget mapdata.Point
	jumpSentAt time.Time
	jumpCount  int

	medicineItemID          uint32
	medicineTemplate        gsitem.Template
	medicineSentAt          time.Time
	medicineDeadline        time.Time
	medicineResultSeen      bool
	medicineAccepted        bool
	medicineResultConflict  bool
	medicineMalformed       bool
	medicineCooldownUntil   time.Time
	medicineQuarantineUntil time.Time

	grantRequestID   string
	grantRequestedAt time.Time
	grantRetryAt     time.Time

	// Hai mẫu máu liên tiếp, dùng làm BẰNG CHỨNG mất máu trước khi bỏ chạy.
	// Xem phase6SurvivalDamageConfirmed.
	//
	// lifeSampleMaxLife/lifePriorMaxLife là MẪU SỐ của từng mẫu. Bắt buộc phải
	// giữ, vì tỉ lệ máu chỉ so được với nhau khi hai mẫu cùng mẫu số — xem
	// phase6SurvivalDamageConfirmed.
	lifeSampleRevision  uint64
	lifeSamplePermille  uint16
	lifeSampleMaxLife   uint32
	lifeSampleValid     bool
	lifeSampleAt        time.Time
	lifePriorPermille   uint16
	lifePriorMaxLife    uint32
	lifePriorValid      bool
	lifePriorAt         time.Time
	unconfirmedLoggedAt time.Time

	// collapseRevision: số hiệu bản ghi máu của cú SỤT ĐỘT NGỘT đang chờ được
	// một mẫu ĐỘC LẬP xác nhận. Xem phase6SurvivalCollapsePending.
	collapseRevision uint64

	// retreatRevision là số hiệu bản ghi máu đã SINH RA lượt lui gần nhất.
	//
	// MỘT MẪU MÁU CHỈ ĐƯỢC QUYẾT ĐỊNH MỘT LẦN.
	//
	// observePhase6SurvivalEmergency chạy mỗi nhịp reconcile, nhưng mọi dữ kiện
	// nó dùng đều đến từ một mẫu máu. Không có chốt này thì bất kỳ điều kiện nào
	// còn ĐÚNG ở mức (level-true) cũng sinh ra một lượt lui mới ở mỗi nhịp, và
	// beginPhase6SurvivalRetreat thì huỷ chiêu đang niệm, huỷ buff, dừng Mover
	// rồi ghi một dòng log — nên vòng ấy vừa làm nhân vật không đánh nổi vừa đốt
	// CPU.
	//
	// Đã xảy ra thật: bản chạy 20:16 ngày 02/09/2026 để "đang bị người chơi
	// đánh" đi vòng qua cổng máu, nên máu đầy 1000‰ vẫn vào lui; lui xong mode
	// thành Retreating, nhịp sau `hp >= phase6SurvivalResumePermille` lật nó
	// sang Returning, mà Returning lại được phép vào lui tiếp — vòng kín chạy ở
	// ~50 Hz. PT001 sinh 1.127 dòng COMBAT_SURVIVAL_RETREAT trong 11 phút, hai
	// dòng liền nhau cách 21 ms.
	//
	// Khoá theo VitalsRevision chứ không theo đồng hồ: nó hỏi đúng câu cần hỏi —
	// "đã có quan sát máu MỚI nào kể từ lần lui trước chưa" — nên không có hạn
	// chờ nào để chỉnh sai, và một cú mất máu thật ở gói kế tiếp vẫn lui được
	// ngay.
	retreatRevision uint64

	// Trạng thái ngựa GẦN NHẤT đã biết, và mẫu máu phải bỏ đi vì nó rơi đúng vào
	// lần đổi trạng thái đó. Xem notePhase6MountRegime.
	mounted               bool
	mountedKnown          bool
	lifeScaleSkipRevision uint64
}

// noteLife ghi lại mẫu máu MỚI NHẤT và trả về mẫu ngay trước đó.
//
// Khoá theo VitalsRevision chứ không theo đồng hồ: cùng một gói được đọc lại
// nhiều nhịp không được tính thành hai lần quan sát độc lập.
func (runtime *phase6SurvivalRuntime) noteLife(self gsworld.Entity, now time.Time) (uint16, bool) {
	if runtime.lifeSampleValid && runtime.lifeSampleRevision == self.VitalsRevision {
		return runtime.lifePriorPermille, runtime.lifePriorValid
	}
	runtime.lifePriorPermille = runtime.lifeSamplePermille
	runtime.lifePriorMaxLife = runtime.lifeSampleMaxLife
	runtime.lifePriorValid = runtime.lifeSampleValid
	runtime.lifePriorAt = runtime.lifeSampleAt
	runtime.lifeSamplePermille = self.LifePermille
	runtime.lifeSampleMaxLife = self.MaxLife
	runtime.lifeSampleRevision = self.VitalsRevision
	runtime.lifeSampleValid = true
	runtime.lifeSampleAt = self.VitalsObservedAt
	if runtime.lifeSampleAt.IsZero() {
		runtime.lifeSampleAt = now
	}
	return runtime.lifePriorPermille, runtime.lifePriorValid
}

// phase6SurvivalCollapsePending chặn đúng MỘT dạng bằng chứng giả: máu đầy rơi
// thẳng xuống dưới ngưỡng lui trong MỘT bản ghi.
//
// Vì sao dạng này không phải mất máu: server đọc tỉ lệ máu bằng
// m_CurrentLife/m_CurrentLifeMax, mà hai vế đó không phải lúc nào cũng cùng một
// thước. Khi thuộc tính nhân vật được dựng lại (KNpc::RestoreNpcBaseInfo đặt
// m_CurrentLife = m_LifeMax rồi mới đắp lại trang bị và nội công lên
// m_CurrentLifeMax), có đúng một gói mang TỬ SỐ là máu nền còn MẪU SỐ đã là máu
// đầy đủ. Đây là bản sao của cái bẫy mà notePhase6MountRegime đã dựng chốt cho
// ranh giới lên/xuống ngựa, chỉ khác nguồn kích hoạt.
//
// Dấu nhận biết trên log 30/08/2026 — 23 dòng COMBAT_SURVIVAL_RETREAT của cả
// hai phiên đều có prior_permille=1000 và rơi vào khoảng 126–238‰, với
// life_current LẶP LẠI Y HỆT: 1171 (4 lần)/9297, 1546 (3 lần)/7295,
// 1006 (2 lần)/6757, 959 (2 lần)/6757. Máu bị đánh thật không bao giờ dừng lại
// đúng cùng một con số hàng loạt lần. Nhân vật DioBrando trong ba lần đó không
// hề có ai đánh (attacker_npc_id=0) và trở lại đánh tiếp sau 240 ms.
//
// Cái giá của chốt: một cú bạo phát THẬT bị hoãn đúng một gói máu. Đo trên
// chính log đó, hai mẫu máu của bản thân cách nhau 211–448 ms
// (sample_gap_ms), nên cái giá là dưới nửa giây — rẻ hơn hẳn một lượt khinh
// công sai, vốn kéo theo bỏ mục tiêu, uống thuốc, rồi lên ngựa đuổi lại.
//
// Trả về true nghĩa là "chưa đủ bằng chứng, chờ bản ghi kế tiếp".
func (runtime *phase6SurvivalRuntime) phase6SurvivalCollapsePending(hp, prior uint16,
	revision uint64) bool {

	if revision == 0 || prior < phase6SurvivalResumePermille || hp > phase6SurvivalRetreatPermille {
		runtime.collapseRevision = 0
		return false
	}
	if runtime.collapseRevision == 0 || runtime.collapseRevision == revision {
		runtime.collapseRevision = revision
		return true
	}
	runtime.collapseRevision = 0
	return false
}

func (runtime *phase6SurvivalRuntime) clearLifeSamples() {
	runtime.collapseRevision = 0
	runtime.lifeSampleRevision = 0
	runtime.lifeSamplePermille = 0
	runtime.lifeSampleValid = false
	runtime.lifeSampleAt = time.Time{}
	runtime.lifePriorPermille = 0
	runtime.lifePriorValid = false
	runtime.lifePriorAt = time.Time{}
}

// phase6SurvivalDamageConfirmed trả lời đúng một câu: có bằng chứng nhân vật
// ĐANG mất máu không.
//
// Vì sao cần: máu của chính bot cũng đi theo vòng đồng bộ round-robin của
// region (xem phase6_freshness.go), nên "mới" ở đây chỉ có nghĩa là gói tới
// trong khoảng 2 nhịp — tới 30 giây khi server tụt FPS. Một con số thấp đọc
// được từ một gói như vậy KHÔNG chứng minh nhân vật đang bị đánh; nó có thể là
// đáy máu của một pha giao tranh đã qua, hoặc ảnh chụp trước khi Nga My hồi máu.
// Quyết định nhảy dựa trên nó cho ra đúng báo cáo "không mất máu mà vẫn khinh
// công" (mục 6).
//
// Bằng chứng chấp nhận được có hai dạng, cả hai đều cần HAI quan sát độc lập:
//   - máu vừa TỤT so với mẫu trước, hoặc
//   - máu đã ở dưới ngưỡng trong CẢ HAI mẫu liên tiếp.
//
// Không có mẫu trước thì chờ thêm đúng một nhịp. Đây không phải khoảng trống
// nguy hiểm: nhánh uống thuốc bắn ở mốc 900‰ và KHÔNG đi qua cổng này.
//
// HAI mẫu đó còn phải LIỀN NHAU về thời gian, và đây là chỗ bản trước còn hở.
// Máu của chính bot chỉ về theo gói s2c_syncnpcmin2, mà gói đó CHỈ được gửi khi
// nhân vật đang ở chế độ chiến đấu (knpc.cpp:5455 — `if (m_FightMode ||
// kind_normal == m_Kind)`); ra khỏi chế độ chiến đấu thì server chuyển sang gói
// 79 và bot xoá cờ HasVitals. Nghĩa là hai mẫu liên tiếp có thể cách nhau hàng
// chục giây, ôm trọn cả một pha giao tranh đã kết thúc và một lần hồi máu. So
// "đáy máu của trận trước" với "mẫu vừa nhận" rồi kết luận ĐANG mất máu chính
// là báo cáo "khinh công trong khi chưa mất máu" ở mục 4.
//
// Cửa sổ liền nhau lấy đúng nhịp đồng bộ đo được nhân đôi — cùng thước với
// phase6SyncWindow — nên nó tự giãn khi máy chủ tụt FPS thay vì là một hằng số
// đoán.
// HAI MẪU CHỈ SO ĐƯỢC KHI CÙNG MẪU SỐ.
//
// priorMaxLife/sampleMaxLife là cây máu tối đa của từng mẫu. Server gửi tỉ lệ
// dưới dạng _CalcPercent(m_CurrentLife, m_CurrentLifeMax) (knpc.cpp:5514), và
// m_CurrentLifeMax bị VIẾT LẠI mỗi lần thuộc tính nhân vật đổi: lên/xuống ngựa
// (KPlayerItem::UpdateRideHorse gỡ rồi đắp lại thuộc tính ngẫu nhiên của ngựa,
// KNpc::SetRideHorse gọi RefreshPassivitySkill), buff cộng sinh lực hết hạn, và
// KNpc::RestoreNpcBaseInfo. Khi mẫu số đổi, một tỉ lệ THẤP HƠN không chứng minh
// mất máu — nó chỉ chứng minh phép chia đã đổi thước.
//
// Vận hành cảnh báo thẳng (02/09/2026): *"lên xuống ngựa là tụt máu đấy nhé"*.
// Đo lại trên chính log lượt đó: riêng DươngQuá (char_id=666a33e1d3fa) có ba giá
// trị life_max khác nhau trong 11 phút — 10708, 9908 và 7296; HồngThất có năm
// giá trị 10628/11428/9191/8391/7483. Đi từ mẫu số 10708 sang 7296 kéo tỉ lệ
// tụt 32% chỉ bằng phép chia, thừa sức xuyên cả ngưỡng 600‰ của
// phase6SurvivalPlayerRetreatPermille.
//
// Đây là chốt theo GIÁ TRỊ, không phải theo đồng hồ: không có cửa sổ mù nào để
// chỉnh sai, và mẫu kế tiếp — đã cùng mẫu số với mẫu này — lại so được bình
// thường, nên một cú mất máu thật chỉ chậm đúng một gói.
//
// Nó KHÔNG thay thế notePhase6MountRegime: hàm kia bỏ mẫu vắt qua ranh giới cờ
// ngựa mà bot NHÌN THẤY, còn chốt này bắt mọi lần đổi thước kể cả khi bot không
// thấy nguyên nhân.
func phase6SurvivalLifeScaleStable(hadPrior bool, priorMaxLife, sampleMaxLife uint32) bool {
	if !hadPrior {
		return false
	}
	return priorMaxLife != 0 && sampleMaxLife != 0 && priorMaxLife == sampleMaxLife
}

func phase6SurvivalDamageConfirmed(hp, prior uint16, hadPrior bool,
	priorMaxLife, sampleMaxLife uint32,
	priorAt, sampleAt time.Time, window time.Duration) bool {
	if !hadPrior {
		return false
	}
	if !phase6SurvivalLifeScaleStable(hadPrior, priorMaxLife, sampleMaxLife) {
		return false
	}
	// A low but unchanged sample is stale-state evidence, not damage. Require a
	// real downward transition so a bot cannot jump repeatedly at a remembered
	// low HP value after the fight has already ended.
	if prior <= hp {
		return false
	}
	if priorAt.IsZero() || sampleAt.IsZero() || sampleAt.Before(priorAt) {
		return false
	}
	return sampleAt.Sub(priorAt) <= window
}

func (b *Bot) registerPhase6SurvivalTask() error {
	if b == nil || b.scheduler == nil || !b.config.CombatShadow || !b.config.CombatCast {
		return nil
	}
	definition, ok := FutureTaskDefinition(TaskIDFutureCombatSurvival)
	if !ok {
		return fmt.Errorf("phase6 survival definition missing")
	}
	definition.Dependencies = nil
	definition.Priority = phase6SurvivalPriority
	definition.RequiredActivityType = ActivityNone
	definition.EventConflictPolicy = EventConflictAllow
	definition.RequiredSnapshots = []SnapshotKind{
		SnapshotCharacter, SnapshotWorld,
	}
	// Reconcile chooses the exact leases for jump, medicine, or return. Keeping
	// the catalog empty lets an emergency jump proceed while an unrelated item
	// receipt is draining.
	definition.RequiredLeases = nil
	definition.ConflictsWithItemWorkflow = false
	return b.scheduler.Register(TaskRegistration{
		Definition: definition,
		Reconcile:  b.reconcilePhase6Survival,
		Step:       b.stepPhase6Survival,
	})
}

// notePhase6MountRegime bỏ đúng MỘT mẫu máu: mẫu đang hiện hành vào lúc cờ ngựa
// vừa đổi.
//
// Vì sao phải bỏ: hai bên của một lần lên/xuống ngựa KHÔNG cùng một thước đo.
// Server gửi tỉ lệ máu dưới dạng btCurrentLifePerCent =
// _CalcPercent(m_CurrentLife, m_CurrentLifeMax) (knpc.cpp:5514), mà cả hai vế
// đều bị viết lại trong lúc chuyển: KPlayerItem::UpdateRideHorse gỡ rồi áp lại
// thuộc tính ngẫu nhiên của con ngựa và KNpc::SetRideHorse gọi
// RefreshPassivitySkill, nên có một khung hình mà tử số thuộc chế độ này còn
// mẫu số đã thuộc chế độ kia. Đọc tỉ lệ ở đúng khung hình đó ra một con số vô
// nghĩa.
//
// Đo trên log 27/08/2026, nhân vật DươngKhang cùng đội TâyĐộc
// (char_id=529baa3302e2):
//
//	16:17:02.916 MOUNT_STATE mounted=false
//	16:17:02.917 COMBAT_SURVIVAL_RETREAT life_permille=63 life_current=575
//	             life_max=9138 prior_permille=1000 sample_gap_ms=234
//	16:17:02.921 COMBAT_SURVIVAL_JUMP  attack_blocked=true
//
// Một mili giây sau khi server xác nhận đã xuống ngựa, cây máu đọc ra 6,3%.
// Con số life_current đó lặp lại Y HỆT ở mọi lần: 575 cho nhân vật này, 587 cho
// TâyĐộc, 594 và 585 cho hai người khác — máu bị đánh thật không bao giờ rơi
// đúng cùng một giá trị hàng chục lần. Đó là máu nền khi chưa tính nội công,
// đứng cạnh cây máu tối đa ĐÃ tính nội công.
//
// Hậu quả dây chuyền là mục 2 của báo cáo: tụt máu giả -> COMBAT_SURVIVAL_RETREAT
// -> khinh công (COMBAT_SURVIVAL_JUMP, attack_blocked=true) -> uống thuốc ->
// FOLLOW_LEADER lại lên ngựa đuổi theo -> lần thi triển kế tiếp lại cho xuống
// ngựa -> lặp. Cả phiên có 29 lượt lui và 0 dòng
// COMBAT_SURVIVAL_RETREAT_UNCONFIRMED, tức mọi lượt lui đều đi qua cổng "đã xác
// nhận mất máu" bằng chính cặp mẫu vắt qua ranh giới này.
//
// Chỉ bỏ MỘT mẫu, không mở một cửa sổ mù đo bằng đồng hồ: gói kế tiếp mang tỉ lệ
// của chế độ mới và mọi quyết định lại chạy bình thường. Nếu nhân vật thật sự
// đang bị đánh lúc xuống ngựa thì hai mẫu sau đó vẫn cho ra một lượt lui đúng,
// chỉ chậm đúng một nhịp đồng bộ.
func (b *Bot) notePhase6MountRegime(snapshot ServerSnapshot) {
	if b == nil || b.world == nil || !snapshot.Character.MountedKnown {
		return
	}
	runtime := &b.phase6Survival
	if !runtime.mountedKnown {
		runtime.mounted = snapshot.Character.Mounted
		runtime.mountedKnown = true
		return
	}
	if runtime.mounted == snapshot.Character.Mounted {
		return
	}
	runtime.mounted = snapshot.Character.Mounted
	runtime.clearLifeSamples()
	if self, known := b.world.Self(); known {
		runtime.lifeScaleSkipRevision = self.VitalsRevision
	}
}

func (b *Bot) observePhase6SurvivalEmergency(snapshot ServerSnapshot, now time.Time) {
	if b == nil || !b.config.CombatShadow || !b.config.CombatCast {
		return
	}
	character := snapshot.Character
	if !character.LifeStateKnown || character.LifeState != CharacterLifeAlive || b.lifecycleBlocked {
		if character.LifeStateKnown && character.LifeState != CharacterLifeAlive {
			b.phase6Survival.resetActive()
		}
		return
	}
	// Trước MỌI lần đọc máu: một lần đổi trạng thái ngựa làm mẫu đang hiện hành
	// mất giá trị. Xem notePhase6MountRegime.
	b.notePhase6MountRegime(snapshot)
	self, hp, known := b.phase6SurvivalLife(snapshot, now)
	if !known {
		return
	}
	runtime := &b.phase6Survival
	if runtime.generation != 0 && (runtime.generation != character.CombatGeneration ||
		runtime.mapID != character.MapID) {
		runtime.resetActive()
	}
	runtime.generation = character.CombatGeneration
	runtime.mapID = character.MapID

	priorPermille, hadPrior := runtime.noteLife(self, now)

	// KHÔNG suy ra kẻ tấn công từ cú tụt máu. Xem ghi chú cuối
	// self_defense_retaliate.go: đường đoán đã bị xoá vì client không bao giờ
	// đoán, và vì lý lẽ biện hộ cho nó ("gói 93/133 mù với đánh thường") sai —
	// đòn thường trong engine này cũng là một chiêu.
	//
	// Cú tụt máu vẫn được ghi nhận cho bộ sinh tồn ngay bên dưới; nó chỉ không
	// còn được dùng để đặt tên một kẻ tấn công.
	_ = hadPrior
	_ = priorPermille

	if runtime.mode != phase6SurvivalNormal && hp >= phase6SurvivalResumePermille {
		runtime.mode = phase6SurvivalReturning
	}
	// Hết giao tranh thì thôi lui, kể cả khi máu chưa lên tới mốc 800‰.
	//
	// Bản trước chỉ rời Recovering khi máu đủ cao, mà Recovering vẫn giữ
	// LeaseMovement và vẫn chặn mọi đòn đánh (phase6SurvivalBlocksCombat). Một
	// nhân vật đã thoát khỏi nguy hiểm nhưng chưa hồi đủ máu — thường gặp nhất
	// là hết thuốc — vì thế đứng chôn chân vô thời hạn. Đây là điều kiện KHÔNG
	// đo bằng đồng hồ: nó hỏi "còn ai đánh mình không", không hỏi "đã chờ đủ lâu
	// chưa".
	// Chuyển sang Returning chứ không về thẳng Normal: nhân vật vẫn đang đứng
	// lệch một cú nhảy so với chỗ đứng của nó, và stepPhase6SurvivalReturn là
	// nhánh đưa nó về đúng đội hình rồi mới kết thúc.
	if runtime.mode == phase6SurvivalRecovering && !b.phase6SurvivalCombatContext(now) {
		runtime.mode = phase6SurvivalReturning
		return
	}
	// BỊ NGƯỜI CHƠI ĐÁNH THÌ HẠ NGƯỠNG LUI, KHÔNG PHẢI BỎ NGƯỠNG.
	//
	// Ngưỡng 300‰ là ngưỡng viết cho quái: quái đánh chậm và bot đánh lại được,
	// nên chờ tới khi máu thấp rồi mới lui là hợp lý. Người chơi thì dồn sát
	// thương nhanh hơn hẳn, nên mốc ấy tới muộn — xem
	// phase6SurvivalPlayerRetreatPermille để biết cả hai vế của phép đo.
	//
	// Bỏ chạy KHÔNG loại trừ đánh trả: phase6SurvivalBlocksCombat mở riêng một
	// cửa cho đúng kẻ vừa đánh mình, nên nhân vật vừa nhảy vừa bắn lại nó. Hai
	// việc chạy song song, đúng như ghi chú ở khối ngay dưới.
	underPlayerAttack := b.phase6UnderLocalAttack(now)
	retreatFloor := phase6SurvivalRetreatPermille
	if underPlayerAttack {
		retreatFloor = phase6SurvivalPlayerRetreatPermille
	}
	if hp > retreatFloor {
		return
	}
	if !b.phase6SurvivalCombatContext(now) {
		return
	}
	// MÁU THẤP THÌ BỎ CHẠY, BẤT KỂ AI ĐANG ĐÁNH.
	//
	// Ở đây từng có một chốt từ chối bỏ chạy khi kẻ tấn công là NGƯỜI CHƠI, lập
	// luận rằng người chơi có khinh công và chiêu tầm xa nên chạy cũng không
	// thoát, chi bằng đứng đánh trả. Vận hành đã bác bỏ (02/09/2026): "bị đánh
	// mà máu thấp thì phải bỏ chạy, dùng khinh công mà bỏ chạy, bất kể đó là
	// boss hay người".
	//
	// Chốt cũ hiểu sai vấn đề nó đang giải. Việc không đánh trả KHÔNG phải do
	// bỏ chạy gây ra — nó do sendRetaliationFlag tự chặn mình gửi lệnh đổi chế
	// độ PK khi thấy m_FightMode, mà bị đánh thì luôn đang ở trạng thái đó. Đo
	// trên log 01/09/2026: 101 dòng SELF_DEFENSE_PK_SEND_SKIPPED_FIGHT_MODE đối
	// lại 6 dòng PK_SENT. Cấm bỏ chạy vì thế không đổi được gì về phản kháng,
	// chỉ bỏ mất đường sống duy nhất. ShaoKahn chết lúc 20:22:00 sau khi uống 3
	// viên thuốc trong 0,1 giây mà không nhảy lấy một cú.
	//
	// Hai việc nay chạy song song và không đá nhau: đánh trả do
	// selfDefenseController lo (đổi chế độ PK, mở ngoại lệ mục tiêu), còn bỏ
	// chạy do đây lo. Kẻ tấn công vẫn nằm trong ngoại lệ mục tiêu suốt cửa sổ
	// đánh trả, nên đủ máu quay lại là đánh tiếp được ngay.
	if runtime.mode != phase6SurvivalNormal && runtime.mode != phase6SurvivalReturning {
		return
	}
	// Mẫu máu này đã sinh ra một lượt lui rồi thì thôi. Xem retreatRevision.
	if self.VitalsRevision != 0 && self.VitalsRevision == runtime.retreatRevision {
		return
	}
	window := b.phase6SurvivalSampleWindow()
	// MẪU SỐ ĐỔI THÌ KHÔNG AI ĐƯỢC MIỄN, KỂ CẢ KHI ĐANG BỊ NGƯỜI CHƠI ĐÁNH.
	//
	// Đây là chốt về PHÉP TÍNH, không phải chốt về sự kiên nhẫn: hai tỉ lệ tính
	// trên hai cây máu tối đa khác nhau thì hiệu của chúng không mang nghĩa gì.
	// Lên/xuống ngựa đổi mẫu số, mà lên/xuống ngựa lại xảy ra NHIỀU NHẤT đúng
	// lúc đang giao tranh — tức đúng lúc underPlayerAttack đang true. Miễn chốt
	// này cho nhánh bị đánh là mở lại đúng cái bẫy đã sinh ra khinh công liên
	// tục. Xem phase6SurvivalDamageConfirmed để biết số đo.
	if !phase6SurvivalLifeScaleStable(hadPrior, runtime.lifePriorMaxLife,
		runtime.lifeSampleMaxLife) {
		if b.log != nil && (runtime.unconfirmedLoggedAt.IsZero() ||
			now.Sub(runtime.unconfirmedLoggedAt) >= 15*time.Second) {
			runtime.unconfirmedLoggedAt = now
			b.log.Event("COMBAT_SURVIVAL_RETREAT_UNCONFIRMED",
				"life_permille", hp, "prior_permille", priorPermille,
				"prior_known", hadPrior,
				"life_max", runtime.lifeSampleMaxLife,
				"prior_life_max", runtime.lifePriorMaxLife,
				"under_player_attack", underPlayerAttack,
				"reason", "life_scale_changed", "outbound", false)
		}
		return
	}
	// Cổng xác nhận sát thương tồn tại để lọc CÚ TỤT MÁU GIẢ — mẫu máu vắt qua
	// ranh giới lên/xuống ngựa từng sinh ra khinh công liên tục. Nó hỏi "cú tụt
	// này có thật không" vì lúc đó bằng chứng duy nhất là hai mẫu máu.
	//
	// Khi kẻ tấn công là NGƯỜI CHƠI thì đã có bằng chứng trực tiếp và mạnh hơn
	// hẳn: gói chiêu thức vừa nhắm vào mình, và nó đã bị chặn thời hạn riêng bởi
	// selfDefenseRetaliationWindow. Bắt nó chờ thêm một cặp mẫu máu hợp lệ chính
	// là quãng trễ đã giết MộDungPhục.
	if !underPlayerAttack && !phase6SurvivalDamageConfirmed(hp, priorPermille, hadPrior,
		runtime.lifePriorMaxLife, runtime.lifeSampleMaxLife,
		runtime.lifePriorAt, runtime.lifeSampleAt, window) {
		if b.log != nil && (runtime.unconfirmedLoggedAt.IsZero() ||
			now.Sub(runtime.unconfirmedLoggedAt) >= 15*time.Second) {
			runtime.unconfirmedLoggedAt = now
			b.log.Event("COMBAT_SURVIVAL_RETREAT_UNCONFIRMED",
				"life_permille", hp, "prior_permille", priorPermille,
				"prior_known", hadPrior,
				"sample_gap_ms", phase6SurvivalSampleGapMS(runtime.lifePriorAt, runtime.lifeSampleAt),
				"vitals_age_ms", now.Sub(self.VitalsObservedAt).Milliseconds(),
				"sync_window", window.String(), "outbound", false)
		}
		return
	}
	// Cú sụt đột ngột phải được một bản ghi máu ĐỘC LẬP xác nhận — trừ khi đã
	// biết ai đang đánh mình. Cùng lý lẽ với cổng ngay trên: chờ thêm một bản
	// ghi máu độc lập là chờ đúng quãng thời gian mà người chơi cần để kết liễu.
	if !underPlayerAttack &&
		runtime.phase6SurvivalCollapsePending(hp, priorPermille, self.VitalsRevision) {
		if b.log != nil {
			b.log.Event("COMBAT_SURVIVAL_RETREAT_UNCONFIRMED",
				"life_permille", hp, "prior_permille", priorPermille,
				"prior_known", hadPrior, "life_current", self.CurrentLife,
				"life_max", self.MaxLife, "vitals_revision", self.VitalsRevision,
				"sample_gap_ms", phase6SurvivalSampleGapMS(runtime.lifePriorAt, runtime.lifeSampleAt),
				"reason", "collapse_needs_independent_sample", "outbound", false)
		}
		return
	}
	b.beginPhase6SurvivalRetreat(snapshot, self, now, priorPermille)
}

// phase6SurvivalSampleWindow là cửa sổ "hai mẫu máu còn LIỀN NHAU đủ để một cú
// tụt giữa chúng có nghĩa là ĐANG bị đánh".
//
// Nó bám nhịp đồng bộ đo được, nhưng có TRẦN riêng và trần đó không phải nhịp
// đồng bộ. Hai câu hỏi khác nhau:
//
//   - "Con số máu này còn dùng được không" — đo bằng nhịp đồng bộ, vì gói tới
//     chậm không làm con số sai. Đó là phase6SurvivalVitalsFresh.
//   - "Cú tụt giữa hai mẫu này có phải đang xảy ra không" — KHÔNG đo bằng nhịp
//     đồng bộ. Một region đông npc có nhịp 13–15 giây; so máu của hai mẫu cách
//     nhau ngần ấy thì ôm trọn cả một pha giao tranh đã kết thúc lẫn một lần hồi
//     máu, và bot bỏ chạy vì một trận đánh đã tan từ lâu.
//
// Trần lấy lại selfDefenseAttackerFresh chứ không đặt thêm một hằng số mới: đó
// đã là câu trả lời của hệ thống cho "kẻ vừa đánh mình còn được coi là đang đánh
// mình trong bao lâu". Hai chốt trả lời cùng một câu hỏi thì phải dùng chung một
// con số, nếu không chúng sẽ lệch nhau đúng kiểu đã sinh ra livelock ở chỗ khác.
func (b *Bot) phase6SurvivalSampleWindow() time.Duration {
	window := b.phase6SyncWindow()
	if window > selfDefenseAttackerFresh {
		return selfDefenseAttackerFresh
	}
	return window
}

// phase6SurvivalSampleGapMS trả về khoảng cách giữa hai mẫu máu, hoặc -1 khi
// chưa đủ hai mẫu. Chỉ dùng cho log.
func phase6SurvivalSampleGapMS(priorAt, sampleAt time.Time) int64 {
	if priorAt.IsZero() || sampleAt.IsZero() || sampleAt.Before(priorAt) {
		return -1
	}
	return sampleAt.Sub(priorAt).Milliseconds()
}

func (b *Bot) beginPhase6SurvivalRetreat(snapshot ServerSnapshot, self gsworld.Entity,
	now time.Time, priorPermille uint16) {
	runtime := &b.phase6Survival
	if !runtime.returnSet {
		runtime.returnPoint = mapdata.Point{X: self.Position.X, Y: self.Position.Y}
		if point, ok := b.phase6SurvivalFormationPoint(snapshot); ok {
			runtime.returnPoint = point
		}
		runtime.returnSet = true
	}
	runtime.mode = phase6SurvivalRetreating
	runtime.startedAt = now
	runtime.retreatRevision = self.VitalsRevision
	runtime.jumpCount = 0
	runtime.jumpSentAt = time.Time{}
	b.abortPhase6Cast(now, "survival_retreat")
	b.abortPhase6Buff(now, "survival_retreat")
	if b.mover != nil {
		b.mover.Stop(now, "survival_retreat")
	}
	b.invalidatePhase6SurvivalCombat(now)
	if b.log != nil {
		attacker := uint32(0)
		if b.selfDefense != nil {
			attacker, _ = b.selfDefense.AttackerNPCID(now)
		}
		b.log.Event("COMBAT_SURVIVAL_RETREAT",
			"life_permille", self.LifePermille,
			"life_current", self.CurrentLife, "life_max", self.MaxLife,
			// Bằng chứng của quyết định, in thẳng thay vì để phiên sau suy luận:
			// mẫu trước là bao nhiêu, hai mẫu cách nhau bao lâu, ảnh chụp thuộc
			// thế hệ giao tranh nào, và có ai đang đánh mình không.
			"prior_permille", priorPermille,
			"sample_gap_ms", phase6SurvivalSampleGapMS(runtime.lifePriorAt, runtime.lifeSampleAt),
			"entity_generation", self.Generation,
			"snapshot_generation", snapshot.Character.CombatGeneration,
			"attacker_npc_id", attacker,
			"mounted", snapshot.Character.Mounted,
			"vitals_age_ms", now.Sub(self.VitalsObservedAt).Milliseconds(),
			"position_age_ms", now.Sub(self.PositionObservedAt).Milliseconds(),
			"retreat_threshold", phase6SurvivalRetreatPermille,
			"sync_window", b.phase6SyncWindow().String(),
			"return_x", runtime.returnPoint.X, "return_y", runtime.returnPoint.Y,
			"aura_released", false, "outbound", false)
	}
}

func (b *Bot) invalidatePhase6SurvivalCombat(now time.Time) {
	if b == nil {
		return
	}
	// Retreating is local evidence that this bot must stop casting, not evidence
	// that the party target died. Keep the shared lease for the other members;
	// the owner will replace it only after authoritative death evidence.
	b.phase6RotationHoldNpcID = 0
	b.phase6RotationHoldSince = time.Time{}
	b.phase6CombatPlanCache = phase6CombatPlanCache{}
	b.phase6TargetPlanWorldRevision = 0
	b.releasePhase6Engaged()
}

func (b *Bot) phase6SurvivalBlocksCombat(snapshot ServerSnapshot, now time.Time) bool {
	if b == nil || !b.config.CombatShadow || !b.config.CombatCast {
		return false
	}
	// Kẻ tấn công là NGƯỜI CHƠI thì sinh tồn không được khoá đòn đánh.
	//
	// Đây là mặt còn lại của chốt ở beginPhase6SurvivalRetreat. Chốt kia không
	// cho BẮT ĐẦU lui; chốt này lo trường hợp đã lui từ trước rồi mới bị người
	// chơi đánh — nếu không mở, nhân vật vẫn đứng im chịu trận cho tới khi chế
	// độ lui tự kết thúc.
	//
	// Chỉ mở đúng một cửa: RetaliationTarget đã giới hạn mục tiêu về đúng kẻ vừa
	// đánh mình, nên nhân vật không vì thế mà đi gây sự với người khác.
	if b.selfDefense != nil && b.selfDefense.retaliationFresh(now) {
		return false
	}
	if b.phase6Survival.mode != phase6SurvivalNormal {
		return true
	}
	_, hp, known := b.phase6SurvivalLife(snapshot, now)
	return known && hp <= phase6SurvivalRetreatPermille && b.phase6SurvivalCombatContext(now)
}

func (b *Bot) phase6SurvivalCombatContext(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.pkTransportRestricted(now) || b.phase6PriorityCombatOwner(now) ||
		b.phase6FollowerCombatActive(now) || b.phase6EngagedClaimed ||
		b.phase6CombatAttemptPending() || b.phase6RotationHoldNpcID != 0 {
		return true
	}
	if b.selfDefense != nil {
		_, found := b.selfDefense.AttackerNPCID(now)
		return found
	}
	return false
}

// phase6SurvivalLife trả máu của CHÍNH BOT, và chỉ khi con số đó còn MỚI.
//
// Vì sao phải xét tuổi: máu của bot cũng đi theo vòng đồng bộ round-robin như
// mọi npc khác (xem phase6_freshness.go), nên self.LifePermille thường là ảnh
// chụp của 5–10 giây trước. Quyết định bỏ chạy dựa trên con số cũ cho ra đúng
// hai lỗi đã báo:
//
//   - Khinh công trong khi máu chưa hề giảm: con số cũ còn giữ lại đáy máu của
//     một pha giao tranh đã qua từ lâu.
//   - Máu đã đầy rồi mà vẫn còn ở chế độ chạy trốn: con số cũ chưa kịp lên.
//
// Không biết thì nói KHÔNG BIẾT. Nơi gọi đã có nhánh survival_vitals_unknown và
// nhánh đó chỉ chờ thêm một nhịp, rẻ hơn hẳn một cú nhảy sai.
func (b *Bot) phase6SurvivalLife(snapshot ServerSnapshot, now time.Time) (gsworld.Entity, uint16, bool) {
	if b == nil || b.world == nil || !snapshot.Character.LifeStateKnown ||
		snapshot.Character.LifeState != CharacterLifeAlive {
		return gsworld.Entity{}, 0, false
	}
	self, known := b.world.Self()
	if !known || self.Dead || self.Reviving || !self.HasVitals || self.MaxLife == 0 ||
		self.LifePermille > 1000 {
		return gsworld.Entity{}, 0, false
	}
	// Ảnh chụp phải thuộc ĐÚNG thế hệ giao tranh đang chạy.
	//
	// Cùng chốt mà phase6TargetSelectionInput đã áp cho chính self. Thiếu nó thì
	// một ảnh chụp còn sót lại từ trước lần bàn giao GameServer / lần chết / lần
	// vào lại game vẫn được coi là bằng chứng, và nhân vật vừa vào map mới với
	// máu đầy đã bỏ chạy theo đáy máu của phiên trước.
	if self.Generation != snapshot.Character.CombatGeneration {
		return gsworld.Entity{}, 0, false
	}
	// Mẫu máu rơi đúng vào lần đổi trạng thái ngựa thì không đọc được. Gói SAU
	// nó tự gỡ chốt vì số hiệu bản ghi đã khác. Xem notePhase6MountRegime.
	if b.phase6Survival.lifeScaleSkipRevision != 0 {
		if b.phase6Survival.lifeScaleSkipRevision == self.VitalsRevision {
			return gsworld.Entity{}, 0, false
		}
		b.phase6Survival.lifeScaleSkipRevision = 0
	}
	if !b.phase6SurvivalVitalsFresh(self, now) {
		return gsworld.Entity{}, 0, false
	}
	return self, self.LifePermille, true
}

// phase6SurvivalVitalsFresh dùng chính cửa sổ đồng bộ đã đo được cho việc chọn
// mục tiêu, nên nó tự giãn ra khi server tụt FPS thay vì dùng một hằng số đoán.
func (b *Bot) phase6SurvivalVitalsFresh(self gsworld.Entity, now time.Time) bool {
	if self.VitalsObservedAt.IsZero() || now.IsZero() {
		return false
	}
	age := now.Sub(self.VitalsObservedAt)
	if age < 0 {
		return true
	}
	return age <= b.phase6SyncWindow()
}

func (b *Bot) reconcilePhase6Survival(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("survival_snapshot_unavailable")
	}
	b.observePhase6SurvivalEmergency(snapshot, context.Now)
	character := snapshot.Character
	if !character.LifeStateKnown {
		return taskWaitingData("survival_life_unknown")
	}
	if character.LifeState != CharacterLifeAlive || b.lifecycleBlocked {
		return taskNotApplicable("survival_not_alive")
	}
	_, hp, lifeKnown := b.phase6SurvivalLife(snapshot, context.Now)
	if !lifeKnown {
		return taskWaitingData("survival_vitals_unknown")
	}
	runtime := &b.phase6Survival
	period := fmt.Sprintf("survival:%d:%d", character.CombatGeneration, runtime.startedAt.UnixNano())

	// KHINH CÔNG ĐI TRƯỚC BIÊN NHẬN THUỐC.
	//
	// Nhánh biên nhận thuốc từng đứng đầu hàm, nên chừng nào còn một gói thuốc
	// chưa có hồi báo thì nhánh lui chân KHÔNG BAO GIỜ tới lượt. Mà ngưỡng uống
	// thuốc là 900‰ còn ngưỡng bỏ chạy là 300‰, nghĩa là gần như suốt trận đều
	// có một biên nhận đang bay. Kết quả đo được: cả hạm đội chỉ 4 trên 282 nhân
	// vật từng bỏ chạy được một lần.
	//
	// Biên nhận không mất đi khi bị hoãn: medicineItemID vẫn còn, và
	// phase6SurvivalUseTimeout vẫn gặt nó sau 3 giây. Cái đổi ở đây chỉ là THỨ
	// TỰ — đúng thứ tự vận hành yêu cầu: khinh công xong rồi mới uống.
	if runtime.mode == phase6SurvivalRetreating {
		return taskReadyWithLeases("survival_jump_due", []LeaseKind{LeaseAction, LeaseMovement})
	}
	if runtime.medicineItemID != 0 {
		leases := []LeaseKind{LeaseItem}
		if runtime.mode != phase6SurvivalNormal {
			leases = append(leases, LeaseMovement)
		}
		return TaskEvaluation{Status: TaskStatusReady, Priority: phase6SurvivalPriority,
			TriggerReason: "survival_medicine_receipt_reconcile", RequiredLeases: leases,
			PeriodKey: period, PendingOperation: "survival_medicine"}
	}

	if runtime.mode == phase6SurvivalReturning {
		return taskReadyWithLeases("survival_return_due", []LeaseKind{LeaseMovement})
	}
	if runtime.mode == phase6SurvivalRecovering {
		if hp >= phase6SurvivalResumePermille {
			runtime.mode = phase6SurvivalReturning
			return taskReadyWithLeases("survival_return_due", []LeaseKind{LeaseMovement})
		}
		if hp <= phase6SurvivalRetreatPermille && runtime.jumpCount < phase6SurvivalMaxRetreatJump &&
			(runtime.jumpSentAt.IsZero() || !context.Now.Before(runtime.jumpSentAt.Add(phase6SurvivalJumpRetry))) {
			return taskReadyWithLeases("survival_jump_retry_due", []LeaseKind{LeaseAction, LeaseMovement})
		}
		if hp <= phase6SurvivalMedicinePermille && context.Now.After(runtime.medicineCooldownUntil) &&
			!context.Now.Before(runtime.medicineQuarantineUntil) {
			if _, _, found := b.phase6SurvivalMedicine(); found {
				return taskReadyWithLeases("survival_medicine_due",
					[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem})
			}
			if b.phase6SurvivalGrantDue(context.Now) {
				return taskReadyWithLeases("survival_medicine_grant_due",
					[]LeaseKind{LeaseMovement})
			}
		}
		return taskReadyWithLeases("survival_recovering", []LeaseKind{LeaseMovement})
	}

	combatContext := b.phase6SurvivalCombatContext(context.Now)
	if !combatContext {
		return taskNotApplicable("survival_not_needed")
	}
	if hp > phase6SurvivalMedicinePermille {
		if _, _, found := b.phase6SurvivalMedicine(); found {
			return taskNotApplicable("survival_medicine_stocked")
		}
		if b.phase6SurvivalGrantDue(context.Now) {
			return taskReadyWithLeases("survival_medicine_prefetch_due", []LeaseKind{})
		}
		next := runtime.grantRequestedAt.Add(phase6SurvivalGrantCooldown)
		if runtime.grantRetryAt.After(context.Now) && (next.IsZero() || runtime.grantRetryAt.Before(next)) {
			next = runtime.grantRetryAt
		}
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "survival_medicine_prefetch_pending", NextEligibleAt: next, PeriodKey: period}
	}
	if context.Now.Before(runtime.medicineCooldownUntil) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "survival_medicine_floor",
			NextEligibleAt: runtime.medicineCooldownUntil, PeriodKey: period}
	}
	if context.Now.Before(runtime.medicineQuarantineUntil) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "survival_medicine_quarantine",
			NextEligibleAt: runtime.medicineQuarantineUntil, PeriodKey: period}
	}
	if _, _, found := b.phase6SurvivalMedicine(); found {
		return taskReadyWithLeases("survival_medicine_due", []LeaseKind{LeaseAction, LeaseItem})
	}
	if b.phase6SurvivalGrantDue(context.Now) {
		return taskReadyWithLeases("survival_medicine_grant_due", []LeaseKind{})
	}
	next := runtime.grantRequestedAt.Add(phase6SurvivalGrantCooldown)
	if runtime.grantRetryAt.After(context.Now) && (next.IsZero() || runtime.grantRetryAt.Before(next)) {
		next = runtime.grantRetryAt
	}
	return TaskEvaluation{Status: TaskStatusWaitingExternal, TriggerReason: "survival_medicine_grant_pending",
		NextEligibleAt: next, PeriodKey: period}
}

func (b *Bot) stepPhase6Survival(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "survival_snapshot_unavailable"}
	}
	b.observePhase6SurvivalEmergency(snapshot, context.Now)
	self, hp, lifeKnown := b.phase6SurvivalLife(snapshot, context.Now)
	if !lifeKnown {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "survival_vitals_unknown"}
	}
	runtime := &b.phase6Survival
	// Cùng thứ tự với reconcilePhase6Survival: khinh công trước, thuốc sau.
	if runtime.mode == phase6SurvivalRetreating || runtime.mode == phase6SurvivalRecovering &&
		hp <= phase6SurvivalRetreatPermille && runtime.jumpCount < phase6SurvivalMaxRetreatJump &&
		(runtime.jumpSentAt.IsZero() || !context.Now.Before(runtime.jumpSentAt.Add(phase6SurvivalJumpRetry))) {
		return b.stepPhase6SurvivalJump(snapshot, self, context.Now)
	}
	if runtime.medicineItemID != 0 {
		return b.stepPhase6SurvivalMedicineReceipt(context.Now)
	}
	if runtime.mode == phase6SurvivalReturning || hp >= phase6SurvivalResumePermille &&
		runtime.mode != phase6SurvivalNormal {
		runtime.mode = phase6SurvivalReturning
		return b.stepPhase6SurvivalReturn(snapshot, self, context.Now)
	}
	if hp <= phase6SurvivalMedicinePermille && !context.Now.Before(runtime.medicineCooldownUntil) &&
		!context.Now.Before(runtime.medicineQuarantineUntil) {
		if _, _, found := b.phase6SurvivalMedicine(); found {
			return b.stepPhase6SurvivalUseMedicine(context.Now)
		}
		if b.phase6SurvivalGrantDue(context.Now) {
			return b.stepPhase6SurvivalGrantMedicine(context.Now)
		}
	}
	if runtime.mode == phase6SurvivalNormal && b.phase6SurvivalCombatContext(context.Now) {
		if _, _, found := b.phase6SurvivalMedicine(); !found && b.phase6SurvivalGrantDue(context.Now) {
			return b.stepPhase6SurvivalGrantMedicine(context.Now)
		}
	}
	if runtime.mode == phase6SurvivalRecovering {
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "survival_waiting_recovery", NextEligibleAt: context.Now.Add(taskPollInterval),
			PendingOperation: "survival_recovery", RetainLeases: []LeaseKind{LeaseMovement}}
	}
	return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "survival_not_needed"}
}

func (b *Bot) stepPhase6SurvivalMedicineReceipt(now time.Time) TaskStepResult {
	runtime := &b.phase6Survival
	retained := []LeaseKind{}
	if runtime.mode != phase6SurvivalNormal {
		retained = append(retained, LeaseMovement)
	}
	if runtime.medicineResultSeen {
		accepted := runtime.medicineAccepted && !runtime.medicineResultConflict && !runtime.medicineMalformed
		itemID := runtime.medicineItemID
		malformed := runtime.medicineMalformed
		conflict := runtime.medicineResultConflict
		runtime.clearMedicineFlight()
		if accepted {
			runtime.medicineCooldownUntil = now.Add(phase6SurvivalUseFloor)
			if b.log != nil {
				b.log.Event("COMBAT_SURVIVAL_MEDICINE_RESULT", "item_id", itemID,
					"accepted", true, "outbound", true)
			}
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "survival_medicine_accepted", NextEligibleAt: runtime.medicineCooldownUntil,
				RetainLeases: retained, Result: "authoritative_receipt"}
		}
		runtime.medicineQuarantineUntil = now.Add(phase6SurvivalUseQuarantine)
		if b.log != nil {
			b.log.Error("COMBAT_SURVIVAL_MEDICINE_RESULT", "item_id", itemID,
				"accepted", false, "malformed", malformed,
				"conflict", conflict, "outbound", true)
		}
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "survival_medicine_rejected", NextEligibleAt: runtime.medicineQuarantineUntil,
			RetainLeases: retained, Result: "authoritative_rejection"}
	}
	if !runtime.medicineDeadline.IsZero() && !now.Before(runtime.medicineDeadline) {
		itemID := runtime.medicineItemID
		runtime.clearMedicineFlight()
		runtime.medicineQuarantineUntil = now.Add(phase6SurvivalUseQuarantine)
		if b.log != nil {
			b.log.Error("COMBAT_SURVIVAL_MEDICINE_TIMEOUT", "item_id", itemID,
				"quarantine_ms", phase6SurvivalUseQuarantine.Milliseconds(), "outbound", true)
		}
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "survival_medicine_timeout", NextEligibleAt: runtime.medicineQuarantineUntil,
			RetainLeases: retained, Result: "timeout_not_success"}
	}
	retained = append([]LeaseKind{LeaseItem}, retained...)
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "survival_medicine_receipt_pending", NextEligibleAt: now.Add(taskPollInterval),
		PendingOperation: "survival_medicine", RetainLeases: retained}
}

func (b *Bot) stepPhase6SurvivalUseMedicine(now time.Time) TaskStepResult {
	item, revision, found := b.phase6SurvivalMedicine()
	if !found {
		return TaskStepResult{Status: TaskStatusReady,
			TriggerReason: "survival_medicine_moved", Result: "refind_before_write"}
	}
	current, currentFound := b.inventory.FindID(item.ID)
	if !currentFound || current.Template != item.Template || !gsitem.IsBagRoom(current.Room) ||
		b.inventory.Revision() != revision {
		return TaskStepResult{Status: TaskStatusReady,
			TriggerReason: "survival_medicine_moved", Result: "refind_before_write"}
	}
	runtime := &b.phase6Survival
	if b.send == nil {
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "survival_medicine_sender_unavailable"}
	}
	runtime.beginMedicineFlight(current, now)
	err := b.send.Send(gsitem.BuildUseItem(current.Room, current.X, current.Y))
	if err != nil {
		if SendThrottled(err) {
			runtime.clearMedicineFlight()
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "survival_medicine_send_throttled", NextEligibleAt: b.phase6ThrottleRetryAt(now),
				Result: "not_sent_retry"}
		}
		// A transport error after the write boundary is ambiguous. Keep the item
		// fenced until the native receipt deadline; never resend immediately.
		if b.log != nil {
			b.log.Error("COMBAT_SURVIVAL_MEDICINE_SEND_UNCERTAIN", "item_id", current.ID,
				"error", err, "outbound", true)
		}
	}
	retained := []LeaseKind{LeaseItem}
	if runtime.mode != phase6SurvivalNormal {
		retained = append(retained, LeaseMovement)
	}
	if err == nil && b.log != nil {
		b.log.Event("COMBAT_SURVIVAL_MEDICINE_SENT", "item_id", current.ID,
			"template", fmt.Sprintf("%d/%d/%d/%d", current.Template.Genre, current.Template.Detail,
				current.Template.Particular, current.Template.Level),
			"life_threshold_permille", phase6SurvivalMedicinePermille, "outbound", true)
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "survival_medicine_sent", NextEligibleAt: now.Add(taskPollInterval),
		PendingOperation: "survival_medicine", RetainLeases: retained, Result: "outbound_pending"}
}

func (b *Bot) stepPhase6SurvivalGrantMedicine(now time.Time) TaskStepResult {
	runtime := &b.phase6Survival
	if b.granter == nil {
		runtime.grantRetryAt = now.Add(phase6SurvivalGrantRetry)
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "survival_medicine_granter_unavailable", NextEligibleAt: runtime.grantRetryAt,
			RetainLeases: b.phase6SurvivalMovementLease()}
	}
	medicine, known := b.phase6SurvivalGrantTemplate()
	if !known {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "survival_medicine_level_unknown",
			RetainLeases:  b.phase6SurvivalMovementLease()}
	}
	template := grantqueue.Template{
		Genre: int(medicine.Genre), Detail: int(medicine.Detail),
		Particular: int(medicine.Particular), Level: int(medicine.Level),
	}
	requestID, err := b.granter.RequestItem(b.role, template, 5, now)
	if err != nil {
		runtime.grantRetryAt = now.Add(phase6SurvivalGrantRetry)
		if b.log != nil {
			b.log.Error("COMBAT_SURVIVAL_MEDICINE_GRANT_FAIL", "error", err)
		}
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "survival_medicine_grant_failed", NextEligibleAt: runtime.grantRetryAt,
			RetainLeases: b.phase6SurvivalMovementLease()}
	}
	runtime.grantRequestID = requestID
	runtime.grantRequestedAt = now
	runtime.grantRetryAt = time.Time{}
	if b.log != nil {
		b.log.Event("COMBAT_SURVIVAL_MEDICINE_GRANT_REQUESTED", "request", requestID,
			"item", template.String(), "count", 5, "outbound", false)
	}
	return TaskStepResult{Status: TaskStatusWaitingExternal,
		TriggerReason:  "survival_medicine_grant_pending",
		NextEligibleAt: now.Add(taskPollInterval), PendingOperation: "survival_medicine_grant",
		RetainLeases: b.phase6SurvivalMovementLease()}
}

func (b *Bot) stepPhase6SurvivalJump(snapshot ServerSnapshot, self gsworld.Entity, now time.Time) TaskStepResult {
	target, threatID, ok := b.phase6SurvivalJumpTarget(snapshot, self, now)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "survival_jump_target_unavailable", RetainLeases: []LeaseKind{LeaseMovement}}
	}
	// Khinh công là hành động DƯỚI ĐẤT.
	//
	// Bảng kỹ năng gốc đặt HorseLimit = 1 cho "Khinh công" (kỹ năng 10), tức chỉ
	// dùng được khi KHÔNG cưỡi ngựa (knpcskill.cpp:1613). Và trên lưng ngựa thì
	// không cần: tốc chạy của ngựa đã hơn hẳn một cú nhảy 820 MPS mỗi 1,2 giây.
	// Yêu cầu vận hành ở mục 5 nói đúng chỗ này — trên ngựa thì PHI ĐI.
	if !snapshot.Character.MountedKnown {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "survival_mount_snapshot_unknown", BlockReason: "mounted_state_unconfirmed",
			NextEligibleAt: now.Add(taskPollInterval), RetainLeases: []LeaseKind{LeaseMovement}}
	}
	if snapshot.Character.Mounted {
		return b.stepPhase6SurvivalRunAway(self, target, threatID, now)
	}
	if b.mover != nil {
		b.mover.Stop(now, "survival_jump")
	}
	if b.send == nil {
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "survival_jump_sender_unavailable", RetainLeases: []LeaseKind{LeaseMovement}}
	}
	if err := b.send.Send(gsmove.BuildJump(target.X, target.Y)); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "survival_jump_send_throttled", NextEligibleAt: b.phase6ThrottleRetryAt(now),
				RetainLeases: []LeaseKind{LeaseMovement}, Result: "not_sent_retry"}
		}
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "survival_jump_send_failed", BlockReason: err.Error(),
			NextEligibleAt: now.Add(phase6SurvivalJumpRetry), RetainLeases: []LeaseKind{LeaseMovement}}
	}
	runtime := &b.phase6Survival
	runtime.mode = phase6SurvivalRecovering
	runtime.jumpFrom = mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	runtime.jumpTarget = target
	runtime.jumpSentAt = now
	runtime.jumpCount++
	b.invalidatePhase6SurvivalCombat(now)
	if b.log != nil {
		b.log.Event("COMBAT_SURVIVAL_JUMP", "threat_npc_id", threatID,
			"from_x", self.Position.X, "from_y", self.Position.Y,
			"to_x", target.X, "to_y", target.Y, "jump", runtime.jumpCount,
			"attack_blocked", true, "aura_released", false, "outbound", true)
	}
	return TaskStepResult{Status: TaskStatusWaitingSnapshot,
		TriggerReason: "survival_jump_sent", NextEligibleAt: now.Add(phase6SurvivalJumpSettle),
		PendingOperation: "survival_jump", RetainLeases: []LeaseKind{LeaseMovement},
		Result: "outbound_pending"}
}

// stepPhase6SurvivalRunAway là bản trên lưng ngựa của cú lui: chạy thẳng tới
// điểm thoát bằng Mover và GIỮ NGỰA, không gửi gói nhảy.
//
// Dùng lại nguyên bộ đếm jumpCount/jumpSentAt của nhánh nhảy để trần
// phase6SurvivalMaxRetreatJump và nhịp thử lại vẫn có hiệu lực y hệt, và để
// stepPhase6SurvivalReturn vẫn đòi được một ảnh chụp vị trí CHỤP SAU cú lui.
func (b *Bot) stepPhase6SurvivalRunAway(self gsworld.Entity, target mapdata.Point,
	threatID uint32, now time.Time) TaskStepResult {

	if b.mover == nil {
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "survival_run_mover_unavailable", RetainLeases: []LeaseKind{LeaseMovement}}
	}
	runtime := &b.phase6Survival
	if b.mover.Busy() {
		if goal, known := b.mover.Goal(); known &&
			mapdata.Distance(goal, target) <= float64(phase6SurvivalReturnRadius) {
			b.mover.Tick(now)
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "survival_run_pending", NextEligibleAt: now.Add(taskPollInterval),
				PendingOperation: "survival_run", RetainLeases: []LeaseKind{LeaseMovement}}
		}
		b.mover.Stop(now, "survival_run_retarget")
	}
	if !b.mover.GoToMounted(now, target, true) {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "survival_run_refused", BlockReason: "route_unavailable",
			NextEligibleAt: now.Add(phase6SurvivalJumpRetry), RetainLeases: []LeaseKind{LeaseMovement}}
	}
	runtime.mode = phase6SurvivalRecovering
	runtime.jumpFrom = mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	runtime.jumpTarget = target
	runtime.jumpSentAt = now
	runtime.jumpCount++
	b.invalidatePhase6SurvivalCombat(now)
	if b.log != nil {
		b.log.Event("COMBAT_SURVIVAL_RUN", "threat_npc_id", threatID,
			"from_x", self.Position.X, "from_y", self.Position.Y,
			"to_x", target.X, "to_y", target.Y, "jump", runtime.jumpCount,
			"mounted", true, "attack_blocked", true, "outbound", true)
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "survival_run_sent", NextEligibleAt: now.Add(taskPollInterval),
		PendingOperation: "survival_run", RetainLeases: []LeaseKind{LeaseMovement},
		Result: "outbound_pending"}
}

func (b *Bot) stepPhase6SurvivalReturn(snapshot ServerSnapshot, self gsworld.Entity, now time.Time) TaskStepResult {
	runtime := &b.phase6Survival
	target := runtime.returnPoint
	if formation, ok := b.phase6SurvivalFormationPoint(snapshot); ok {
		target = formation
		runtime.returnPoint = formation
		runtime.returnSet = true
	}
	if !runtime.returnSet {
		runtime.mode = phase6SurvivalNormal
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "survival_return_anchor_unavailable", NextEligibleAt: now.Add(taskPollInterval)}
	}
	// CHỈ được kết luận "đã về tới nơi" bằng một ảnh chụp vị trí CHỤP SAU cú
	// nhảy.
	//
	// Khinh công dịch chuyển nhân vật tức thì, nhưng vị trí trong bộ nhớ bot chỉ
	// được làm mới theo vòng round-robin 5–10 giây một lần. Ngay sau khi nhảy,
	// self.Position vẫn còn là CHỖ CŨ — mà chỗ cũ chính là điểm cần quay về, nên
	// phép so khoảng cách dưới đây khớp ngay và bot tuyên bố "đã về đội hình"
	// trong khi nó vừa nhảy đi mất.
	//
	// Đo trên log 25/08/2026, nhân vật ĐinhLinhLâm (char 7e1712b56767):
	//   23:43:01.843  survival_jump_sent, next_eligible_at=23:43:02.537
	//   23:43:02.065  snapshot_revision_wake  (sớm hơn hạn 472 ms)
	//   23:43:02.065  survival_returned result=formation_restored
	// Tức chỉ 222 ms sau khi nhảy đã báo về tới nơi. Đúng báo cáo "khinh công
	// xong đầy máu rồi mà không quay lại vị trí".
	//
	// Hạn next_eligible_at không đủ để chặn: snapshot_revision_wake đánh thức
	// tác vụ sớm hơn hạn. Bằng chứng phải là TUỔI CỦA DỮ LIỆU, không phải một
	// cái đồng hồ — xem bài học "cổng đo bằng đồng hồ luôn thủng".
	positionAfterJump := runtime.jumpSentAt.IsZero() ||
		self.PositionObservedAt.After(runtime.jumpSentAt)
	if !positionAfterJump {
		return TaskStepResult{Status: TaskStatusWaitingSnapshot,
			TriggerReason: "survival_return_position_stale", NextEligibleAt: now.Add(taskPollInterval),
			BlockReason: "position_observed_before_jump", PendingOperation: "survival_return",
			RetainLeases: []LeaseKind{LeaseMovement}}
	}
	if phase6DistanceSquared(self.Position, gsworld.Position{X: target.X, Y: target.Y}) <=
		uint64(phase6SurvivalReturnRadius*phase6SurvivalReturnRadius) {
		runtime.finishReturn()
		if b.log != nil {
			b.log.Event("COMBAT_SURVIVAL_RETURNED", "x", self.Position.X, "y", self.Position.Y,
				"aura_released", false, "outbound", false)
		}
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "survival_returned", NextEligibleAt: now.Add(taskPollInterval), Result: "formation_restored"}
	}
	if b.mover == nil {
		return TaskStepResult{Status: TaskStatusFailedSafe,
			TriggerReason: "survival_return_mover_unavailable"}
	}
	if b.mover.Busy() {
		if goal, known := b.mover.Goal(); known && mapdata.Distance(goal, target) > float64(phase6SurvivalReturnRadius) {
			b.mover.Stop(now, "survival_return_anchor_moved")
		} else {
			b.mover.Tick(now)
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "survival_return_pending", NextEligibleAt: now.Add(300 * time.Millisecond),
				PendingOperation: "survival_return", RetainLeases: []LeaseKind{LeaseMovement}}
		}
	}
	if !b.mover.GoTo(now, target, true) {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "survival_return_refused", BlockReason: "route_unavailable",
			NextEligibleAt: now.Add(taskPollInterval), RetainLeases: []LeaseKind{LeaseMovement}}
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "survival_return_pending", NextEligibleAt: now.Add(300 * time.Millisecond),
		PendingOperation: "survival_return", RetainLeases: []LeaseKind{LeaseMovement}}
}

func (b *Bot) phase6SurvivalMedicine() (gsitem.Item, uint64, bool) {
	if b == nil || b.inventory == nil {
		return gsitem.Item{}, 0, false
	}
	items, revision := b.inventory.SnapshotWithRevision()
	for _, template := range b.phase6SurvivalMedicineTemplates() {
		for _, item := range items {
			if item.Template == template && gsitem.IsBagRoom(item.Room) &&
				(!item.HasSyncFields(gsitem.SyncCount) || item.Count > 0) {
				return item, revision, true
			}
		}
	}
	return gsitem.Item{}, revision, false
}

func (b *Bot) phase6SurvivalMedicineTemplates() []gsitem.Template {
	if b == nil || b.character == nil {
		return nil
	}
	state := b.character.State()
	if !state.HasLevel {
		return nil
	}
	tier := phase6SurvivalMedicineTier(state.Level)
	templates := make([]gsitem.Template, 0, int(tier)*2+1)
	for level := int(tier); level >= 1; level-- {
		medicineLevel := uint8(level)
		templates = append(templates,
			gsitem.Template{Genre: 17, Detail: 1, Particular: 1, Level: medicineLevel})
		// This alternate level-90 medicine is present in the current GS table
		// and was one of the valid fallbacks in the old client auto.
		if medicineLevel == 5 {
			templates = append(templates,
				gsitem.Template{Genre: 17, Detail: 20000, Particular: 1, Level: 5})
		}
		templates = append(templates,
			gsitem.Template{Genre: 17, Detail: 3, Particular: 1, Level: medicineLevel})
	}
	return templates
}

func (b *Bot) phase6SurvivalGrantTemplate() (gsitem.Template, bool) {
	if b == nil || b.character == nil {
		return gsitem.Template{}, false
	}
	state := b.character.State()
	if !state.HasLevel {
		return gsitem.Template{}, false
	}
	return gsitem.Template{
		Genre: 17, Detail: 1, Particular: 1,
		Level: phase6SurvivalMedicineTier(state.Level),
	}, true
}

func phase6SurvivalMedicineTier(characterLevel byte) uint8 {
	switch {
	case characterLevel >= 100:
		return 6
	case characterLevel >= 90:
		return 5
	case characterLevel >= 70:
		return 4
	case characterLevel >= 50:
		return 3
	case characterLevel >= 30:
		return 2
	default:
		return 1
	}
}

func (b *Bot) phase6SurvivalGrantDue(now time.Time) bool {
	runtime := &b.phase6Survival
	if b.granter == nil || now.Before(runtime.grantRetryAt) {
		return false
	}
	if _, known := b.phase6SurvivalGrantTemplate(); !known {
		return false
	}
	return runtime.grantRequestedAt.IsZero() ||
		!now.Before(runtime.grantRequestedAt.Add(phase6SurvivalGrantCooldown))
}

func (b *Bot) phase6SurvivalMovementLease() []LeaseKind {
	if b != nil && b.phase6Survival.mode != phase6SurvivalNormal {
		return []LeaseKind{LeaseMovement}
	}
	return nil
}

func (b *Bot) phase6SurvivalFormationPoint(snapshot ServerSnapshot) (mapdata.Point, bool) {
	if b == nil || b.world == nil || !snapshot.Organization.Team.InTeam ||
		snapshot.Organization.Team.LeaderID == 0 {
		return mapdata.Point{}, false
	}
	self, selfKnown := b.world.Self()
	if !selfKnown || self.PlayerID == 0 || self.PlayerID == snapshot.Organization.Team.LeaderID {
		return mapdata.Point{}, false
	}
	leader, known := b.world.EntityByPlayerID(snapshot.Organization.Team.LeaderID)
	if !known || leader.Dead || leader.Reviving || leader.HasVitals && leader.CurrentLife == 0 {
		return mapdata.Point{}, false
	}
	forwardX, forwardY := float64(leader.DeltaX), float64(leader.DeltaY)
	if forwardX == 0 && forwardY == 0 {
		forwardX = float64(leader.Position.X - self.Position.X)
		forwardY = float64(leader.Position.Y - self.Position.Y)
	}
	distance := b.config.FollowDistance
	if distance <= 0 {
		distance = 180
	}
	spacing := b.config.FollowSpacing
	if spacing <= 0 {
		spacing = 120
	}
	point := partyFormationPoint(
		mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}, forwardX, forwardY,
		b.config.TeamPosition, distance, spacing,
		snapshot.Character.Faction == formationTankerFaction,
	)
	if b.follower != nil {
		point = b.follower.formationPointAtDistance(
			mapdata.Point{X: self.Position.X, Y: self.Position.Y},
			mapdata.Point{X: leader.Position.X, Y: leader.Position.Y},
			mapdata.Point{X: int32(leader.DeltaX), Y: int32(leader.DeltaY)},
			mapdata.Point{}, leader.Moving(), distance, snapshot.Character.Faction)
	}
	return point, true
}

func (b *Bot) phase6SurvivalJumpTarget(snapshot ServerSnapshot, self gsworld.Entity,
	now time.Time) (mapdata.Point, uint32, bool) {
	threat, threatKnown := b.phase6SurvivalThreat(snapshot, self, now)
	awayX, awayY := 0.0, 0.0
	threatID := uint32(0)
	if threatKnown {
		awayX = float64(self.Position.X - threat.Position.X)
		awayY = float64(self.Position.Y - threat.Position.Y)
		threatID = threat.ID
	}
	if awayX == 0 && awayY == 0 {
		angle := float64(phase6StableRoleHash(b.role)%360) * math.Pi / 180
		awayX, awayY = math.Cos(angle), math.Sin(angle)
	}
	awayX, awayY = normalizedFormationHeading(awayX, awayY)
	angles := [...]float64{0, 0.35, -0.35, 0.70, -0.70}
	mapID := snapshot.Character.MapID
	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	for _, angle := range angles {
		cosine, sine := math.Cos(angle), math.Sin(angle)
		directionX := awayX*cosine - awayY*sine
		directionY := awayX*sine + awayY*cosine
		candidate := mapdata.Point{
			X: self.Position.X + int32(math.Round(directionX*phase6SurvivalJumpDistance)),
			Y: self.Position.Y + int32(math.Round(directionY*phase6SurvivalJumpDistance)),
		}
		if b.mover != nil && b.mover.router != nil {
			if fixed, ok := b.mover.router.NearestWalkable(mapID, candidate); ok {
				candidate = fixed
			}
		}
		if mapdata.Distance(from, candidate) >= phase6SurvivalJumpDistance*0.45 {
			return candidate, threatID, true
		}
	}
	return mapdata.Point{}, threatID, false
}

func (b *Bot) phase6SurvivalThreat(snapshot ServerSnapshot, self gsworld.Entity,
	now time.Time) (gsworld.Entity, bool) {
	if b == nil || b.world == nil {
		return gsworld.Entity{}, false
	}
	ids := [...]uint32{0, b.phase6RotationHoldNpcID, b.phase6LeaderHitNpcID}
	if b.selfDefense != nil {
		ids[0], _ = b.selfDefense.AttackerNPCID(now)
	}
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if entity, known := b.world.Entity(id); known && entity.RegionVisible && !entity.Dead &&
			(!entity.HasVitals || entity.CurrentLife > 0) {
			return entity, true
		}
	}
	nearby := b.world.NearbyEntities(gsworld.NearbyEntityQuery{
		Anchor: self.Position, Radius: phase6SurvivalThreatRadius, Limit: phase6SurvivalThreatScanCap,
		Generation: snapshot.Character.CombatGeneration,
	})
	for _, entity := range nearby {
		if entity.ID == self.ID || entity.Dead || entity.Reviving ||
			entity.HasVitals && entity.CurrentLife == 0 || b.phase6PartyMemberNpcID(entity.ID) {
			continue
		}
		if self.HasCurrentCamp && entity.HasCurrentCamp {
			hostile, known := phase6CurrentCampHostility(self.CurrentCamp, entity.CurrentCamp)
			if known && hostile {
				return entity, true
			}
		}
	}
	return gsworld.Entity{}, false
}

func phase6StableRoleHash(role string) uint64 {
	hash := uint64(14695981039346656037)
	for index := 0; index < len(role); index++ {
		hash ^= uint64(role[index])
		hash *= 1099511628211
	}
	return hash
}

func (runtime *phase6SurvivalRuntime) beginMedicineFlight(item gsitem.Item, now time.Time) {
	runtime.medicineItemID = item.ID
	runtime.medicineTemplate = item.Template
	runtime.medicineSentAt = now
	runtime.medicineDeadline = now.Add(phase6SurvivalUseTimeout)
	runtime.medicineResultSeen = false
	runtime.medicineAccepted = false
	runtime.medicineResultConflict = false
	runtime.medicineMalformed = false
}

func (runtime *phase6SurvivalRuntime) clearMedicineFlight() {
	runtime.medicineItemID = 0
	runtime.medicineTemplate = gsitem.Template{}
	runtime.medicineSentAt = time.Time{}
	runtime.medicineDeadline = time.Time{}
	runtime.medicineResultSeen = false
	runtime.medicineAccepted = false
	runtime.medicineResultConflict = false
	runtime.medicineMalformed = false
}

func (runtime *phase6SurvivalRuntime) resetActive() {
	runtime.mode = phase6SurvivalNormal
	runtime.startedAt = time.Time{}
	runtime.returnPoint = mapdata.Point{}
	runtime.returnSet = false
	runtime.jumpFrom = mapdata.Point{}
	runtime.jumpTarget = mapdata.Point{}
	runtime.jumpSentAt = time.Time{}
	runtime.jumpCount = 0
	runtime.clearLifeSamples()
	runtime.clearMedicineFlight()
}

func (runtime *phase6SurvivalRuntime) finishReturn() {
	runtime.mode = phase6SurvivalNormal
	runtime.startedAt = time.Time{}
	runtime.returnPoint = mapdata.Point{}
	runtime.returnSet = false
	runtime.jumpFrom = mapdata.Point{}
	runtime.jumpTarget = mapdata.Point{}
	runtime.jumpSentAt = time.Time{}
	runtime.jumpCount = 0
	runtime.clearLifeSamples()
}

func (b *Bot) handlePhase6SurvivalPacket(packet gsprotocol.Packet, now time.Time) bool {
	if b == nil || packet.Protocol != gsitem.ProtocolUseResult || b.phase6Survival.medicineItemID == 0 {
		return false
	}
	runtime := &b.phase6Survival
	if len(packet.Payload) != 6 || packet.Payload[0] != gsitem.ProtocolUseResult {
		runtime.medicineMalformed = true
		runtime.medicineResultSeen = true
		runtime.medicineDeadline = now
		return true
	}
	itemID := gsprotocol.U32(packet.Payload, 1)
	if itemID != runtime.medicineItemID {
		return false
	}
	accepted := packet.Payload[5] != 0
	if runtime.medicineResultSeen && runtime.medicineAccepted != accepted {
		runtime.medicineResultConflict = true
	}
	runtime.medicineResultSeen = true
	runtime.medicineAccepted = accepted
	return true
}
