package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gspk"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

// Phản kháng tại chỗ khi bị người chơi khác đánh.
//
// Vì sao phải có, tách khỏi selfDefenseController sẵn có: cơ chế cũ là một cuộc
// điều động TOÀN HẠM ĐỘI. Nó chỉ chạy khi có một adminqueue.DefenseIncident đang
// hiệu lực, mà sự vụ đó chỉ được đăng khi selfDefenseTriggerEligible trả true —
// và điều kiện của hàm đó là nhân vật ĐANG CÓ mục tiêu quái tươi trên tuyến
// luyện cấp. Một nhân vật đứng im tại toạ độ phù đến thì không có mục tiêu nào,
// nên không sự vụ nào được đăng, nên không ai đánh trả.
//
// Đo trên log 24/08/2026: 221 lượt SELF_DEFENSE vào NOT_APPLICABLE với
// block_reason=no_active_defense_incident, 0 lượt vào RUNNING, và cả 41 sự kiện
// SELF_DEFENSE_PK_MODE đều là mode=0 — tức toàn hạm đội đứng ở chế độ Hoà Bình,
// trạng thái mà server KHÔNG cho phép đánh người. Dù có chọn được mục tiêu thì
// gói chiêu thức cũng bị chặn.
//
// Đường này là NỬA ĐẦU của cơ chế phản kháng: PT bị đánh tự chuyển sang PK bang
// hội rồi đánh trả ngay tại chỗ, không
// chờ cầu nối ops và không chiếm bộ lập lịch.
//
// Nửa sau — gọi các PT ĐANG RẢNH trong cùng bang lên đánh cùng — vẫn do
// selfDefenseController và adminqueue.DefenseIncident lo: publishSelfDefenseIncident
// đăng sự vụ, các bot cùng TongID nhận, chuyển chế độ PK, chạy tới toạ độ rồi
// đánh. Hai nửa chạy song song vì chúng có nhịp khác nhau: nửa đầu tính bằng
// giây, nửa sau phải qua hàng đợi dùng chung nên tính bằng chục giây.

const (
	// selfDefenseRetaliationWindow là hạn của một lượt đánh trả, tính từ đòn
	// CUỐI CÙNG nhận được. Mỗi đòn mới đẩy hạn ra tiếp, nên đánh dai thì bot
	// đánh trả dai; kẻ tấn công bỏ đi thì bot về Hoà Bình sau đúng một cửa sổ.
	selfDefenseRetaliationWindow = 45 * time.Second

	// selfDefenseRetaliationPKAttempts là trần số lần gửi gói đổi chế độ PK cho
	// một lượt đánh trả. Có trần để một server từ chối đổi chế độ không biến
	// thành vòng gửi gói vô hạn.
	selfDefenseRetaliationPKAttempts = 3

	// selfDefensePKRestoreBaseGap / selfDefensePKRestoreMaxGap là nhịp lùi của
	// việc TRẢ CHẾ ĐỘ PK VỀ LUYỆN CÔNG. Xem pkRestoreDue.
	//
	// Mốc gốc 20 giây: server bắt giữ chế độ hiện tại 180 giây
	// (PKStateChangeLimitTime, kplayerpksetting.cpp:56) nên lần thử đầu sau
	// cửa sổ đánh trả 45 giây thường còn sớm; nhân đôi tới trần 2 phút là đủ
	// thưa để không tốn gói mà vẫn bắt được đúng lúc server chịu nhận.
	selfDefensePKRestoreBaseGap = 20 * time.Second
	selfDefensePKRestoreMaxGap  = 2 * time.Minute
)

type selfDefenseRetaliation struct {
	attackerNpcID    uint32
	attackerPlayerID uint32
	mapTemplateID    int32
	lastHitAt        time.Time
	pkSendAttempts   int
	pkAckDeadline    time.Time
	pkWantState      uint8
	releasing        bool
	releaseAttempts  int
	announced        bool

	// fightStateArmed là dedup một-lượt: true khi bridge fight-state ĐÃ được
	// gửi bật cho lượt đánh trả này (hoặc Go tự đọc được server đã bật sẵn).
	// Mỗi lượt chỉ được TỐI ĐA một gói BẬT và một gói TẮT — không có vòng gửi
	// lại, nên kể cả 300 bot bị đánh cùng lúc thì tổng số scriptcall vẫn bằng
	// số bot, và fightStateSendGate còn nhường nhau từng gói.
	fightStateArmed bool

	// pendingNpcID là kẻ vừa nhắm chiêu vào bot hoặc đồng đội mà ảnh chụp thế
	// giới CHƯA ĐỊNH DANH được. Xem notePendingAttack.
	pendingNpcID uint32
	pendingAt    time.Time
	pendingMapID int32

	// identityProven ghi rằng "kẻ bắn là người chơi" đã được chứng minh bằng
	// CHÍNH CHIÊU THỨC nó dùng (FactionLimit khác 0 — xem phase6PlayerOnlySkill),
	// chứ không phải bằng Entity.Kind trong ảnh chụp thế giới. Cần cờ này vì
	// Kind chỉ tới theo gói toàn trạng của region, muộn hơn gói chiêu.
	identityProven bool
}

