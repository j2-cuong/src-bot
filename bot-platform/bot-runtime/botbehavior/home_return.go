package botbehavior

import (
	"strings"
	"sync"
	"time"
)

const (
	homeReturnPollInterval    = time.Second
	homeReturnWatchdogBackoff = 30 * time.Minute

	// homeReturnMapSettle là thời gian nhân vật phải ĐỨNG YÊN trên một map mới
	// trước khi được phép rời nó để về thôn nhà.
	//
	// Vì sao cần: mọi controller sở hữu điểm đến (tuyến luyện cấp, sự kiện, Mật
	// Thất) đều mất toàn bộ ảnh chụp sau một lần đổi GameServer, nên ngay sau
	// khi tới nơi chúng KHÔNG thể chứng minh quyền sở hữu. Không có khoảng lặng
	// này thì RETURN_TO_HOME_MAP luôn thắng cuộc đua đó và kéo nhân vật đi ngược
	// lại trước khi bên kia kịp lên tiếng.
	homeReturnMapSettle = 45 * time.Second

	// Trần chống dao động: quá homeReturnThrashLimit chuyến về nhà trong
	// homeReturnThrashWindow thì tắt hẳn việc về nhà một lúc lâu.
	//
	// Đây là cái đáy cuối cùng, không phải bản sửa chính. Một nhân vật khoẻ mạnh
	// về nhà một hai lần mỗi phiên; mười lần trong mười phút luôn là dao động
	// với một controller khác, và mỗi vòng dao động qua biên GameServer là hai
	// phiên đăng nhập mới cho cả máy chủ chịu.
	homeReturnThrashLimit  = 4
	homeReturnThrashWindow = 10 * time.Minute
)

// homeReturnThrashMemory đếm chuyến về nhà theo TỪNG NHÂN VẬT trong cả tiến
// trình, không theo từng lượt vào game.
//
// Vì sao phải ra khỏi Bot: bộ đếm cũ nằm trên Bot, mà Bot dựng lại mỗi lần vào
// game. Chính cái dao động mà nó phải chặn lại là thứ sinh ra lượt vào game mới
// — mỗi lần đổi map qua biên GameServer là một SOAK_SESSION_END reason=
// gs_exchange rồi một Bot mới — nên bộ đếm bị xoá đúng mỗi vòng dao động và
// không bao giờ chạm được homeReturnThrashLimit.
//
// Đo trên log 25/08/2026: 511 lượt phiên cho 144 nhân vật (3,55 lần vào game
// mỗi nhân vật trong 21 phút), 366/366 SOAK_SESSION_END mang reason=gs_exchange,
// nhân vật nặng nhất 41 lần đổi map — mà HOME_RETURN_THRASH_SUPPRESSED bắn
// ĐÚNG 0 LẦN. Một watchdog không bao giờ nổ thì bằng không có.
//
// Khoá theo tên nhân vật, đúng như progressionWaveMemory và ProcessMantleFleet.
var homeReturnThrashMemory = struct {
	mu    sync.Mutex
	trips map[string]homeReturnThrashRecord
}{trips: make(map[string]homeReturnThrashRecord)}

type homeReturnThrashRecord struct {
	windowStart    time.Time
	trips          int
	suppressedTill time.Time
}

