package botbehavior

import (
	"sort"
	"sync"
	"time"
)

// Mật Thất Du Long không có phòng trên MỌI GameServer.
//
// youlongmibao_mapmgr.lua:FindMap duyệt 28 map 1665..1692 nhưng chỉ nhận map
// nào thoả SubWorldID2Idx(nMapId) >= 0, tức map đó phải nằm TRÊN CHÍNH
// GameServer đang phục vụ nhân vật. Không có map nào thì JoinPlayer trả 0 và
// bot_youlong.lua ghi "native_join_rejected"; thoại của server nói thẳng ra
// cách sửa: "Mật thất du long ở đây đã đầy, vui lòng quay thành khác và thử
// lại".
//
// Đo trên phase18 (19/08/2026): 91 lượt ENTER, 83 lượt REJECTED
// detail=native_join_rejected và 8 lượt OK. Toàn bộ 11 nhân vật bị từ chối
// đang đứng ở map 8 (Ba Lăng Huyện); cả 8 nhân vật vào được đứng ở map 7, 23,
// 24 và 25. Không phải hết chỗ — MAX_MAP_PLAYERCOUNT là 30 mỗi map và cả phiên
// chỉ có 8 lượt vào — mà là GameServer của map 8 không có phòng Du Long nào.
//
// Bản cũ coi REJECTED là chốt ngày: ensureTerminalOutcome(outcomeFromLedger())
// rồi FINISH, nên nhân vật ở sai thành mất hẳn Du Long cả ngày và không bao giờ
// tự sửa được.

const (
	// youlongMapDenyTTL là thời gian một map bị coi là "GameServer này không có
	// phòng Du Long". Đủ dài để không thử lại liên tục, đủ ngắn để một lần khởi
	// động lại cụm GS thay đổi bố cục map vẫn được nhận ra trong ngày.
	youlongMapDenyTTL = 30 * time.Minute

	// youlongMaxRelocations là số lần đổi thành tối đa trong một ngày. Quá số
	// này thì chốt ngày lại thật: đi vòng quanh các thành cũng là đổi
	// GameServer, và mỗi lần đổi là một phiên đăng nhập mới cho máy chủ chịu.
	youlongMaxRelocations = 2
)

// youlongRelocateCandidates là các thành/thôn bot được phép chuyển tới để thử
// lại Mật Thất, xếp theo thứ tự cố định.
//
// Chỉ dùng 7 thành thị: bot_youlong.lua đòi GetMapType(nMapId) là "village"
// hoặc "city", và bảy thành lớn là nơi chắc chắn có NPC Du Long, đồng thời là
// đích Càn Khôn Phù/Xa Phu mà Traveler đã biết đường.
var youlongRelocateCandidates = [...]int32{23, 24, 25, 26, 27, 28, 29}

// processYoulongMapDenials dùng chung cho cả tiến trình: một nhân vật bị từ
// chối ở map nào thì cả hạm đội biết ngay, khỏi phải mỗi con tự đâm đầu vào một
// lần rồi mất một lượt Du Long.
var processYoulongMapDenials = struct {
	sync.RWMutex
	until map[int32]time.Time
}{until: make(map[int32]time.Time)}

// processYoulongMapAdmits là mặt kia của cùng một sổ: map nào đã có nhân vật
// vào được phòng. Ưu tiên chuyển tới đó thay vì bốc bừa một thành khác, để cả
// hạm đội hội tụ về các GameServer thật sự có phòng Du Long sau đúng một lần
// dò, chứ không phải mỗi con dò lại từ đầu.
var processYoulongMapAdmits = struct {
	sync.RWMutex
	until map[int32]time.Time
}{until: make(map[int32]time.Time)}

// noteYoulongMapDenied ghi nhận một map mà GameServer của nó không nhận vào
// phòng Du Long.
func noteYoulongMapDenied(mapID int32, now time.Time) {
	if mapID <= 0 {
		return
	}
	processYoulongMapDenials.Lock()
	processYoulongMapDenials.until[mapID] = now.Add(youlongMapDenyTTL)
	processYoulongMapDenials.Unlock()
}

// noteYoulongMapAdmitted xoá dấu từ chối khi một nhân vật vào được từ map này.
func noteYoulongMapAdmitted(mapID int32, now time.Time) {
	if mapID <= 0 {
		return
	}
	processYoulongMapDenials.Lock()
	delete(processYoulongMapDenials.until, mapID)
	processYoulongMapDenials.Unlock()
	processYoulongMapAdmits.Lock()
	processYoulongMapAdmits.until[mapID] = now.Add(youlongMapDenyTTL)
	processYoulongMapAdmits.Unlock()
}

// youlongMapAdmitted cho biết map này mới đây có nhân vật vào được phòng.
func youlongMapAdmitted(mapID int32, now time.Time) bool {
	if mapID <= 0 {
		return false
	}
	processYoulongMapAdmits.RLock()
	until, seen := processYoulongMapAdmits.until[mapID]
	processYoulongMapAdmits.RUnlock()
	return seen && now.Before(until)
}

// youlongMapDenied cho biết map này còn đang trong hạn bị từ chối không.
func youlongMapDenied(mapID int32, now time.Time) bool {
	if mapID <= 0 {
		return false
	}
	processYoulongMapDenials.RLock()
	until, seen := processYoulongMapDenials.until[mapID]
	processYoulongMapDenials.RUnlock()
	return seen && now.Before(until)
}