// noteLocalAttack ghi nhận một đòn thù địch nhắm vào chính mình hoặc đồng đội.
//
// Gọi từ observePhase6PartyAttacker, tức trên đường quan sát gói, nên chỉ ghi
// trạng thái chứ TUYỆT ĐỐI không gửi gói: mọi gói đi ra phải qua bước task để
// còn chịu governor.
// identityProven: true khi danh tính "người chơi" đã được chứng minh bằng chiêu
// thức (FactionLimit) chứ không bằng Entity.Kind. Xem identityProven trong
// selfDefenseRetaliation.
func (d *selfDefenseController) noteLocalAttack(attackerNpcID, attackerPlayerID uint32,
	now time.Time, identityProven bool) {

	// attackerPlayerID ĐƯỢC PHÉP bằng 0.
	//
	// Danh tính để đánh trả là attackerNpcID — gói 93/133 luôn mang nó, và đó
	// cũng chính là thứ bộ chọn mục tiêu cần. PlayerID chỉ là dữ liệu bổ trợ:
	// bot học được nó từ một số gói nhất định, nên một người chơi mới bước vào
	// vùng đồng bộ hoàn toàn có thể mang PlayerID = 0 trong ảnh chụp thế giới
	// (xem playerid-cua-chinh-bot-co-the-bang-0). Bản cũ đòi PlayerID khác 0
	// nên đúng những kẻ tấn công vừa xuất hiện — tức gần như mọi vụ PK bất ngờ —
	// đều bị bỏ qua lặng lẽ.
	//
	// Hàng rào danh tính không hề nới: nơi gọi đã chốt Kind == 1 (người chơi) và
	// không thuộc tổ đội mình, còn RetaliationTarget vẫn khoá đúng một npc id.
	if d == nil || d.bot == nil || attackerNpcID == 0 || now.IsZero() {
		return
	}
	if !d.bot.config.CombatShadow || !d.bot.config.CombatCast {
		return
	}
	mapID := int32(0)
	if d.bot.world != nil {
		mapID = d.bot.world.MapTemplateID()
	}
	if mapID <= 0 {
		return
	}
	changed := d.retaliation.attackerNpcID != attackerNpcID
	d.retaliation.attackerNpcID = attackerNpcID
	d.retaliation.attackerPlayerID = attackerPlayerID
	d.retaliation.mapTemplateID = mapID
	d.retaliation.lastHitAt = now
	d.retaliation.releasing = false
	d.retaliation.releaseAttempts = 0
	d.retaliation.identityProven = d.retaliation.identityProven && !changed || identityProven
	if changed {
		d.retaliation.pkSendAttempts = 0
		d.retaliation.pkAckDeadline = time.Time{}
		d.retaliation.pkWantState = 0
		d.retaliation.announced = false
		// [FLOW_LOG 2026-09-05] Kẻ tấn công MỚI nhắm vào bot/đồng đội PT: log
		// kèm bối cảnh PT để debug chuỗi tự vệ.
		d.bot.flowLogSelfDefenseAttacked(attackerNpcID, attackerPlayerID, mapID, identityProven, now)
	}
	if d.bot.scheduler != nil {
		d.bot.scheduler.RearmTask(TaskIDSelfDefense, "self_defense_local_attack")
	}
}

// notePendingAttack ghi một kẻ tấn công mà thế giới CHƯA ĐỊNH DANH, rồi xin
// server gửi ảnh chụp đầy đủ của nó.
//
// VÌ SAO PHẢI CÓ BƯỚC CHỜ NÀY, THAY VÌ BỎ QUA HOẶC ARM NGAY.
//
// Danh tính "người chơi hay quái" nằm ở Entity.Kind, mà Kind CHỈ được đặt bởi
// gói 78 (gsworld.applyNpcSync). Gói 79/80 mang toạ độ và máu nhưng không mang
// Kind. Server lại rải gói 78 theo vòng tròn mỗi khung hình một npc cho mỗi
// region, nên một người chơi vừa bước tới đánh bot hoàn toàn có thể mang
// Kind == 0 trong nhiều giây.
//
// Bản trước gặp Kind != 1 là `return` lặng lẽ, nên đúng dạng tấn công phổ biến
// nhất — người lạ tiến vào rồi đánh — bị bỏ qua hoàn toàn: không đánh trả,
// không khinh công, không gọi cứu, không xin thuốc hồi sinh.
//
// Đo trên log 02/09/2026, toàn hạm đội 300 nhân vật trong 39 phút: chỉ 18 dòng
// SELF_DEFENSE_RETALIATION_STARTED, dồn vào 6 PT. PT044 (ShaoKahn) và PT004
// (MộDungPhục) — hai PT người vận hành nói rõ là đã đánh — có ĐÚNG 0 dòng, và
// PT044 cũng có 0 dòng COMBAT_SURVIVAL_* trong cả phiên dù đã uống 8 lần thuốc.
// Cả PT004 chết sạch lúc 20:31:46–20:31:59 mà không một ai nhận ra mình bị đánh.
//
// Cũng KHÔNG được arm ngay khi chưa biết Kind: arm nghĩa là đổi chế độ PK và hạ
// ngưỡng bỏ chạy xuống 600‰. Làm thế với một con quái vừa xuất hiện là bot tự
// bật PK và bỏ chạy giữa bãi luyện cấp — đúng hành vi mà chốt Kind sinh ra để
// chặn.
//
// Nên: ghi lại, xin ảnh chụp, và chờ. Gói 78 về mà Kind == 1 thì nâng thành kẻ
// tấn công thật (resolvePendingAttack); Kind khác 1 thì vứt bỏ, vì đó là PvE
// bình thường và làn đánh quái đã lo.
func (d *selfDefenseController) notePendingAttack(attackerNpcID uint32, now time.Time) {
	if d == nil || d.bot == nil || attackerNpcID == 0 || now.IsZero() {
		return
	}
	if !d.bot.config.CombatShadow || !d.bot.config.CombatCast {
		return
	}
	mapID := int32(0)
	if d.bot.world != nil {
		mapID = d.bot.world.MapTemplateID()
	}
	if mapID <= 0 {
		return
	}
	// Kẻ tấn công THẬT đang trong cửa sổ thì đừng để một id chưa rõ chen ngang.
	if d.retaliationFresh(now) && d.retaliation.attackerNpcID != attackerNpcID {
		return
	}
	d.retaliation.pendingNpcID = attackerNpcID
	d.retaliation.pendingAt = now
	d.retaliation.pendingMapID = mapID
	d.bot.requestAttackerIdentity(attackerNpcID, now)
	if d.bot.scheduler != nil {
		d.bot.scheduler.RearmTask(TaskIDSelfDefense, "self_defense_attacker_identity_pending")
	}
}

// resolvePendingAttack nâng bản ghi chờ thành kẻ tấn công thật ngay khi thế giới
// định danh được nó, hoặc vứt bỏ khi đã rõ đó không phải người chơi.
//
// Cửa sổ chờ dùng lại selfDefenseRetaliationWindow: quá cửa sổ đánh trả thì dù
// có định danh được cũng không còn gì để trả đũa.
func (d *selfDefenseController) resolvePendingAttack(now time.Time) {
	if d == nil || d.bot == nil || d.bot.world == nil || d.retaliation.pendingNpcID == 0 {
		return
	}
	pending := d.retaliation.pendingNpcID
	if d.bot.world.MapTemplateID() != d.retaliation.pendingMapID ||
		now.Sub(d.retaliation.pendingAt) > selfDefenseRetaliationWindow {
		d.clearPendingAttack()
		return
	}
	entity, known := d.bot.world.Entity(pending)
	if !known || entity.ID == 0 {
		// Chưa có ảnh chụp: xin lại. requestAttackerIdentity tự giữ nhịp thử lại
		// và trần số lần, nên gọi mỗi nhịp không sinh bão gói.
		d.bot.requestAttackerIdentity(pending, now)
		return
	}
	if entity.Kind != 1 {
		// Quái. Không phải việc của đường phản kháng.
		d.clearPendingAttack()
		return
	}
	at := d.retaliation.pendingAt
	d.clearPendingAttack()
	d.noteLocalAttack(pending, entity.PlayerID, at, true)
}