// roleMapMemory nhớ map cuối cùng của TỪNG NHÂN VẬT, sống xuyên qua các lượt
// vào game.
//
// Đây là mảnh còn thiếu làm cho cả cái phanh chống dao động ở trên chưa bao giờ
// bóp được. Bot.onWorldSync chỉ đếm một chuyến về nhà khi map TRƯỚC ĐÓ khác
// thôn nhà và khác 0, mà `previous` lấy từ Bot.lastMapID — một trường của Bot,
// và Bot được dựng lại mỗi phiên TCP. Chuyến về nhà thì gần như luôn cắt qua
// biên GameServer (bãi luyện và thôn nhà nằm trên hai GS khác nhau), nên gói
// WORLD_SYNC đầu tiên của phiên mới luôn có previous = 0 và chuyến đó KHÔNG
// được đếm.
//
// Đo trên log 26/08/2026: 96 trong 219 dòng WORLD_MAP_CHANGED mang
// from_map_id=0. Nhân vật 3bd31184618b đi 24 -> 110 -> 24 -> 110 -> 24 -> 110
// -> 24 -> 110 trong sáu phút cuối, MỌI dòng đều from_map_id=0, và
// HOME_RETURN_THRASH_SUPPRESSED bắn đúng 1 lần trên toàn hạm đội. Mỗi vòng như
// vậy là hai phiên TCP mới — đó chính là "disconnect trong team ở Tiến Cúc Động
// trên GS4": không phải lỗi mạng, mà là nhân vật tự bay đi bay về.
//
// Khoá theo TÊN VAI, đúng như homeReturnThrashMemory ngay trên.
//
// [FIX_MAP_DESTINATION_OWNER 2026-09-04] Sổ này nay nhớ HAI map cuối, không một.
// Xem noteRoleMapChange để biết vì sao một map là không đủ.
var roleMapMemory = struct {
	mu   sync.Mutex
	maps map[string]int32
	// prior là map TRƯỚC map cuối. Hai mốc là số tối thiểu để nhận ra một vòng
	// dao động A → B → A.
	prior map[string]int32
}{maps: make(map[string]int32), prior: make(map[string]int32)}

// rememberRoleMap ghi map hiện tại của một nhân vật.
func rememberRoleMap(role string, mapID int32) {
	role = strings.TrimSpace(role)
	if role == "" || mapID <= 0 {
		return
	}
	roleMapMemory.mu.Lock()
	defer roleMapMemory.mu.Unlock()
	if last, known := roleMapMemory.maps[role]; known && last != mapID {
		roleMapMemory.prior[role] = last
	}
	roleMapMemory.maps[role] = mapID
}

// [FIX_MAP_DESTINATION_OWNER 2026-09-04] roleMapReversal cho biết cú đổi map vừa
// rồi có phải một cú QUAY ĐẦU không: nhân vật vừa quay lại đúng map nó đứng hai
// lần đổi trước (A → B → A).
//
// VÌ SAO PHẢI ĐỔI CÁCH ĐẾM. Phanh chống dao động cũ chỉ đếm CHUYẾN VỀ NHÀ
// (noteHomeMapArrival, gọi khi `mapID == HomeMapID`). Nhưng một vòng dao động
// có HAI nửa — về thôn rồi lại lên bãi — và nửa thứ hai không được đếm. Với
// homeReturnThrashLimit = 4 trong 10 phút, phanh chỉ bóp sau TÁM lần đổi map,
// tức muộn gấp đôi mức người đọc mã tưởng.
//
// Đó đúng là điều đã xảy ra: nhân vật ThiênNhận về thị trấn lúc 20:45:14 rồi
// lên bãi lại lúc 20:45:15 — một giây — trong khi
// HOME_RETURN_THRASH_SUPPRESSED mãi 20:50 mới bắn, muộn hơn năm phút và sau
// hàng chục vòng.
//
// Đếm CÚ QUAY ĐẦU thì bắt được cả hai nửa bằng MỘT phép đo duy nhất, và nó
// không cần biết map nào là "nhà": chỗ nào có hai chủ cùng ra lệnh thì chỗ đó
// hiện ra. Một sự thật, một hàm (CLAUDE.md §5.2).
//
// Chỉ ĐỌC, không ghi — gọi được từ cả hai phía mà không sinh tác dụng phụ.
func roleMapReversal(role string, mapID int32) bool {
	role = strings.TrimSpace(role)
	if role == "" || mapID <= 0 {
		return false
	}
	roleMapMemory.mu.Lock()
	defer roleMapMemory.mu.Unlock()
	prior, known := roleMapMemory.prior[role]
	return known && prior == mapID
}