// youlongRelocateTarget chọn thành kế tiếp để thử lại.
//
// Tất định theo tên vai: hai nhân vật khác nhau đi hai thành khác nhau nên
// không dồn cả đàn vào một GameServer, nhưng cùng một nhân vật sau khi đăng
// nhập lại vẫn tính ra đúng thành cũ.
func youlongRelocateTarget(role string, currentMapID int32, now time.Time) (int32, bool) {
	candidates := make([]int32, 0, len(youlongRelocateCandidates))
	proven := make([]int32, 0, len(youlongRelocateCandidates))
	for _, mapID := range youlongRelocateCandidates {
		if mapID == currentMapID || youlongMapDenied(mapID, now) {
			continue
		}
		candidates = append(candidates, mapID)
		if youlongMapAdmitted(mapID, now) {
			proven = append(proven, mapID)
		}
	}
	if len(proven) != 0 {
		candidates = proven
	}
	if len(candidates) == 0 {
		return 0, false
	}
	sort.Slice(candidates, func(left, right int) bool { return candidates[left] < candidates[right] })
	index := int(parkSpotHash(role, currentMapID) % uint32(len(candidates)))
	return candidates[index], true
}

// reconcileRelocate quyết định có phải đổi thành trước khi mở một lượt Du Long
// mới không.
//
// Trả về (kết quả, true) khi bước đổi thành đang chiếm lượt; (rỗng, false) khi
// map hiện tại dùng được và reconcileIdle cứ chạy tiếp như cũ.
func (controller *YoulongController) reconcileRelocate(snapshot ServerSnapshot,
	day string, now time.Time) (TaskEvaluation, bool) {

	if controller == nil || controller.bot == nil || controller.bot.world == nil ||
		controller.bot.traveler == nil {
		return TaskEvaluation{}, false
	}
	currentMapID := controller.bot.world.MapTemplateID()
	if currentMapID <= 0 || !snapshot.Character.SafeZoneKnown {
		return TaskEvaluation{}, false
	}
	if controller.relocateTarget != 0 {
		if currentMapID == controller.relocateTarget {
			controller.relocateTarget = 0
			controller.relocations++
			controller.bot.traveler.Reset(now, "youlong_relocated")
			controller.event("YOULONG_RELOCATED", "map_id", currentMapID,
				"relocations", controller.relocations)
			return TaskEvaluation{}, false
		}
		return youlongEvaluation(TaskStatusReady, "youlong_relocate_due",
			"instance_server_unavailable", time.Time{}, day,
			[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}), true
	}
	if !youlongMapDenied(currentMapID, now) {
		return TaskEvaluation{}, false
	}
	if controller.relocations >= youlongMaxRelocations {
		controller.blockDay(day, "no_instance_server_reachable")
		return youlongEvaluation(TaskStatusDoneForPeriod, "youlong_day_terminal",
			"no_instance_server_reachable", time.Time{}, day, nil), true
	}
	target, found := youlongRelocateTarget(controller.config.Role, currentMapID, now)
	if !found {
		controller.blockDay(day, "no_instance_server_reachable")
		return youlongEvaluation(TaskStatusDoneForPeriod, "youlong_day_terminal",
			"no_instance_server_reachable", time.Time{}, day, nil), true
	}
	// Không cướp lượt của một hành trình khác đang bay.
	if controller.bot.mover != nil && controller.bot.mover.Busy() {
		return youlongEvaluation(TaskStatusParked, "youlong_relocate_wait_movement",
			"movement_in_progress", now.Add(taskPollInterval), day, nil), true
	}
	controller.relocateTarget = target
	controller.event("YOULONG_RELOCATE_REQUESTED", "from_map_id", currentMapID,
		"to_map_id", target, "relocations", controller.relocations)
	return youlongEvaluation(TaskStatusReady, "youlong_relocate_due",
		"instance_server_unavailable", time.Time{}, day,
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}), true
}

// stepRelocate đưa nhân vật sang thành khác bằng đúng Traveler mà
// RETURN_TO_HOME_MAP dùng (Càn Khôn Phù, rồi Xa Phu khi hết phù).
func (controller *YoulongController) stepRelocate(context TaskStepContext) TaskStepResult {
	if controller == nil || controller.relocateTarget == 0 {
		return youlongStep(TaskStatusWaitingExternal, "youlong_no_bounded_step",
			controller.phase.String(), controller.reconnectDeadline(), controller.day, nil)
	}
	if controller.bot == nil || controller.bot.world == nil || controller.bot.traveler == nil {
		controller.relocateTarget = 0
		return youlongStep(TaskStatusParked, "youlong_relocate_unavailable",
			"traveler_unavailable", context.Now.Add(taskPollInterval), controller.day, nil)
	}
	if controller.bot.world.MapTemplateID() == controller.relocateTarget {
		return youlongStep(TaskStatusCooldown, "youlong_relocate_arrived", "",
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	controller.bot.traveler.TickTo(context.Now, controller.relocateTarget)
	if err := controller.bot.traveler.TakeSendError(); err != nil {
		return youlongStep(TaskStatusFailedRetryable, "youlong_relocate_failed", err.Error(),
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	if retained, pending := controller.bot.organizationTravelWaitLeases(TaskIDYoulongInstance); pending {
		return youlongStep(TaskStatusWaitingReceipt, "youlong_relocate_pending",
			"travel_state_in_progress", context.Now.Add(taskPollInterval), controller.day, retained)
	}
	return youlongStep(TaskStatusCooldown, "youlong_relocate_talisman_pending", "",
		context.Now.Add(taskPollInterval), controller.day, nil)
}