func (d *selfDefenseController) clearPendingAttack() {
	if d == nil {
		return
	}
	d.retaliation.pendingNpcID = 0
	d.retaliation.pendingAt = time.Time{}
	d.retaliation.pendingMapID = 0
}

// retaliationFresh cho biết cửa sổ đánh trả còn hiệu lực.
func (d *selfDefenseController) retaliationFresh(now time.Time) bool {
	if d == nil || d.retaliation.attackerNpcID == 0 || d.retaliation.lastHitAt.IsZero() {
		return false
	}
	if d.bot == nil || d.bot.world == nil ||
		d.bot.world.MapTemplateID() != d.retaliation.mapTemplateID {
		return false
	}
	age := now.Sub(d.retaliation.lastHitAt)
	return age >= 0 && age <= selfDefenseRetaliationWindow
}

// RetaliationTarget trả về kẻ tấn công đang được phép đánh trả.
//
// Bộ chọn mục tiêu dùng nó để MỞ NGOẠI LỆ đúng một người: mọi người chơi khác
// vẫn bị chặn như cũ, kể cả khi chế độ PK hiện tại về nguyên tắc cho phép đánh
// họ.
func (d *selfDefenseController) RetaliationTarget(now time.Time) (uint32, bool) {
	if d == nil || !d.retaliationFresh(now) {
		return 0, false
	}
	if d.bot == nil || d.bot.world == nil {
		return 0, false
	}
	attacker, known := d.bot.world.Entity(d.retaliation.attackerNpcID)
	if !known || attacker.ID == 0 || attacker.Dead || attacker.Reviving {
		return 0, false
	}
	// [FIX_RETALIATE_LATENCY 2026-09-03] Kind CHƯA VỀ không phải là lý do đứng
	// chịu đòn, miễn là danh tính đã được chứng minh bằng chiêu thức.
	//
	// Client kiểm đúng ba thứ trước khi đánh trả (AutoAi::PlayerCanAttack,
	// kautoai.cpp:1045): còn sống / chưa hồi sinh, trong tầm nhìn, và quan hệ
	// địch. Nó KHÔNG hỏi Kind ở đây — Kind chỉ là một ô trong bảng quan hệ mà
	// CheckRelationSet tự tra.
	//
	// Bot đòi Entity.Kind == 1, mà Kind chỉ tới theo gói toàn trạng của region
	// (vòng 2×N khung hình — KRegion::Activate, kregion.cpp:526). Nên đúng
	// người vừa bước vào đánh mình là người bot chưa có Kind, và ngoại lệ đánh
	// trả không mở được. identityProven đã chứng minh bằng chính chiêu thức nó
	// dùng (FactionLimit khác 0 ⇒ chỉ người chơi thi triển được —
	// knpcskill.cpp:1628), nên chỗ này nhận bằng chứng đó thay cho Kind.
	if attacker.Kind != 1 && !d.retaliation.identityProven {
		return 0, false
	}
	// PlayerID chỉ đối chiếu khi CẢ HAI vế đều biết.
	//
	// Nó là hàng rào chống một npc id bị dùng lại cho người khác giữa chừng —
	// một nguy cơ thật, nhưng chỉ kiểm được khi có số để so. Bắt buộc phải khớp
	// trong khi một trong hai vế thường bằng 0 thì hàng rào ấy không chặn kẻ
	// mạo danh, nó chặn chính nạn nhân.
	if attacker.PlayerID != 0 && d.retaliation.attackerPlayerID != 0 &&
		attacker.PlayerID != d.retaliation.attackerPlayerID {
		return 0, false
	}
	// Học lấy PlayerID ngay khi thế giới cho biết, để những nhịp sau có hàng rào
	// đầy đủ.
	if d.retaliation.attackerPlayerID == 0 && attacker.PlayerID != 0 {
		d.retaliation.attackerPlayerID = attacker.PlayerID
	}
	return d.retaliation.attackerNpcID, true
}

// clearRetaliation xoá trạng thái đánh trả. Dùng khi phiên đóng hoặc khi một sự
// vụ toàn hạm đội tiếp quản.
func (d *selfDefenseController) clearRetaliation() {
	if d == nil {
		return
	}
	d.retaliation = selfDefenseRetaliation{}
}