// recallRoleMap trả về map mà nhân vật này đứng lần cuối, kể cả khi lần đó
// thuộc một lượt vào game trước.
func recallRoleMap(role string) (int32, bool) {
	role = strings.TrimSpace(role)
	if role == "" {
		return 0, false
	}
	roleMapMemory.mu.Lock()
	defer roleMapMemory.mu.Unlock()
	mapID, known := roleMapMemory.maps[role]
	return mapID, known && mapID > 0
}

// noteHomeReturnThrash ghi một chuyến về nhà và cho biết có phải tắt việc về
// nhà lại không.
func noteHomeReturnThrash(role string, now time.Time) (suppressUntil time.Time, tripped bool) {
	role = strings.TrimSpace(role)
	if role == "" {
		return time.Time{}, false
	}
	homeReturnThrashMemory.mu.Lock()
	defer homeReturnThrashMemory.mu.Unlock()
	record := homeReturnThrashMemory.trips[role]
	if !record.windowStart.IsZero() && now.Sub(record.windowStart) > homeReturnThrashWindow {
		record.windowStart = time.Time{}
		record.trips = 0
	}
	if record.windowStart.IsZero() {
		record.windowStart = now
	}
	record.trips++
	if record.trips < homeReturnThrashLimit {
		homeReturnThrashMemory.trips[role] = record
		return time.Time{}, false
	}
	record.suppressedTill = now.Add(homeReturnWatchdogBackoff)
	record.windowStart = time.Time{}
	record.trips = 0
	homeReturnThrashMemory.trips[role] = record
	return record.suppressedTill, true
}

// homeReturnSuppressedFor đọc lại lệnh tắt của nhân vật, kể cả khi lệnh đó được
// ghi ở một lượt vào game trước.
func homeReturnSuppressedFor(role string, now time.Time) time.Time {
	role = strings.TrimSpace(role)
	if role == "" {
		return time.Time{}
	}
	homeReturnThrashMemory.mu.Lock()
	defer homeReturnThrashMemory.mu.Unlock()
	record := homeReturnThrashMemory.trips[role]
	if record.suppressedTill.IsZero() {
		return time.Time{}
	}
	if !now.Before(record.suppressedTill) {
		record.suppressedTill = time.Time{}
		homeReturnThrashMemory.trips[role] = record
		return time.Time{}
	}
	return record.suppressedTill
}

// noteMapOscillation đếm một CÚ QUAY ĐẦU đã hoàn tất.
//
// [FIX_MAP_DESTINATION_OWNER 2026-09-04] Trước đây tên nó là noteHomeMapArrival
// và nó chỉ đếm nửa "về nhà" của mỗi vòng — xem roleMapReversal để biết vì sao
// nửa kia cũng phải đếm.
//
// Đếm ở chỗ ĐỔI MAP chứ không ở bước gửi phù: một chuyến bị cắt giữa chừng vì
// đổi GameServer vẫn phải tính, và chỉ có tín hiệu đổi map là chắc chắn tới nơi.
func (b *Bot) noteMapOscillation(now time.Time, mapID, previous int32) {
	if b == nil || b.config.HomeMapID <= 0 {
		return
	}
	until, tripped := noteHomeReturnThrash(b.role, now)
	if !tripped {
		return
	}
	b.homeReturnSuppressedUntil = until
	if b.log != nil {
		b.log.Event("HOME_RETURN_THRASH_SUPPRESSED",
			"trips", homeReturnThrashLimit,
			"window_seconds", int(homeReturnThrashWindow.Seconds()),
			"map_id", mapID, "from_map_id", previous,
			"home_map_id", b.config.HomeMapID,
			"until", until.Format(time.RFC3339),
			"outbound", false)
	}
}

