package botbehavior

import (
	"sort"
	"strings"
	"time"
)

// Soát trạng thái nhân vật một lần mỗi lần đăng nhập, rồi gỡ hạn chờ cũ của đúng
// những tác vụ còn dở.
//
// Vì sao cần: chạy lại loginprobe.exe không phải một lần reconnect. Hàng rào
// Phase8Checkpoint là bàn giao TRONG cùng tiến trình giữa hai phiên GS, nên sau
// khi tắt rồi bật lại tiến trình thì không có gì được bàn giao — đo trên log
// 18/08/2026: PHASE8_CHECKPOINT_RESTORED chỉ chạm 10/144 nhân vật ở phiên login
// lại, so với 22/22 ở phiên đầu.
//
// Phần đánh giá từng tác vụ vốn ĐÃ suy ra lại từ ảnh chụp có thẩm quyền mỗi nhịp,
// nên về nguyên tắc một nhân vật còn thiếu cường hoá sẽ tự được xét. Cái thiếu là
// hai thứ khác:
//
//  1. Không có một dòng log nào nói "nhân vật này còn thiếu gì" ở thời điểm đăng
//     nhập, nên không cách nào phân biệt "đã xét và thấy không cần làm" với "chưa
//     bao giờ được xét". Đo được hậu quả: 116/144 nhân vật (80,6%) không đưa nổi
//     ENHANCE_EQUIPMENT hay CRAFT_CURRENT_LEVEL_EQUIPMENT về READY trong 14 phút
//     của phiên login lại, mà log không nói vì sao.
//  2. Hạn chờ lùi và cờ NOT_APPLICABLE của nhịp trước vẫn còn hiệu lực. Với
//     RecheckInterval 3 giờ của nhóm bảo dưỡng, một tác vụ vừa bị đánh
//     NOT_APPLICABLE lúc ảnh chụp túi đồ chưa về sẽ ngủ tiếp 3 giờ.
//
// Bước soát này KHÔNG tự gửi gói và KHÔNG bắt tác vụ nào chạy. Nó chỉ báo cáo
// khoảng cách giữa trạng thái thật và hồ sơ mong muốn, rồi gọi RearmTask để nhịp
// Reconcile kế tiếp đánh giá lại từ đầu. Quyền quyết định vẫn thuộc reconcile của
// từng tác vụ và ảnh chụp của server.
const loginStateAuditSettle = 3 * time.Second

// loginStateGap là một khoảng cách đã đo được giữa trạng thái thật và hồ sơ.
type loginStateGap struct {
	task   TaskID
	detail string
	// aspirational đánh dấu khoảng cách CÒN VIỆC ĐỂ LÀM nhưng KHÔNG phải điều
	// kiện để nhân vật được coi là đủ tư cách hoạt động.
	//
	// Chỉ có đúng một loại như vậy: mười ô chiến đấu đã đủ +8 (mốc bắt buộc) mà
	// món thấp nhất chưa tới đích +12. Cường hoá tiếp là việc của tác vụ bảo
	// dưỡng ENHANCE_EQUIPMENT chạy nền, không phải cửa vào Mật Thất Du Long —
	// server chỉ đòi cấp 50 và đứng trong khu an toàn.
	//
	// Vì sao phải tách: trên phase14, YOULONG_INSTANCE_SESSION đỗ 1.309 lần với
	// block_reason="ENHANCE_EQUIPMENT:min_enhance=10" — nhiều hơn mọi lý do đỗ
	// khác cộng lại — và 0 lượt Du Long chạy trong 24 phút. Đích +12 là mục tiêu
	// của cả ngày; buộc nó thành điều kiện vào phòng là tự khoá hoạt động duy
	// nhất đang bật.
	aspirational bool
}

// blockingLoginStateGaps trả về những khoảng cách THẬT SỰ chặn: bỏ phần chỉ là
// mục tiêu. Bước soát đăng nhập vẫn đọc danh sách đầy đủ để rearm.
func blockingLoginStateGaps(gaps []loginStateGap) []loginStateGap {
	blocking := make([]loginStateGap, 0, len(gaps))
	for _, gap := range gaps {
		if gap.aspirational {
			continue
		}
		blocking = append(blocking, gap)
	}
	return blocking
}