// reconcileRetaliation quyết định lượt cho đường đánh trả tại chỗ.
//
// KHÔNG chiếm bộ lập lịch (ownsScheduler) và KHÔNG giữ lease khi không cần gửi
// gói. Đây là điểm khác cốt lõi với đường sự vụ toàn hạm đội: nhân vật vẫn phải
// chạy được các task chiến đấu để thật sự đánh trả, mà những task đó cần
// LeaseAction. Giữ lease ở đây là bot đổi xong chế độ PK rồi đứng nhìn.
//
// Trả (đánh giá, true) khi đường này quyết định lượt.
func (d *selfDefenseController) reconcileRetaliation(context TaskContext) (TaskEvaluation, bool) {
	if d == nil || d.bot == nil || d.bot.send == nil ||
		!d.bot.config.CombatShadow || !d.bot.config.CombatCast {
		return TaskEvaluation{}, false
	}
	if d.ownsScheduler || d.retiringGeneration != 0 {
		return TaskEvaluation{}, false
	}
	// Bản ghi chờ phải được xét TRƯỚC chốt attackerNpcID == 0 bên dưới: chính nó
	// là thứ biến một cú đánh chưa định danh thành một kẻ tấn công thật.
	d.resolvePendingAttack(context.Now)
	// CẢ TỔ ĐỘI CÙNG VÀO THẾ, không chỉ người đọc được gói chiêu.
	// Xem phase6PartyHostileAttacker.
	d.adoptPartyAttacker(context.Now)
	// [FIX_PK_RESTORE_SURVIVES_RECONNECT 2026-09-03] Nhặt lại việc mà PHIÊN
	// TRƯỚC còn nợ. selfDefenseController sinh mới theo từng phiên, nên nếu chỉ
	// đọc cờ trong bộ nhớ thì một lần đăng nhập lại là mất trắng việc trả chế
	// độ PK. Xem processPKRestoreDebts.
	d.adoptPKRestoreDebt(context.Now)
	// Việc trả chế độ PK về Luyện Công sống lâu hơn lượt đánh trả sinh ra nó.
	// Xem pkRestoreDue trong selfDefenseController.
	if evaluation, owned := d.reconcilePKRestore(context); owned {
		return evaluation, true
	}
	if d.retaliation.attackerNpcID == 0 {
		if d.retaliation.pendingNpcID != 0 {
			// Còn đang chờ gói 78 định danh kẻ vừa bắn. Giữ lượt để nhịp sau xét
			// lại, nhưng không giữ lease và không gửi gói nào.
			return TaskEvaluation{Status: TaskStatusWaitingData,
				TriggerReason:  "self_defense_attacker_identity_pending",
				BlockReason:    "attacker_kind_unknown",
				NextEligibleAt: context.Now.Add(selfDefensePollInterval)}, true
		}
		return TaskEvaluation{}, false
	}
	if d.bot.sessionRecoveryReason != "" || d.bot.lifecycleBlocked || d.bot.postRevivePending ||
		d.bot.CharacterLifeState() != CharacterLifeAlive {
		return TaskEvaluation{}, false
	}

	if !d.retaliationFresh(context.Now) {
		// [FIX_PK_RESTORE 2026-09-03] Hết cửa sổ đánh trả thì GIAO việc trả chế
		// độ cho đường bền (pkRestoreDue) rồi buông bản ghi đánh trả. Hai việc
		// có tuổi thọ khác nhau: lượt đánh trả sống 45 giây, còn việc trả chế độ
		// phải sống tới khi server thật sự nhận — có thể vài phút vì mốc 180
		// giây và cờ cấm đổi PK của script bản đồ.
		d.armPKRestore(context.Now, "retaliation_window_expired")
		d.clearRetaliation()
		return TaskEvaluation{}, false
	}

	if !d.pkModeKnown {
		return TaskEvaluation{Status: TaskStatusWaitingData,
			TriggerReason:  "self_defense_retaliation_pk_mode_unknown",
			BlockReason:    "pk_mode_snapshot_pending",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval)}, true
	}
	if d.pkMode == d.retaliationPKState() {
		// Chế độ đã đúng. Nhưng nếu TRẠNG THÁI CHIẾN ĐẤU chưa bật thì vẫn chưa
		// đánh được ai: fnEnemy đòi cả hai bên m_FightMode=1. Lượt này giữ quyền
		// một nhịp để gửi fight-state (dedup + cổng hạm đội ở sendRetaliation
		// FightState), sau đó mới nhường làn chiến đấu.
		if d.retaliationFightStateDue(context.Now) {
			return TaskEvaluation{Status: TaskStatusReady,
				TriggerReason:  "self_defense_fight_state_due",
				RequiredLeases: []LeaseKind{LeaseAction}}, true
		}
		// Chế độ đã đúng: buông lease cho làn chiến đấu làm việc của nó.
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason:  "self_defense_retaliation_engaged",
			BlockReason:    "combat_controller_owns_attack",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval)}, true
	}
	if !d.retaliation.pkAckDeadline.IsZero() && context.Now.Before(d.retaliation.pkAckDeadline) {
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason:  "self_defense_retaliation_pk_ack_pending",
			BlockReason:    "pk_mode_ack_pending",
			NextEligibleAt: minTime(context.Now.Add(selfDefensePollInterval), d.retaliation.pkAckDeadline)}, true
	}
	if d.retaliation.pkSendAttempts >= selfDefenseRetaliationPKAttempts {
		// Server không đổi chế độ. Đừng gửi thêm; vẫn giữ ngoại lệ mục tiêu để
		// nếu chế độ hiện tại đã đủ đánh thì bot vẫn đánh trả được.
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason:  "self_defense_retaliation_pk_mode_refused",
			BlockReason:    "pk_mode_change_not_acknowledged",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval)}, true
	}
	return TaskEvaluation{Status: TaskStatusReady,
		TriggerReason:  "self_defense_retaliation_pk_enable_due",
		RequiredLeases: []LeaseKind{LeaseAction}}, true
}

// stepRetaliation gửi đúng một gói đổi chế độ PK mỗi lượt.
func (d *selfDefenseController) stepRetaliation(context TaskStepContext) (TaskStepResult, bool) {
	if d == nil || d.bot == nil || d.bot.send == nil || d.ownsScheduler ||
		d.retiringGeneration != 0 {
		return TaskStepResult{}, false
	}
	// Đường trả chế độ PK phải nằm TRƯỚC chốt attackerNpcID == 0: nó sống đúng
	// vào lúc bản ghi đánh trả đã bị xoá. Xem armPKRestore.
	if result, owned := d.stepPKRestore(context); owned {
		return result, true
	}
	if d.retaliation.attackerNpcID == 0 {
		return TaskStepResult{}, false
	}
	if d.retaliation.releasing {
		return d.sendRetaliationFlag(context, gspk.StatePractice), true
	}
	if !d.retaliationFresh(context.Now) {
		return TaskStepResult{}, false
	}
	if d.pkModeKnown && d.pkMode == d.retaliationPKState() {
		if d.retaliationFightStateDue(context.Now) {
			d.sendRetaliationFightState(true, "retaliation_engage_pk")
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "self_defense_fight_state_step",
				NextEligibleAt: context.Now.Add(selfDefensePollInterval)}, true
		}
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason:  "self_defense_retaliation_engaged",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval)}, true
	}
	return d.sendRetaliationFlag(context, d.retaliationPKState()), true
}