func (b *Bot) reconcileHomeReturn(context TaskContext) TaskEvaluation {
	if b == nil || b.config.HomeMapID <= 0 {
		return taskNotApplicable("home_map_not_configured")
	}
	// Đọc lệnh tắt từ sổ chung của nhân vật: một lượt vào game mới KHÔNG được
	// xoá quyết định đã ghi ở lượt trước, nếu không thì dao động qua biên
	// GameServer tự xoá cái phanh của chính nó.
	if suppressed := homeReturnSuppressedFor(b.role, context.Now); !suppressed.IsZero() {
		b.homeReturnSuppressedUntil = suppressed
	}
	if context.Now.Before(b.homeReturnSuppressedUntil) {
		return TaskEvaluation{Status: TaskStatusCooldown,
			TriggerReason: "home_return_watchdog_backoff", BlockReason: "next_eligible_at",
			NextEligibleAt: b.homeReturnSuppressedUntil}
	}
	b.homeReturnSuppressedUntil = time.Time{}
	if b.world == nil || b.traveler == nil {
		return taskParked("home_travel_unavailable")
	}
	// [FIX_TELEPORT_CLIENT_STATE 2026-09-09] Kiểm tra về thành là read-only;
	// không tắt chiến đấu trước cả khi biết có cần dịch chuyển hay không.
	currentMapID := b.world.MapTemplateID()
	if currentMapID <= 0 {
		return taskWaitingData("current_map_unknown")
	}
	if currentMapID == b.config.HomeMapID {
		return taskNotApplicable("already_on_home_map")
	}
	onboardingRecovery := b.safeZoneWorkRecovery(context)
	homeTransaction := context.State.PendingOperation == "home_travel" &&
		b.traveler.targetMapID == b.config.HomeMapID
	if context.State.PendingOperation == "home_travel" &&
		(hasLeaseKind(context.State.HeldLeases, LeaseItem) ||
			hasLeaseKind(context.State.HeldLeases, LeaseDialog)) {
		if retained, pending := b.organizationTravelWaitLeases(TaskIDReturnHome); pending {
			// Travel is an active bounded operation. Poll it under the same stable
			// operation fence until the dialog/map snapshots confirm completion.
			return taskMovementPollingWithLeases(context, "home_travel_transaction_pending", retained)
		}
	}
	if activity, provided := activityStateFromSnapshot(context.Snapshot); provided && activity.Known && !activity.Normal() {
		return taskParked("activity_gate:" + string(activity.Gate))
	}
	// [FIX_COMBAT_HOME_PREEMPT 2026-09-12] Activity admission/transition is
	// checked first. Once that gate is normal, RETURN_TO_HOME_MAP is still a
	// background task and must not take movement between two combat casts.
	if b.phase6EngagedClaimed || b.phase6CombatAttemptPending() ||
		b.phase6FollowerCombatActive(context.Now) || b.phase6UnderLocalAttack(context.Now) {
		return taskParked("combat_active_home_return_deferred")
	}
	if b.lifecycleBlocked {
		return taskParked("character_lifecycle_blocked")
	}
	if b.onboardingProgressionBlocked() && !onboardingRecovery {
		return taskParked("onboarding_progression_blocked:" + b.onboarder.Phase())
	}
	if b.team != nil {
		teamMutation := b.organizer != nil && organizationTeamMutationPending(b.organizer, context.Now)
		if b.team.InTeam() && !onboardingRecovery && teamMutation {
			return taskParked("team_active")
		}
		if b.team.RequestPending() && !onboardingRecovery && homeTransaction {
			return taskParked("team_request_pending")
		}
		purpose := b.team.ReservedPurpose()
		if purpose != TeamPurposeNone && purpose != TeamPurposeNormalGroup && !onboardingRecovery {
			return taskParked("team_purpose_active:" + string(purpose))
		}
	}
	if b.organizer != nil {
		if (b.organizer.RitualActive() || b.organizer.pendingPlan != nil) && !onboardingRecovery {
			return taskParked("organization_workflow_active")
		}
		if pending, reason := b.organizer.TaskPending(context.Now); pending &&
			!onboardingRecovery && organizationMutationBlocksHomeReturn(reason) {
			return taskParked("organization_task_pending:" + reason)
		}
	}
	if b.planner != nil && (b.planner.Blocking() || b.planner.MandatoryPending(context.Now)) && !onboardingRecovery {
		return taskParked("skill_planner_active")
	}
	// Tuyến luyện cấp SỞ HỮU điểm đến khi nó đang chạy. Về nhà là việc của lúc
	// RẢNH, không phải một lệnh kéo song song.
	//
	// Vì sao phải chốt ở đây: cả hai bên đều dịch chuyển bằng Càn Khôn Phù qua
	// cùng một Traveler, và cả hai đều giữ LeaseMovement. Tuyến luyện cấp nhả
	// lease ngay khi chuyển sang phase following (nó chỉ còn bám đội trưởng),
	// và RETURN_TO_HOME_MAP chộp đúng khoảnh khắc đó để kéo nhân vật về thôn
	// nhà; nhịp sau tuyến luyện cấp lại kéo ra bãi luyện. Không bên nào sai
	// theo luật riêng của mình, nhưng hợp lại là một vòng dao động vô hạn.
	//
	// Đo trên phase16 (19/08/2026, 02:33-02:57, 144 nhân vật): 218 lượt map 2 ->
	// 101 và ĐÚNG 218 lượt 101 -> 2; 100/99 lượt cho cặp 6 <-> 105; 96/95 cho
	// cặp 5 <-> 104. Chuỗi nhân quả nằm nguyên trong log:
	// "training ... reason=travel_to_training_map target_map_id=101" -> tới nơi
	// sau 0,2 giây -> "RETURN_TO_HOME_MAP ... talisman_sent target_map=2" ->
	// "training ... new_state=waiting reason=scheduler_lease_owned_by_RETURN_TO_HOME_MAP".
	//
	// Hậu quả không chỉ là đi vòng vòng: mỗi lần đổi map sang máy chủ khác là
	// một lần đổi GameServer, tức một phiên TCP mới. 5 tài khoản dao động qua
	// biên máy chủ sinh 224/511 tổng số LOGIN_OK của cả phiên, và 265 lượt
	// SOAK_SESSION_END reason=gs_exchange — đúng hiện tượng "connect và
	// reconnect liên tục" người vận hành thấy.
	//
	// BlocksLeaderTeleport là ĐÚNG cái cổng đã dựng sẵn cho việc này: nó đang
	// chặn Càn Khôn Phù gọi về đội trưởng vì cùng một lý do, và nó chỉ đúng khi
	// admission còn hiệu lực nên có đáy — tuyến luyện cấp mất quyền tuyển là cổng
	// tự mở. onboardingRecovery vẫn thắng: một nhân vật chưa mặc xong đồ mà kẹt ở
	// map không an toàn thì về nhà mới là việc đúng.
	// OwnsDestination chứ không phải BlocksLeaderTeleport, và chỉ vế NHẬP MÔN
	// mới được miễn.
	//
	// BlocksLeaderTeleport trả false cho mọi THÀNH VIÊN (nó sinh ra để không
	// chặn Càn Khôn Phù gọi về đội trưởng), nên dùng nó ở đây tương đương với
	// việc không có cổng nào cả: chuyến về thôn kéo thẳng thành viên ra khỏi bãi
	// luyện giữa lúc đang train. Xem TrainingController.OwnsDestination để biết
	// số liệu.
	//
	// Vế "còn việc đồ mà đang ở ngoài vùng an toàn" của safeZoneWorkRecovery
	// KHÔNG được miễn cổng này: nó không hữu hạn — mỗi lượt chế đồ lại sinh
	// nguyên liệu mới để cường hoá — nên cho nó cầm phanh là mở đúng cái van
	// gây dao động. Vế nhập môn thì hữu hạn, và một nhân vật chưa mặc xong đồ
	// mà kẹt ngoài vùng an toàn thì về nhà mới là việc đúng.
	// "Chưa nhìn" không phải lý do để lật đổ tuyến luyện cấp.
	//
	// Cổng này cố ý nhường đường cho khởi tạo: một nhân vật chưa nhập môn thì về
	// thôn mới là việc đúng. Nhưng onboardingProgressionBlocked() cũng bật ở bước
	// wait_ready — bước CHỈ đang chờ ảnh chụp nhân vật, chưa kết luận gì. Mỗi lần
	// bàn giao GameServer là một lần quay lại bước đó, và trong cửa sổ vài giây
	// ấy chuyến về thôn giành được quyền kéo một nhân vật ĐANG ĐỨNG TRÊN BÃI
	// LUYỆN về nhà.
	//
	// Đo trên log 30/08/2026: BorisTepes (d8ae0e6a2c89) nhận chỗ đứng bãi luyện
	// map 110 lúc 20:33:09,512 rồi bị RETURN_TO_HOME_MAP chộp lúc 20:33:25,513 —
	// 16 giây sau, với result="Đạo Hương Thôn" và
	// lease_owner=ACTION,MOVEMENT,ITEM:RETURN_TO_HOME_MAP, trong khi MOVE bị chặn
	// bằng home_return_has_priority. Toàn hạm đội có 310 lượt
	// trigger_reason=onboarding_safe_zone_recovery_due. Đó là "phù về Đạo Hương
	// Thôn xong một lúc sau lại phù lên" ở mục 6.
	//
	// Xem Onboarder.WaitingForSnapshot. Các bước khởi tạo THẬT — đã mở hộp thoại,
	// đã gửi gói — vẫn thắng cổng này như cũ.
	// [FIX_WAIT_READY_KHONG_CHAN_DANH 2026-09-03] Vế "|| WaitingForSnapshot()"
	// đã chuyển vào chính onboardingProgressionBlocked, nên bỏ ở đây để một sự
	// thật chỉ còn một chỗ hỏi.
	if b.training != nil && b.training.OwnsDestination() && !b.onboardingProgressionBlocked() {
		return taskParked("training_route_owns_destination")
	}
	// Vừa tới map này thì chưa được đi ngay. Xem ghi chú ở homeReturnMapSettle.
	//
	// Không áp cho chuyến ĐANG BAY: một hành trình về nhà có thể đi qua map
	// trung gian, và cắt nó giữa chừng thì nhân vật kẹt lại ở đó.
	//
	// Việc DÂY CHUYỀN ĐỒ không được miễn khoảng lặng này, chỉ nhập môn mới được.
	//
	// safeZoneWorkRecovery đúng hai vế: nhập môn dở dang (hữu hạn, có kết thúc)
	// và "còn việc đồ mà đang đứng ngoài vùng an toàn". Vế thứ hai KHÔNG hữu
	// hạn: mỗi lượt chế đồ lại sinh ra nguyên liệu mới để cường hoá, nên
	// personalItemWorkActionable gần như luôn khác rỗng. Cho nó miễn khoảng
	// lặng là mở đúng cái van gây dao động: tuyến luyện cấp kéo ra bãi, vừa tới
	// nơi thì RETURN_TO_HOME_MAP kéo về thôn, và vì bãi luyện với thôn nhà nằm
	// trên hai GameServer khác nhau nên mỗi vòng là hai phiên TCP mới.
	//
	// Đo trên log 26/08/2026: 117 LOGIN_OK cho 36 nhân vật (nặng nhất 15 lần
	// trong 24 phút), 81/81 SOAK_SESSION_END mang reason=gs_exchange, và 26 dòng
	// ORG_TRAVEL_MAP_TIMEOUT của RETURN_TO_HOME_MAP đi từ map 108/110 về map 2.
	// Đó chính là "chạy lên bãi train bị disconnect" ở mục 5 — không phải lỗi
	// mạng, mà là nhân vật tự đổi map ngược trở lại ngay khi vừa tới.
	//
	// Nhân vật kẹt thật vẫn thoát được: chốt này chỉ hoãn 45 giây, còn
	// training_route_owns_destination phía trên vẫn nhường đường cho vế nhập môn.
	// Cùng một lý do với cổng ngay trên: bước wait_ready không được miễn khoảng
	// lặng sau khi đổi map, nếu không mỗi lần bàn giao GameServer lại mở đúng cái
	// van gây dao động mà khoảng lặng này sinh ra để đóng.
	if !b.onboardingProgressionBlocked() &&
		!homeTransaction && !b.mapChangedAt.IsZero() &&
		context.Now.Before(b.mapChangedAt.Add(homeReturnMapSettle)) {
		return TaskEvaluation{Status: TaskStatusCooldown,
			TriggerReason: "home_return_map_settle", BlockReason: "next_eligible_at",
			NextEligibleAt: b.mapChangedAt.Add(homeReturnMapSettle)}
	}
	if b.itemWorkflowInFlight() {
		return taskParked("item_workflow_active")
	}
	if b.phase6FollowerCombatActive(context.Now) || b.phase6EngagedClaimed {
		return taskParked("combat_active")
	}
	if context.State.PendingOperation == "home_travel" && b.traveler.targetMapID == b.config.HomeMapID {
		if retained, pending := b.organizationTravelWaitLeases(TaskIDReturnHome); pending {
			return taskMovementPollingWithLeases(context, "home_travel_pending", retained)
		}
	}
	if onboardingRecovery {
		return taskReadyWithLeases("onboarding_safe_zone_recovery_due",
			[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem})
	}
	return taskReady("idle_home_return_due")
}