func (b *Bot) auditLoginTaskState(snapshot ServerSnapshot, now time.Time) {
	if b == nil || b.scheduler == nil || b.loginStateAudited {
		return
	}
	// Chờ đúng những ảnh chụp mà bước soát này đọc. Soát sớm hơn thì mọi khoảng
	// cách đều là "chưa biết", và chính đó là cái bẫy đã làm 100% dòng
	// LOGIN_TASK_SNAPSHOT ghi kin_members=0 / tong_id=0 kể cả với nhân vật đang ở
	// trong tộc: ảnh chụp tổ chức về sau ảnh chụp đăng nhập.
	if !b.loginReady || !b.snapshotLogged || b.generation == 0 ||
		snapshot.Generation != b.generation || !snapshot.Character.LoginCompleted ||
		!snapshot.Character.Meta.Known || !snapshot.Character.IdentityKnown ||
		!snapshot.Character.LevelKnown || !snapshot.Inventory.Meta.Known ||
		!snapshot.Equipment.Meta.Known {
		return
	}
	if b.loginStateAuditDueAt.IsZero() {
		b.loginStateAuditDueAt = now.Add(loginStateAuditSettle)
		return
	}
	if now.Before(b.loginStateAuditDueAt) {
		return
	}
	// Còn nghi thức tổ chức đang chạy thì hoãn: rearm giữa một nghi thức đã đóng
	// băng là mở đường cho tác vụ khác chen vào giữa PT lập tộc.
	if b.organizer != nil && b.organizer.RitualActive() {
		b.loginStateAuditDueAt = now.Add(loginStateAuditSettle)
		return
	}
	b.loginStateAudited = true

	gaps := b.loginStateGaps(snapshot)
	rearmed := make([]string, 0, len(gaps))
	skipped := make([]string, 0, len(gaps))
	for _, gap := range gaps {
		if b.scheduler.RearmTask(gap.task, "login_state_audit") {
			rearmed = append(rearmed, string(gap.task))
			continue
		}
		skipped = append(skipped, string(gap.task))
	}
	details := make([]string, 0, len(gaps))
	for _, gap := range gaps {
		details = append(details, string(gap.task)+"="+gap.detail)
	}
	sort.Strings(details)
	if b.log != nil {
		b.log.Event("LOGIN_STATE_AUDIT",
			"generation", b.generation,
			"gaps", len(gaps),
			"gap_detail", strings.Join(details, ","),
			"rearmed", strings.Join(rearmed, ","),
			"already_eligible", strings.Join(skipped, ","),
			"level", snapshot.Character.Level,
			"map_id", snapshot.Character.MapID,
			"kin_id", snapshot.Organization.Kin.KinID,
			"tong_id", snapshot.Organization.Tong.TongID,
			"kin_known", snapshot.Organization.Kin.Meta.Known,
			"tong_known", snapshot.Organization.Tong.Meta.Known)
	}
}