func (d *selfDefenseController) sendRetaliationFlag(context TaskStepContext,
	state uint8) TaskStepResult {

	packet := gspk.BuildFlag(state)
	if packet == nil {
		d.clearRetaliation()
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "self_defense_retaliation_invalid_pk_state"}
	}
	// TRẠNG THÁI CHIẾN ĐẤU KHÔNG CHẶN VIỆC BẬT PK. Đã kiểm lại từ engine.
	//
	// Bản trước bỏ qua mọi lần gửi khi thấy m_FightMode, dẫn nguồn là
	// "kprotocolmgr.cpp:4601 chốt bằng ba điều kiện, sai thì handler không làm
	// gì". Đọc lại chính hàm đó (KProtocolMgr::c2sPKApplyChangeNormalFlag,
	// kprotocolmgr.cpp:4588) thì nhánh else KHÔNG rỗng:
	//
	//	if (m_nIndex && !m_FightMode && !GetForbidClientChangePKFlag())
	//		SetNormalPKState(byState, TRUE);
	//	else
	//		SetNormalPKState(byState, FALSE);
	//
	// Tức đang chiến đấu thì server vẫn đặt chế độ, chỉ khác ở bForce. Và trong
	// KPlayerPk::SetNormalPKState (kplayerpk.cpp:467), bForce chỉ có nghĩa với
	// đúng MỘT nhánh — emKPK_STATE_PRACTISE. Các nhánh CAMP/TONG/BUTCHER/UNION
	// gán thẳng `m_nNormalPKFlag = nFlag` bất kể bForce.
	//
	// Nói cách khác: BẬT PK trong lúc đang bị đánh luôn chạy được, còn chốt cũ
	// chặn đúng cái duy nhất chạy được. Mà bị đánh thì đương nhiên đang ở trạng
	// thái chiến đấu, nên chốt đó biến "bị tấn công" thành "không bao giờ đánh
	// trả nổi". Đo trên log 01/09/2026: 101 dòng
	// SELF_DEFENSE_PK_SEND_SKIPPED_FIGHT_MODE đối lại 6 dòng
	// SELF_DEFENSE_RETALIATION_PK_SENT và 3 dòng RETALIATION_STARTED trên 300
	// nhân vật — đúng "TâyĐộc, ShaoKahn bị đánh vẫn chưa thấy phản kháng".
	//
	// Thứ duy nhất thật sự chặn là m_bForbidClientChangePKFlag (script bản đồ
	// đặt me.nForbidChangePK). Bot không có gói nào đọc được cờ ấy, nên bằng
	// chứng duy nhất là gửi rồi thấy chế độ không đổi — đúng việc mà trần
	// selfDefenseRetaliationPKAttempts đang làm. Không cần chốt phủ đầu nào.
	if err := d.bot.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "self_defense_retaliation_send_throttled",
				NextEligibleAt: context.Now.Add(250 * time.Millisecond)}
		}
		if state == gspk.StatePractice {
			d.retaliation.releaseAttempts++
		} else {
			d.retaliation.pkSendAttempts++
		}
		d.bot.log.Error("SELF_DEFENSE_RETALIATION_PK_SEND_FAIL", "pk_state", state,
			"attacker_npc_id", d.retaliation.attackerNpcID, "error", err)
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason:  "self_defense_retaliation_pk_send_failed",
			BlockReason:    err.Error(),
			NextEligibleAt: context.Now.Add(selfDefensePKRetryGap)}
	}
	if state == gspk.StatePractice {
		d.retaliation.releaseAttempts++
		// Về Hoà Bình: tắt trạng thái chiến đấu theo đúng nghĩa "hết lượt tự
		// vệ thì về luyện công". CHỈ TẮT khi chính lượt này đã BẬT — server đã
		// bật sẵn từ trước (map.lua khung giờ PK) thì giữ nguyên như một người
		// chơi để nút chiến đấu bật, không đốt thêm một scriptcall vô ích.
		if d.retaliation.fightStateArmed {
			d.sendRetaliationFightState(false, "retaliation_release_pk")
		}
	} else {
		d.retaliation.pkSendAttempts++
		// BẬT TRẠNG THÁI CHIẾN ĐẤU — mắt xích mà bản trước thiếu hẳn.
		//
		// fnEnemy đòi m_FightMode != 0 ở CẢ HAI bên (knpcrelation.cpp:275) và
		// cast skill đòi `m_FightMode || PeaceCanUse` (knpc.cpp:2666), mà KHÔNG
		// có protocol C2S nào bật cờ đó: trên server thật chỉ script sự kiện mới
		// được đặt (me.SetFightState — kluaplayer.cpp:11526). Bot đứng nghi ngời
		// bị đánh thì đổi PK xong vẫn không cast nổi một chiêu nào vào kẻ tấn
		// công — đúng hiện tượng "đã bật được PK nhưng không thấy nó đánh lại".
		// Bridge botai/bot_selfdefense.lua làm đúng một việc
		// me.SetFightState(1) cho chính người gọi, cùng khuôn với
		// battle_trap.lua:101 (Tống Kim) và MapsBosHoangKim.lua:17.
		//
		// Go tự đọc được FightMode của CHÍNH MÌNH qua sync (tracker
		// applyPlayerSync cờ 0x08): server đã bật sẵn thì đánh dấu armed mà
		// KHÔNG gọi lua — chỉ bot thật sự đang ở thế nghi ngời mới tốn một
		// scriptcall, mỗi lượt đúng một gói.
		if d.retaliationFightStateDue(context.Now) {
			d.sendRetaliationFightState(true, "retaliation_engage_pk")
		}
	}
	d.retaliation.pkAckDeadline = context.Now.Add(selfDefensePKAckWait)
	if !d.retaliation.announced && state != gspk.StatePractice {
		d.retaliation.announced = true
		d.bot.log.Event("SELF_DEFENSE_RETALIATION_STARTED",
			"attacker_npc_id", d.retaliation.attackerNpcID,
			"attacker_player_id", d.retaliation.attackerPlayerID,
			"map_id", d.retaliation.mapTemplateID, "outbound", false)
	}
	d.bot.log.Event("SELF_DEFENSE_RETALIATION_PK_SENT", "pk_state", state,
		"attacker_npc_id", d.retaliation.attackerNpcID,
		"attempt", d.retaliation.pkSendAttempts+d.retaliation.releaseAttempts,
		"bytes", len(packet), "outbound", true)
	operation := "defense:retaliation_pk_ack"
	if state == gspk.StatePractice {
		operation = "defense:retaliation_release_pk_ack"
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason:    "self_defense_retaliation_pk_ack_pending",
		BlockReason:      "pk_mode_ack_pending",
		NextEligibleAt:   context.Now.Add(selfDefensePollInterval),
		PendingOperation: operation}
}

// retaliationPKState chốt chế độ PK cho lượt đánh trả tại chỗ và giữ tới hết
// lượt. Phản kháng ngoài hoạt động luôn dùng PK bang hội.
func (d *selfDefenseController) retaliationPKState() uint8 {
	if d == nil {
		return gspk.StateTong
	}
	// [FIX_EVENT_OWNS_PK_MODE 2026-09-05] TRONG SỰ KIỆN, CHẾ ĐỘ SERVER ĐÃ ÉP
	// CHÍNH LÀ CHẾ ĐỘ MUỐN.
	//
	// Server ép chế độ khi vào sự kiện rồi CẤM đổi (CLAUDE.md §6.15:
	// mission/battle/mission.lua:308-309 ép CAMP; pvp/baihutang_gs.lua:130-140
	// ép TONG/UNION). Mọi gói đổi chế độ gửi sau đó đều bị
	// m_bForbidClientChangePKFlag nuốt — chúng không sai, chúng VÔ NGHĨA.
	//
	// Đòi PK Bang giữa Tống Kim làm hai việc, cả hai đều xấu:
	//   - `d.pkMode == d.retaliationPKState()` không bao giờ đúng, nên nhánh
	//     "chế độ đã đúng, đi bật cờ chiến đấu rồi buông làn cho combat" KHÔNG
	//     BAO GIỜ CHẠY: lượt đánh trả cứ giữ lease gửi PK thay vì đánh;
	//   - và nó đốt ngân sách gói: 1.852 SELF_DEFENSE_RETALIATION_PK_SENT cho
	//     631 lượt đánh trả trong 11 phút trên log 04/09/2026.
	//
	// Trả về chế độ HIỆN TẠI của server làm cả hai vế khớp ngay: không gói nào
	// được gửi, và lượt đánh trả đi thẳng tới việc bật cờ chiến đấu — thứ duy
	// nhất còn thật sự cần cho fnEnemy (knpcrelation.cpp:275).
	if d.bot != nil && d.pkModeKnown && d.pkMode != 0 && d.bot.pkModeOwnedByEvent() {
		return d.pkMode
	}
	if d.retaliation.pkWantState != 0 {
		return d.retaliation.pkWantState
	}
	state := d.defensePKState()
	d.retaliation.pkWantState = state
	return state
}