// safeZoneWorkRecovery cho biết nhân vật ĐANG KẸT ngoài chỗ làm được việc.
//
// Vế nhập môn là bản cũ. Vế thứ hai là chỗ khép vòng của
// personalItemWorkActionable: dây chuyền đồ — đổi đồ, cường hoá, chuyển cường
// hoá, đổi huyền tinh — chỉ chạy được trên map an toàn, nên đứng ngoài bãi
// luyện với túi đầy huyền tinh là một thế khoá chết:
//
//	EQUIP/ENHANCE/CRAFT  PARKED  safe_zone_required
//	RETURN_TO_HOME_MAP   PARKED  training_route_owns_destination
//
// Đo trên log 25/08/2026: 40/144 nhân vật đứng ngoài vùng an toàn với cả dây
// chuyền đồ bị park, và 56 nhân vật bị chốt training_route_owns_destination
// chặn đường về. Không bên nào sai theo luật riêng, hợp lại thì vĩnh viễn không
// ai làm gì.
//
// Cho về nhà KHÔNG sinh dao động với tuyến luyện cấp, vì hai đầu bây giờ dùng
// CÙNG một thước đo: personalProgressionBlock cũng đọc personalItemWorkActionable
// nên chừng nào còn việc thì tuyến luyện cấp không tuyển nữa, và khi việc xong
// thì cả hai cùng thấy tín hiệu tắt.
func (b *Bot) safeZoneWorkRecovery(context TaskContext) bool {
	if b == nil || b.itemWorkflowSafeMap() {
		return false
	}
	if b.onboardingProgressionBlocked() {
		return true
	}
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return false
	}
	return b.botPersonalItemWorkActionable(snapshot) != ""
}