// loginStateGaps liệt kê những việc mà ảnh chụp CHỨNG MINH là còn thiếu.
//
// Mỗi mục phải dựa trên một dữ kiện đo được từ ảnh chụp, không phải phỏng đoán:
// mục nào chỉ vì "chưa biết" thì không được coi là khoảng cách, vì nhịp Reconcile
// bình thường sẽ tự xử lý khi ảnh chụp về.
func (b *Bot) loginStateGaps(snapshot ServerSnapshot) []loginStateGap {
	gaps := make([]loginStateGap, 0, 8)

	// Dùng lại đúng bộ đo mà cổng hoạt động đang dùng, không tự dựng thước riêng:
	// profileSnapshotStatus là bên duy nhất biết mười ô chiến đấu nào còn thiếu,
	// ô nào chưa có thẩm quyền, ô nào còn dưới +8.
	_, missingSlots, _, underSlots := profileSnapshotStatus(snapshot)
	if len(missingSlots) != 0 {
		detail := "missing_slots=" + itoa(len(missingSlots))
		gaps = append(gaps, loginStateGap{TaskIDCraftCurrentEquipment, detail, false})
		gaps = append(gaps, loginStateGap{TaskIDEquipNewEquipment, detail, false})
	}
	if len(underSlots) != 0 {
		detail := "below_+8_slots=" + itoa(len(underSlots))
		gaps = append(gaps, loginStateGap{TaskIDEnhanceEquipment, detail, false})
		gaps = append(gaps, loginStateGap{TaskIDConvertCrystals, detail, false})
	}
	// Trên mốc +8 mà món thấp nhất chưa tới đích +12 thì vẫn còn việc cường hoá.
	//
	// Đo trên CombatMinEnhance chứ không MinEnhance. MinEnhance quét cả những ô
	// không cường hoá được (ngựa, Ngũ Hành Ấn, phi phong...) nên nó đứng ở 0 vĩnh
	// viễn, và điều kiện này khi đó mâu thuẫn với chính dòng ngay trên: underSlots
	// rỗng nghĩa là cả mười ô chiến đấu đều ≥ +8, không thể có món nào ở +0.
	//
	// Hậu quả của việc đo sai thước: nhân vật hoàn thiện nhất lại là nhân vật
	// đứng im lâu nhất. Log phase12 cho AdaWong đỗ Du Long với
	// block_reason="ENHANCE_EQUIPMENT:min_enhance=0", và cả hạm đội có 105 lần
	// YOULONG_PROGRESSION_GRACE_EXPIRED — tức 105 lần phải chờ đủ 45 phút ân hạn
	// rồi cổng mới mở.
	if snapshot.Equipment.CombatEnhanceKnown && len(missingSlots) == 0 && len(underSlots) == 0 &&
		snapshot.Equipment.CombatMinEnhance < normalEquipmentEnhanceTarget {
		detail := "min_enhance=" + itoa(int(snapshot.Equipment.CombatMinEnhance))
		gaps = append(gaps, loginStateGap{TaskIDEnhanceEquipment, detail, true})
		gaps = append(gaps, loginStateGap{TaskIDConvertCrystals, detail, true})
	}
	// Chuyển cường hoá: server đã tự xác nhận là còn chuyển được.
	if snapshot.Equipment.CanTransferEnhance || snapshotNeedsEnhancementTransfer(snapshot) {
		gaps = append(gaps, loginStateGap{TaskIDTransferEnhancement, "can_transfer_enhance=true", false})
	}
	if snapshot.Equipment.DamagedCount > 0 {
		gaps = append(gaps, loginStateGap{TaskIDRepairEquipment,
			"damaged_worn_items=" + itoa(snapshot.Equipment.DamagedCount), false})
	}
	// Phi phong: chỉ tính khi đã BIẾT ô phi phong đang trống.
	if b.config.allowsTask(taskCapabilityMantle) {
		if equipped, known := b.mantleWorn(); known && !equipped {
			gaps = append(gaps, loginStateGap{TaskIDBuyMantle, "mantle_slot_empty=true", false})
		}
	}
	// Tộc và bang: chỉ tính khi ảnh chụp tổ chức đã có thẩm quyền, nếu không thì
	// kin_id=0 chỉ có nghĩa "ảnh chụp chưa về" — và đó chính là cái bẫy đã làm
	// 100% dòng LOGIN_TASK_SNAPSHOT ghi kin_members=0.
	if snapshot.Organization.Meta.Known && snapshot.Organization.Kin.Meta.Known {
		if !snapshot.Organization.Kin.HasKin {
			gaps = append(gaps, loginStateGap{TaskIDClanJoinCreateTeam, "kin_id=0", false})
			gaps = append(gaps, loginStateGap{TaskIDClanCreate, "kin_id=0", false})
		}
		if snapshot.Organization.Tong.Meta.Known && !snapshot.Organization.Tong.HasTong {
			gaps = append(gaps, loginStateGap{TaskIDGuildJoinCreateTeam, "tong_id=0", false})
			gaps = append(gaps, loginStateGap{TaskIDGuildCreate, "tong_id=0", false})
		}
	}
	return gaps
}