// defensePKState luôn dùng PK bang hội để đánh được cả kẻ tấn công cùng phe,
// đồng thời vẫn loại người cùng bang và không cộng sát khí như PK đồ sát.
func (d *selfDefenseController) defensePKState() uint8 {
	return gspk.StateTong
}

// retaliationFightStateDue cho biết lượt đánh trả này còn cần BẬT trạng thái
// chiến đấu không. true ở đúng hai tình huống: server chưa báo cờ (chưa sync)
// hoặc sync báo đang ở thế nghi ngời. Server ĐÃ bật sẵn (map.lua khung giờ PK,
// hoặc lượt trước để lại) thì chỉ đánh dấu armed — Go tự trả lời được, KHÔNG
// tốn scriptcall nào.
func (d *selfDefenseController) retaliationFightStateDue(now time.Time) bool {
	if d == nil || d.bot == nil {
		return false
	}
	// [FIX_TALISMAN_FIGHT_OFF 2026-09-04] SỰ THẬT CỦA SERVER THẮNG CỜ DEDUP CỤC
	// BỘ. Bản cũ hỏi fightStateArmed TRƯỚC rồi mới hỏi ảnh chụp, nên một khi cờ
	// cục bộ đã bật thì không gói sync nào gỡ được nó xuống nữa.
	//
	// Điều đó vô hại khi chỉ có đường đánh trả tự bật cờ, nhưng từ vòng này cổng
	// niệm phù (teleportFightStateGate) cũng GỬI FIGHT_OFF — tức có hai nơi đổi
	// cùng một cờ. Giữ nguyên thứ tự cũ thì sau một lần về nhà, nhân vật mang
	// fightStateArmed=true trong khi server đã hạ cờ, và lần bị đánh kế tiếp
	// KHÔNG ai bật lại: bot đứng chịu đòn đúng như hiện tượng vận hành báo
	// ("đánh chết 2/5 thành viên mà đứng cạnh cả phút không thấy làm gì").
	//
	// Thứ tự đúng: ảnh chụp trước, cờ cục bộ chỉ là dedup cho quãng CHƯA có ảnh.
	self, known := d.bot.world.Self()
	if known && self.HasFightMode {
		d.retaliation.fightStateArmed = self.FightMode
		return !self.FightMode
	}
	if d.retaliation.fightStateArmed {
		return false
	}
	// Chưa sync được cờ của mình: hỏi một lần theo lượt (dedup + cổng hạm đội
	// giữ nhịp); nếu thực ra đã bật thì engine bỏ qua và sync xác nhận.
	return true
}

// sendRetaliationFightState bật/tắt trạng thái chiến đấu của chính bot qua cầu
// lua botai/bot_selfdefense.lua.
//
// Fire-and-forget, MỖI LƯỢT GỬI MỘT GÓI (dedup bởi fightStateArmed ở nơi gọi),
// và phải qua cổng fightStateSendGap của toàn tiến trình: không bao giờ có hai
// scriptcall fight-state trong cùng 200ms trên cả hạm đội — GS 32-bit không
// bị dồn script cùng tick. Gửi thành công mới đánh dấu armed; lỗi thì nhịp sau
// tự thử lại vì chưa armed.
func (d *selfDefenseController) sendRetaliationFightState(on bool, reason string) {
	if d == nil || d.bot == nil || d.bot.send == nil || !d.bot.config.CombatShadow {
		return
	}
	if !fightStateSendSlotAvailable(time.Now()) {
		return
	}
	packet, err := gsscript.BuildSelfDefenseFightState(on, reason)
	if err != nil {
		d.bot.log.Error("SELF_DEFENSE_FIGHT_STATE_BUILD_FAIL", "on", on, "error", err)
		return
	}
	if err := d.bot.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return
		}
		d.bot.log.Error("SELF_DEFENSE_FIGHT_STATE_SEND_FAIL", "on", on, "error", err)
		return
	}
	d.retaliation.fightStateArmed = on
	d.bot.log.Event("SELF_DEFENSE_FIGHT_STATE_SENT", "on", on,
		"attacker_npc_id", d.retaliation.attackerNpcID, "outbound", true)
}

// ĐƯỜNG ĐOÁN KẺ TẤN CÔNG ĐÃ BỊ XOÁ (02/09/2026).
//
// Trước đây ở đây có noteDamageWithoutObservedCast + npcDamagePlausible +
// plausibleAttacker: thấy máu tụt thì quét bán kính 900 MPS, lấy tối đa 8 ứng
// viên, rồi ĐOÁN ai vừa đánh mình.
//
// Vì sao xoá: client không bao giờ đoán. Nó biết chính xác qua
// CalcDamage -> SetLastDamageNpcIdx(nAttacker) (knpc.cpp:3488), tức tự tính sát
// thương cục bộ khi nhận gói chiêu 93/133. Không có gói "ai vừa đánh tôi", và
// cũng không có nhánh suy đoán nào trong AutoAi.
//
// Ghi chú cũ biện hộ cho đường đoán bằng câu "gói 93/133 mù hoàn toàn với đánh
// thường". Câu đó SAI, đã kiểm lại từ engine: CalcDamage chỉ tới từ ba nơi —
// ReceiveDamage (knpc.cpp:3631, LUÔN kèm một KFightSkill, nên đòn thường cũng là
// một chiêu và vẫn có gói), độc theo thời gian (ProcessState, knpc.cpp:1366), và
// phản đòn (knpc.cpp:3468). Hai đường sau là nối tiếp của một chiêu mà bot ĐÃ
// thấy, nên danh tính kẻ tấn công không hề mất.
//
// Hậu quả đo được của đường đoán: 35/35 lượt phản kháng toàn hạm đội đi qua nó,
// 0 lượt qua đường đọc gói — tức đường có danh tính chắc chắn chưa bao giờ chạy.
// Và nó là gốc của lỗi bot tự bật PK khi chỉ THẤY người lạ đứng gần.
//
// Đường duy nhất còn lại: noteLocalAttack, gọi từ observePhase6PartyAttacker khi
// đọc được gói 93/133 nhắm vào mình hoặc đồng đội.