func organizationTeamMutationPending(organizer *Organizer, now time.Time) bool {
	if organizer == nil || !organizer.Active() {
		return false
	}
	if organizer.RitualActive() || organizer.pendingPlan != nil {
		return true
	}
	pending, reason := organizer.TaskPending(now)
	if !pending || !organizationTaskBlocksProgress(reason) {
		return false
	}
	return strings.HasPrefix(reason, "team_") || strings.Contains(reason, "founding_ritual") ||
		strings.Contains(reason, "release")
}

// organizationOpenEndedStates là các trạng thái QUAN SÁT của FSM tộc/bang: máy
// đứng ở đó không phải vì đang có giao dịch bay dở, mà vì nó cố ý ở lại canh
// chừng cho tới hết phiên.
//
// stepKinPostCreate và stepTongPostCreate KHÔNG BAO GIỜ chốt DONE khi vẫn còn
// nhân vật/tộc cấu hình chưa vào — đó là chủ ý, để người đăng nhập muộn vẫn
// được mời. Hệ quả là RoleTaskPending trả về "kin_invite_members",
// "kin_promote", "kin_assistant" hay "tong_invite_kins" gần như VĨNH VIỄN với
// mọi tộc trưởng và bang chủ.
//
// Coi những trạng thái đó là "đang có mutation, cấm về nhà" biến chúng thành
// một cái ghim: nhân vật bị bám đội trưởng kéo ra bãi luyện rồi ở lại đó tới
// hết phiên. Đo trên phase17 (19/08/2026): RETURN_TO_HOME_MAP của HồngTuyết đỗ
// ở organization_task_pending:tong_invite_kins từ 11:08:15 tới hết log, của
// TâyĐộc từ 11:16:30 — và cả hai đang ở map dã ngoại (104, 101) chứ không phải
// thôn nhà. Cộng với chốt vùng an toàn ở phía kia, hai bên khoá chết nhau.
//
// Chặn về nhà chỉ đúng với việc HỮU HẠN đang bay: nghi thức lập tộc/lập bang,
// giải tán PT nghi thức, trả lời một lời mời đang chờ. Những việc đó có hạn
// riêng và đổi map giữa chừng là hỏng thật.
var organizationOpenEndedStates = []string{
	"invite_members", "invite_kins", "promote", "assistant", "offices",
	"wait_self", "wait_party", "wait_kins",
}

