package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gspk"
	"kiemthe/bot-platform/bot-runtime/gsworld"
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
// hội (hoặc PK phe khi kẻ tấn công khác phe) rồi đánh trả ngay tại chỗ, không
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
}

// noteLocalAttack ghi nhận một đòn thù địch nhắm vào chính mình hoặc đồng đội.
//
// Gọi từ observePhase6PartyAttacker, tức trên đường quan sát gói, nên chỉ ghi
// trạng thái chứ TUYỆT ĐỐI không gửi gói: mọi gói đi ra phải qua bước task để
// còn chịu governor.
func (d *selfDefenseController) noteLocalAttack(attackerNpcID, attackerPlayerID uint32,
	now time.Time) {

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
	if changed {
		d.retaliation.pkSendAttempts = 0
		d.retaliation.pkAckDeadline = time.Time{}
		d.retaliation.pkWantState = 0
		d.retaliation.announced = false
	}
	if d.bot.scheduler != nil {
		d.bot.scheduler.RearmTask(TaskIDSelfDefense, "self_defense_local_attack")
	}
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
	if !known || attacker.ID == 0 || attacker.Kind != 1 || attacker.Dead || attacker.Reviving {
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
	if d.retaliation.attackerNpcID == 0 {
		return TaskEvaluation{}, false
	}
	if d.bot.sessionRecoveryReason != "" || d.bot.lifecycleBlocked || d.bot.postRevivePending ||
		d.bot.CharacterLifeState() != CharacterLifeAlive {
		return TaskEvaluation{}, false
	}

	if !d.retaliationFresh(context.Now) {
		// Hết hạn: trả chế độ về Hoà Bình rồi mới buông. Bỏ qua bước này là để
		// nhân vật mang chế độ PK mở suốt phiên và ai đi ngang cũng đánh được nó.
		if d.pkModeKnown && d.pkMode != gspk.StatePractice &&
			d.retaliation.releaseAttempts < selfDefenseRetaliationPKAttempts {
			// Chờ biên nhận của gói VỪA GỬI rồi mới gửi tiếp.
			//
			// Nhánh này thiếu hẳn chốt pkAckDeadline mà nhánh BẬT ở dưới có.
			// Hậu quả: gửi xong một gói, nhịp sau server chưa kịp trả cờ mới nên
			// d.pkMode vẫn khác StatePractice, và nó gửi lại ngay. Đo trên log
			// 31/08/2026, bot p21888-s000607: ba gói trả chế độ lúc 20:32:57.814,
			// 20:32:57.987 và 20:32:58.194 — ba lần trong 380 ms, tiêu sạch ngân
			// sách thử lại trước khi biên nhận đầu tiên kịp về.
			if !d.retaliation.pkAckDeadline.IsZero() &&
				context.Now.Before(d.retaliation.pkAckDeadline) {
				return TaskEvaluation{Status: TaskStatusWaitingReceipt,
					TriggerReason: "self_defense_retaliation_release_ack_pending",
					BlockReason:   "pk_mode_ack_pending",
					NextEligibleAt: minTime(context.Now.Add(selfDefensePollInterval),
						d.retaliation.pkAckDeadline)}, true
			}
			d.retaliation.releasing = true
			return TaskEvaluation{Status: TaskStatusReady,
				TriggerReason:  "self_defense_retaliation_release_due",
				RequiredLeases: []LeaseKind{LeaseAction}}, true
		}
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
		d.retiringGeneration != 0 || d.retaliation.attackerNpcID == 0 {
		return TaskStepResult{}, false
	}
	if d.retaliation.releasing {
		return d.sendRetaliationFlag(context, gspk.StatePractice), true
	}
	if !d.retaliationFresh(context.Now) {
		return TaskStepResult{}, false
	}
	if d.pkModeKnown && d.pkMode == d.retaliationPKState() {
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
	} else {
		d.retaliation.pkSendAttempts++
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
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason:  "self_defense_retaliation_pk_ack_pending",
		BlockReason:    "pk_mode_ack_pending",
		NextEligibleAt: context.Now.Add(selfDefensePollInterval)}
}

// retaliationPKState chốt chế độ PK cho lượt đánh trả tại chỗ và giữ tới hết
// lượt. Xem defensePKState về cách chọn giữa PK phe và PK bang hội.
func (d *selfDefenseController) retaliationPKState() uint8 {
	if d == nil {
		return gspk.StateTong
	}
	if d.retaliation.pkWantState != 0 {
		return d.retaliation.pkWantState
	}
	state := d.defensePKState(d.retaliation.attackerNpcID)
	d.retaliation.pkWantState = state
	return state
}

// defensePKState chọn giữa PK PHE và PK BANG HỘI.
//
// Yêu cầu vận hành là "chuyển sang PK bang hội hoặc phe", không phải Đồ Sát.
// Hai chế độ này khác nhau ở phạm vi bắn nhầm:
//
//   - StateCamp cho đánh người KHÁC PHE. Hẹp nhất, và đủ khi kẻ tấn công đúng là
//     phe đối địch — hạm đội có ba bang Tống và ba bang Kim, nên chế độ này
//     không bao giờ cho bot đánh nhầm bot cùng phe.
//   - StateTong cho đánh mọi người KHÔNG CÙNG BANG. Rộng hơn, nhưng là chế độ
//     DUY NHẤT phủ được kẻ tấn công cùng phe — đúng trường hợp một GM hay một
//     người chơi ngoài hạm đội bật đồ sát rồi đánh vào bãi luyện.
//
// Chọn StateCamp khi doanh trại của kẻ tấn công được xác nhận là đối địch, lui
// về StateTong trong mọi trường hợp còn lại. Không bao giờ chọn StateButcher:
// nó dồn sát khí và cho phép đánh cả bot cùng bang.
func (d *selfDefenseController) defensePKState(attackerNpcID uint32) uint8 {
	if d == nil || d.bot == nil || d.bot.world == nil || attackerNpcID == 0 {
		return gspk.StateTong
	}
	self, known := d.bot.world.Self()
	if !known || !self.HasCurrentCamp {
		return gspk.StateTong
	}
	attacker, found := d.bot.world.Entity(attackerNpcID)
	if !found || !attacker.HasCurrentCamp {
		return gspk.StateTong
	}
	if hostile, resolved := phase6CurrentCampHostility(self.CurrentCamp, attacker.CurrentCamp); resolved && hostile {
		return gspk.StateCamp
	}
	return gspk.StateTong
}

// selfDefenseDamageScanRadiusMPS là bán kính tìm kẻ tấn công khi bằng chứng chỉ
// là "máu vừa tụt".
//
// 900 MPS là tầm chiêu công kích xa nhất trong bảng kỹ năng (800) cộng một biên
// cho độ trễ đồng bộ vị trí. Rộng hơn nữa thì bắt đầu nhặt vào những người
// không thể nào vừa ra đòn.
const selfDefenseDamageScanRadiusMPS = uint32(900)

// selfDefenseDamageScanLimit chặn chi phí của lượt quét. Kẻ tấn công gần như
// luôn là người gần nhất; xét quá vài ứng viên chỉ tốn CPU.
const selfDefenseDamageScanLimit = 8

// noteDamageWithoutObservedCast là đường phát hiện bị đánh THỨ HAI, dựa trên
// máu của chính mình chứ không dựa trên gói chiêu thức quan sát được.
//
// Vì sao phải có: noteLocalAttack chỉ được gọi từ observePhase6PartyAttacker,
// tức chỉ khi bot ĐỌC ĐƯỢC một gói 93/133 nhắm vào mình hoặc đồng đội. Ba tình
// huống rất thường gặp không sinh ra gói đó, hoặc sinh ra mà bot không dùng
// được:
//
//   - Đánh thường (không dùng chiêu) không có gói chiêu thức nào cả.
//   - Kẻ tấn công vừa bước vào vùng đồng bộ thì chưa có trong ảnh chụp thế
//     giới, nên b.world.Entity(cast.LauncherID) trả "chưa biết" và cả nhánh bị
//     bỏ qua. Server đồng bộ mỗi khung hình một npc cho mỗi region, nên khoảng
//     mù này dài 5–10 giây — đúng quãng mở màn của một vụ PK bất ngờ.
//   - Gói tới trong lúc bot đang bàn giao GameServer.
//
// Máu thì KHÔNG có khoảng mù nào: bot luôn biết máu của chính nó.
//
// Bằng chứng đòi hỏi ở đây gồm hai vế, và cả hai đều cần thiết:
//
//	(1) máu vừa tụt — chứng minh CÓ người đang đánh;
//	(2) có một NGƯỜI CHƠI không cùng tổ đội / tộc / bang / liên minh đứng trong
//	    tầm ra đòn — chứng minh người đó CÓ THỂ là thủ phạm.
//
// Chỉ vế (1) thì quái trên bãi luyện cấp cũng thoả, và bot sẽ bật PK vô cớ.
// Chỉ vế (2) thì một người lạ đi ngang qua cũng thành cớ gây sự. Cả hai cùng
// đúng mới là bằng chứng.
//
// Sau khi ghi nhận, đường đánh trả sẵn có lo phần còn lại: nó đổi chế độ PK,
// và CHỈ KHI ĐÓ bảng quan hệ của server mới xếp người kia là địch. Đây không
// phải chi tiết phụ mà là luật của server: trong fnEnemy (knpcrelation.cpp),
// nhánh người-đấu-người bắt đầu bằng
//
//	if (npcThis.m_nPKFlag == emKPK_STATE_PRACTISE) return FALSE;
//
// tức một nhân vật đang ở chế độ luyện công thì KHÔNG AI là địch của nó, bất kể
// đối phương đang bật Đồ Sát hay không. Đứng yên ở luyện công là tự tước quyền
// đánh trả, nên đổi chế độ phải là việc đầu tiên chứ không phải việc cuối.
func (d *selfDefenseController) noteDamageWithoutObservedCast(self gsworld.Entity,
	now time.Time) {

	if d == nil || d.bot == nil || d.bot.world == nil || now.IsZero() {
		return
	}
	if !d.bot.config.CombatShadow || !d.bot.config.CombatCast {
		return
	}
	// Đã có kẻ tấn công đích danh từ gói chiêu thức thì giữ nguyên: danh tính
	// đọc thẳng từ gói bao giờ cũng chắc hơn suy ra từ khoảng cách.
	if d.retaliationFresh(now) {
		return
	}
	if self.ID == 0 || !self.RegionVisible {
		return
	}
	// Máu tụt CHỈ là bằng chứng khi không có con quái nào giải thích được nó.
	//
	// Đây là chỗ lập luận cũ hỏng. Ghi chú bên trên nói hai vế (máu tụt) và (có
	// người chơi đứng gần) là bằng chứng độc lập, nên chập lại thì đủ. Trên bãi
	// LUYỆN CÔNG thì không: vế (1) đúng gần như liên tục vì quái đang đánh bot
	// suốt, nên phép AND thoái hoá về đúng vế (2) — "có một người lạ đứng trong
	// vòng 900 MPS". Người đó chỉ cần ĐỨNG ĐÓ là cả tổ đội bật PK.
	//
	// Đúng cái hiện tượng vận hành báo: nick Administrator đứng cạnh toạ độ
	// train, không đánh ai, mà đội ShaoKahn vẫn chuyển chế độ PK.
	//
	// Vá bằng cách hỏi thêm: cú tụt máu này có con quái nào ở đủ gần để gây ra
	// không. Có thì đây là máu luyện công, không phải máu bị PK. Không có con
	// nào mà máu vẫn tụt thì vế (1) mới thật sự mang thông tin — đúng tình
	// huống bị phục kích mà đường đọc gói 93/133 còn đang mù.
	if d.npcDamagePlausible(self) {
		return
	}
	candidates := d.bot.world.NearbyEntities(gsworld.NearbyEntityQuery{
		Anchor:     self.Position,
		Radius:     selfDefenseDamageScanRadiusMPS,
		Limit:      selfDefenseDamageScanLimit,
		Generation: d.bot.world.MapGeneration(),
		MatchKind:  true,
		Kind:       1,
		ExcludeIDs: []uint32{self.ID},
	})
	for _, candidate := range candidates {
		if !d.plausibleAttacker(self, candidate) {
			continue
		}
		d.bot.log.Event("SELF_DEFENSE_DAMAGE_ATTACKER_INFERRED",
			"attacker_npc_id", candidate.ID, "attacker_player_id", candidate.PlayerID,
			"attacker_pk_mode", candidate.PKMode, "life_current", self.CurrentLife,
			"evidence", "life_drop_with_nearby_player", "outbound", false)
		d.noteLocalAttack(candidate.ID, candidate.PlayerID, now)
		return
	}
}

// selfDefenseNpcDamageRadiusMPS là tầm mà một con quái còn có thể vừa đánh trúng
// bot. Lấy rộng hơn tầm đánh thường một quãng cho độ trễ đồng bộ vị trí: server
// chỉ đồng bộ mỗi khung hình một npc cho mỗi region, nên toạ độ quái trong ảnh
// chụp có thể cũ vài giây.
const selfDefenseNpcDamageRadiusMPS = uint32(400)

// selfDefenseNpcDamageScanLimit chặn chi phí lượt quét. Chỉ cần biết CÓ hay
// KHÔNG, không cần đếm hết.
const selfDefenseNpcDamageScanLimit = 6

// npcDamagePlausible trả lời đúng một câu: có con quái nào đủ gần để vừa gây ra
// cú tụt máu này không.
//
// Không hỏi "bot có đang đánh nhau không" mà hỏi "có quái ở gần không", vì hai
// thứ đó lệch nhau đúng lúc cần nhất: một con quái đuổi theo và đánh bot trong
// khi bot đang chạy thì bộ điều khiển chiến đấu chưa ở trạng thái engaged, mà
// máu thì vẫn tụt.
func (d *selfDefenseController) npcDamagePlausible(self gsworld.Entity) bool {
	if d == nil || d.bot == nil || d.bot.world == nil {
		return false
	}
	nearby := d.bot.world.NearbyEntities(gsworld.NearbyEntityQuery{
		Anchor:     self.Position,
		Radius:     selfDefenseNpcDamageRadiusMPS,
		Limit:      selfDefenseNpcDamageScanLimit,
		Generation: d.bot.world.MapGeneration(),
		ExcludeIDs: []uint32{self.ID},
	})
	for _, entity := range nearby {
		// byKind 1 là người chơi; mọi giá trị khác là NPC.
		if entity.Kind == 1 || entity.ID == 0 {
			continue
		}
		if entity.Dead || entity.Reviving {
			continue
		}
		return true
	}
	return false
}

// plausibleAttacker lọc ứng viên bằng ĐÚNG những quan hệ mà server cũng loại
// trong fnEnemy. Giữ cho hai bên nói cùng một thứ ngôn ngữ: bot không bao giờ
// bật PK vì một người mà server sẽ không cho nó đánh.
func (d *selfDefenseController) plausibleAttacker(self, candidate gsworld.Entity) bool {
	if candidate.ID == 0 || candidate.ID == self.ID || candidate.Kind != 1 {
		return false
	}
	if !candidate.RegionVisible || candidate.Dead || candidate.Reviving || candidate.Protected {
		return false
	}
	// Cùng tổ đội thì không bao giờ là kẻ tấn công.
	if d.bot.phase6PartyMemberNpcID(candidate.ID) {
		return false
	}
	// Cùng tộc / cùng bang / cùng liên minh: fnTong, fnFamily và fnUnion đều
	// trả FALSE cho các cặp này, nên có bật PK cũng không đánh được nhau.
	if self.HasPlayerSync && candidate.HasPlayerSync {
		if self.KinID != 0 && self.KinID == candidate.KinID {
			return false
		}
		if self.TongID != 0 && self.TongID == candidate.TongID {
			return false
		}
		if self.UnionID != 0 && self.UnionID == candidate.UnionID {
			return false
		}
	}
	// Đối phương còn ở chế độ luyện công thì chính họ cũng không đánh được ai:
	// fnEnemy loại cặp này ở cả hai chiều. Máu tụt lúc này là do quái.
	if candidate.HasPKMode && candidate.PKMode == gspk.StatePractice {
		return false
	}
	// VÀ PHẢI ĐANG Ở TRẠNG THÁI CHIẾN ĐẤU.
	//
	// Đây là đường suy ra kẻ tấn công từ cú tụt máu, tức đường YẾU NHẤT trong
	// hai đường phát hiện — nó không đọc được danh tính từ gói nào, chỉ chọn
	// người đứng gần nhất còn hợp lệ. Đo trên log 31/08/2026, cả 35 lượt đánh
	// trả của toàn hạm đội đều đến từ đúng đường này
	// (SELF_DEFENSE_DAMAGE_ATTACKER_INFERRED = 35). Một suy luận yếu mà lại là
	// nguồn duy nhất thì mọi sai số của nó trở thành hành vi.
	//
	// fnEnemy đòi m_FightMode != 0 và !m_bProtected ở phía đối phương. Người
	// đang đứng ngoài trạng thái chiến đấu không hiện màu địch và server cũng
	// không cho ai đánh họ — nên họ không thể là người vừa đánh mình. Thiếu vế
	// này, một người lạ chỉ cần ĐỨNG trong vòng quét lúc bot bị quái cắn là cả
	// tổ đội chuyển chế độ PK.
	if !candidate.HasFightMode || !candidate.FightMode {
		return false
	}
	return true
}