// armPKRestore đặt việc "trả chế độ PK về Luyện Công" thành một việc BỀN, độc
// lập với lượt đánh trả đã sinh ra nó.
//
// Xem khối chú thích ở pkRestoreDue (self_defense.go) để biết vì sao không thể
// để việc này chết cùng bản ghi đánh trả.
func (d *selfDefenseController) armPKRestore(now time.Time, reason string) {
	if d == nil || d.bot == nil || d.pkRestoreDue {
		return
	}
	// Đã ở Luyện Công rồi thì không có gì để trả.
	if d.pkModeKnown && d.pkMode == gspk.StatePractice {
		return
	}
	d.pkRestoreDue = true
	d.pkRestoreAttempts = 0
	d.pkRestoreNextAt = now
	// [FIX_PK_RESTORE_SURVIVES_RECONNECT 2026-09-03] Ghi vào sổ nợ mức tiến
	// trình để một lần đăng nhập lại không xoá mất việc. Xem
	// processPKRestoreDebts.
	storePKRestoreDebt(d.bot.role, now)
	d.bot.log.Event("SELF_DEFENSE_PK_RESTORE_ARMED", "reason", reason,
		"pk_mode", d.pkMode, "pk_mode_known", d.pkModeKnown, "outbound", false)
	if d.bot.scheduler != nil {
		d.bot.scheduler.RearmTask(TaskIDSelfDefense, "self_defense_pk_restore_armed")
	}
}

// adoptPKRestoreDebt nhặt lại việc trả chế độ PK mà một PHIÊN TRƯỚC của chính
// nhân vật này còn nợ.
//
// Idempotent và im lặng khi không có nợ: chạy mỗi nhịp reconcileRetaliation nên
// không được sinh gói, không được ghi log theo nhịp. Sự kiện duy nhất phát ra là
// SELF_DEFENSE_PK_RESTORE_ARMED của armPKRestore, và nó chỉ phát một lần vì
// armPKRestore tự chặn khi pkRestoreDue đã true.
func (d *selfDefenseController) adoptPKRestoreDebt(now time.Time) {
	if d == nil || d.bot == nil || d.pkRestoreDue {
		return
	}
	if !loadPKRestoreDebt(d.bot.role, now) {
		return
	}
	// Server đã báo đang ở Luyện Công thì nợ này đã trả xong ở phiên trước.
	if d.pkModeKnown && d.pkMode == gspk.StatePractice {
		clearPKRestoreDebt(d.bot.role)
		return
	}
	d.armPKRestore(now, "pk_restore_debt_from_previous_session")
}

func (d *selfDefenseController) clearPKRestore(now time.Time, reason string) {
	if d == nil {
		return
	}
	// Xoá sổ nợ TRƯỚC chốt pkRestoreDue: khi phiên mới vừa nhặt nợ về mà server
	// đã xác nhận Luyện Công, cờ trong bộ nhớ có thể còn false trong khi sổ vẫn
	// mang nợ. Không xoá ở đây thì nợ sống tới hết TTL một cách vô ích.
	if d.bot != nil {
		clearPKRestoreDebt(d.bot.role)
	}
	if !d.pkRestoreDue {
		return
	}
	d.pkRestoreDue = false
	d.pkRestoreAttempts = 0
	d.pkRestoreNextAt = time.Time{}
	if d.bot != nil {
		d.bot.log.Event("SELF_DEFENSE_PK_RESTORE_DONE", "reason", reason,
			"pk_mode", d.pkMode, "at", now.Format(time.RFC3339), "outbound", false)
	}
}

// pkRestoreGap là nhịp lùi nhân đôi, chặn trên bởi selfDefensePKRestoreMaxGap.
func (d *selfDefenseController) pkRestoreGap() time.Duration {
	gap := selfDefensePKRestoreBaseGap
	for attempt := 0; attempt < d.pkRestoreAttempts && gap < selfDefensePKRestoreMaxGap; attempt++ {
		gap *= 2
	}
	if gap > selfDefensePKRestoreMaxGap {
		gap = selfDefensePKRestoreMaxGap
	}
	return gap
}

// reconcilePKRestore quyết định lượt cho đường trả chế độ PK. Trả (đánh giá,
// true) khi nó cầm lượt.
//
// Nó KHÔNG bao giờ chen ngang một lượt đánh trả đang hiệu lực: bị đánh lại thì
// noteLocalAttack chạy trước và nhánh này tự nhường (kiểm retaliationFresh).
func (d *selfDefenseController) reconcilePKRestore(context TaskContext) (TaskEvaluation, bool) {
	if d == nil || d.bot == nil || !d.pkRestoreDue {
		return TaskEvaluation{}, false
	}
	// Đang có lượt đánh trả mới thì để lượt đó làm chủ; trả chế độ tính sau.
	if d.retaliationFresh(context.Now) {
		return TaskEvaluation{}, false
	}
	// [FIX_EVENT_OWNS_PK_MODE 2026-09-05] TRONG SỰ KIỆN, CHẾ ĐỘ PK KHÔNG PHẢI
	// VIỆC CỦA TỰ VỆ.
	//
	// Nhánh này gửi PK Luyện Công và, ở stepPKRestore, HẠ LUÔN CỜ CHIẾN ĐẤU.
	// Giữa Tống Kim hay Bạch Hổ Đường đó là tự loại mình khỏi trận: engine coi
	// PRACTISE và FightMode == 0 là "không phải địch" ở cả hai chiều
	// (knpcrelation.cpp:464 và :275). Xem pkModeOwnedByEvent để biết số đo.
	//
	// KHÔNG xoá món nợ trả chế độ ở đây — chỉ HOÃN. Việc trả PK về Luyện Công
	// là một việc BỀN phải sống tới khi server nhận (CLAUDE.md §5.8), nên nó
	// phải còn nguyên để chạy khi sự kiện đóng.
	if d.bot.pkModeOwnedByEvent() {
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason:  "self_defense_pk_restore_event_owns_mode",
			BlockReason:    "event_owns_pk_mode",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval)}, true
	}
	if !d.pkModeKnown {
		return TaskEvaluation{Status: TaskStatusWaitingData,
			TriggerReason:  "self_defense_pk_restore_mode_unknown",
			BlockReason:    "pk_mode_snapshot_pending",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval)}, true
	}
	if d.pkMode == gspk.StatePractice {
		d.clearPKRestore(context.Now, "server_confirmed_practice")
		return TaskEvaluation{}, false
	}
	// MỐC 180 GIÂY CỦA SERVER, đọc từ engine chứ không đoán:
	// KPlayerPk::SetNormalPKState chỉ nhận nhánh emKPK_STATE_PRACTISE khi
	// m_nNormalPKTime >= PKStateChangeLimitTime (kplayerpk.cpp:476). Xin sớm
	// hơn mốc đó chỉ nhận về enumMSG_ID_PK_ERROR_8, không đổi được gì.
	if !d.pkModeSince.IsZero() {
		if ready := d.pkModeSince.Add(selfDefensePKPracticeFloor); context.Now.Before(ready) {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason:  "self_defense_pk_restore_floor",
				BlockReason:    "pk_state_change_limit_time",
				NextEligibleAt: ready}, true
		}
	}
	if !d.pkRestoreNextAt.IsZero() && context.Now.Before(d.pkRestoreNextAt) {
		return TaskEvaluation{Status: TaskStatusCooldown,
			TriggerReason:  "self_defense_pk_restore_backoff",
			BlockReason:    "pk_restore_retry_gap",
			NextEligibleAt: d.pkRestoreNextAt}, true
	}
	return TaskEvaluation{Status: TaskStatusReady,
		TriggerReason:  "self_defense_pk_restore_due",
		RequiredLeases: []LeaseKind{LeaseAction}}, true
}