func organizationMutationBlocksHomeReturn(reason string) bool {
	switch {
	// Hảo hữu không phải giao dịch: nó không mở hộp thoại, không giữ làn di
	// chuyển. Xem organizationTaskBlocksProgress.
	case organizationFriendshipReason(reason):
		return false
	case reason == "pending_reply", reason == "friend_reply":
		return true
	case strings.HasPrefix(reason, "kin_"), strings.HasPrefix(reason, "tong_"):
		for _, open := range organizationOpenEndedStates {
			if strings.Contains(reason, open) {
				return false
			}
		}
		return true
	case reason == "team_dismissing", reason == "team_orphaned_dismiss",
		strings.HasPrefix(reason, "team_relocate"):
		return true
	default:
		return false
	}
}

func (b *Bot) cancelHomeReturn(now time.Time, reason string) bool {
	if b == nil || b.scheduler == nil || b.traveler == nil {
		return false
	}
	state, exists := b.scheduler.State(TaskIDReturnHome)
	if !exists {
		return false
	}
	leases := b.scheduler.Leases()
	homeOwnsLease := leases.ActionLease.Owner == TaskIDReturnHome ||
		leases.MovementLease.Owner == TaskIDReturnHome ||
		leases.ItemLease.Owner == TaskIDReturnHome ||
		leases.DialogLease.Owner == TaskIDReturnHome
	if state.PendingOperation != "home_travel" && !homeOwnsLease {
		return false
	}
	b.traveler.Reset(now, reason)
	if !b.scheduler.cancelTask(TaskIDReturnHome, now, reason) {
		return false
	}
	b.syncMovementLease(now)
	if b.log != nil {
		b.log.Event("HOME_RETURN_CANCELLED", "reason", reason, "outbound", false)
	}
	return true
}

func (b *Bot) stepHomeReturn(context TaskStepContext) TaskStepResult {
	if b == nil || b.world == nil || b.traveler == nil || b.config.HomeMapID <= 0 {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "home_travel_unavailable"}
	}
	if b.world.MapTemplateID() == b.config.HomeMapID {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "home_map_reached", Result: b.config.HomeMapName}
	}
	b.traveler.TickTo(context.Now, b.config.HomeMapID)
	if err := b.traveler.TakeSendError(); err != nil {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "home_travel_failed", BlockReason: err.Error()}
	}
	if b.world.MapTemplateID() == b.config.HomeMapID || b.traveler.Arrived() {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "home_map_reached", Result: b.config.HomeMapName}
	}
	if retained, pending := b.organizationTravelWaitLeases(TaskIDReturnHome); pending {
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason: "home_travel_pending", NextEligibleAt: context.Now.Add(homeReturnPollInterval),
			BlockReason: "travel_state_in_progress", PendingOperation: "home_travel",
			RetainLeases: retained,
			Result:       b.config.HomeMapName}
	}
	return TaskStepResult{Status: TaskStatusCooldown,
		TriggerReason: "home_talisman_pending", NextEligibleAt: context.Now.Add(homeReturnPollInterval),
		Result: b.config.HomeMapName}
}