// stepPKRestore gửi đúng một gói trả chế độ mỗi lượt rồi lùi nhịp.
//
// Không dùng chung sendRetaliationFlag: hàm đó đếm vào ngân sách của lượt đánh
// trả và bắn sự kiện RETALIATION_*, mà ở đây không còn lượt đánh trả nào.
func (d *selfDefenseController) stepPKRestore(context TaskStepContext) (TaskStepResult, bool) {
	if d == nil || d.bot == nil || d.bot.send == nil || !d.pkRestoreDue {
		return TaskStepResult{}, false
	}
	if d.retaliationFresh(context.Now) {
		return TaskStepResult{}, false
	}
	// [FIX_EVENT_OWNS_PK_MODE 2026-09-05] Cùng vị ngữ với reconcilePKRestore.
	// Hai tầng phải hỏi CÙNG một câu, nếu không reconcile hoãn còn step vẫn gửi
	// (CLAUDE.md §5.2).
	if d.bot.pkModeOwnedByEvent() {
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason:  "self_defense_pk_restore_event_owns_mode",
			BlockReason:    "event_owns_pk_mode",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval)}, true
	}
	if d.pkModeKnown && d.pkMode == gspk.StatePractice {
		d.clearPKRestore(context.Now, "server_confirmed_practice")
		return TaskStepResult{}, false
	}
	packet := gspk.BuildFlag(gspk.StatePractice)
	if packet == nil {
		d.clearPKRestore(context.Now, "invalid_practice_packet")
		return TaskStepResult{}, false
	}
	if err := d.bot.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "self_defense_pk_restore_send_throttled",
				NextEligibleAt: context.Now.Add(selfDefensePKRetryGap)}, true
		}
		d.pkRestoreAttempts++
		d.pkRestoreNextAt = context.Now.Add(d.pkRestoreGap())
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason:  "self_defense_pk_restore_send_failed",
			BlockReason:    err.Error(),
			NextEligibleAt: d.pkRestoreNextAt}, true
	}
	// Trạng thái chiến đấu tắt cùng lúc, nếu chính hạm đội đã bật nó.
	if d.retaliation.fightStateArmed {
		d.sendRetaliationFightState(false, "pk_restore_practice")
		d.retaliation.fightStateArmed = false
	}
	d.pkRestoreAttempts++
	d.pkRestoreNextAt = context.Now.Add(d.pkRestoreGap())
	d.bot.log.Event("SELF_DEFENSE_PK_RESTORE_SENT", "attempt", d.pkRestoreAttempts,
		"pk_mode", d.pkMode, "next_retry_at", d.pkRestoreNextAt.Format(time.RFC3339),
		"bytes", len(packet), "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason:    "self_defense_pk_restore_ack_pending",
		BlockReason:      "pk_mode_ack_pending",
		NextEligibleAt:   minTime(context.Now.Add(selfDefensePKAckWait), d.pkRestoreNextAt),
		PendingOperation: "defense:pk_restore_ack"}, true
}

// adoptPartyAttacker nhận kẻ tấn công mà ĐỒNG ĐỘI đã ghi nhận, khi chính bot
// này chưa có lượt đánh trả nào của riêng nó.
//
// Đây là nửa còn thiếu của "PT bị đánh thì cả PT vào thế": sổ kẻ địch dùng
// chung đã mở khoá MỤC TIÊU cho mọi thành viên, nhưng chế độ PK thì mỗi người
// tự đổi, mà chỉ người đọc được gói chiêu mới biết để đổi. Xem
// phase6PartyHostileAttacker.
//
// Không ghi đè một lượt đánh trả đang hiệu lực: kẻ ĐANG đánh chính mình luôn
// quan trọng hơn kẻ đang đánh đồng đội.
func (d *selfDefenseController) adoptPartyAttacker(now time.Time) {
	if d == nil || d.bot == nil || d.retaliationFresh(now) {
		return
	}
	attackerNpcID, found := d.bot.phase6PartyHostileAttacker(now)
	if !found || attackerNpcID == 0 {
		return
	}
	playerID := uint32(0)
	if d.bot.world != nil {
		if entity, known := d.bot.world.Entity(attackerNpcID); known {
			playerID = entity.PlayerID
		}
	}
	// identityProven = true: sổ dùng chung CHỈ được ghi từ
	// observePhase6PartyAttacker, nơi đã chốt "kẻ bắn là người chơi, không
	// thuộc tổ đội mình, và chiêu là chiêu thù địch".
	d.noteLocalAttack(attackerNpcID, playerID, now, true)
	d.bot.log.Event("SELF_DEFENSE_PARTY_ATTACKER_ADOPTED",
		"attacker_npc_id", attackerNpcID, "attacker_player_id", playerID,
		"team_number", d.bot.config.TeamNumber, "outbound", false)
}
