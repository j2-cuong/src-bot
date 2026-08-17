package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/adminqueue"
)

// AdminOperations is the bot-only server bridge used for exact deficits and
// idempotent daily grants. Implementations must validate every operation again
// on the GameServer side.
type AdminOperations interface {
	MarkOnline(role string, now time.Time)
	MarkOffline(role string, now time.Time)
	RequestLifeSkillRecipe(role string, recipeID uint16, now time.Time) (string, error)
	RequestPartyDailyResource(role string, teamNumber uint16, now time.Time) (string, error)
	RequestCraftGoodsCash(role string, shopID, goodsID, count int, now time.Time) (string, error)
	RequestCraftGoodsTargetBatch(role string, goods []adminqueue.CraftGoodsTarget,
		now time.Time) (string, error)
	RequestRecycleCraftItems(role string, itemIDs []uint32, now time.Time) (string, error)
	RequestKimTe(role string, equipmentID uint32, now time.Time) (string, error)
	RequestCrystalExchange(role string, fromLevel, toLevel, bind, batches int, now time.Time) (string, error)
	RequestEnhanceEquipmentDirect(role string, equipmentID uint32, fromEnhance, targetEnhance uint8,
		crystalIDs []uint32, now time.Time) (string, error)
	RequestEnhanceTransferDirect(role string, oldID, newID uint32, expectedEnhance uint8, now time.Time) (string, error)
	// RequestResetSkillPoint xin tẩy tủy. expected_level/faction/route chặn yêu
	// cầu cũ tới muộn; generation chặn trùng lặp qua restart (spec 03 §3.4).
	RequestResetSkillPoint(role string, level, faction, route uint8, buildVersion string,
		generation uint64, now time.Time) (string, error)
	// RequestSkillBookPurchase xin server phát mật tịch đúng bậc cho cấp hiện
	// tại (spec 03 §5.2).
	RequestSkillBookPurchase(role string, faction, route uint8, level byte, now time.Time) (string, error)
	// RequestSkillBookTrain runs the server-owned bounded fast-training flow on
	// the currently equipped manual (spec 03 SS5.3).
	RequestSkillBookTrain(role string, now time.Time) (string, error)
	RequestResetPKValue(role string, expected int32, generation uint64, now time.Time) (string, error)
	// RequestRallyTeleport nhờ GameServer dời nhân vật sang toạ độ tập kết PK.
	// Toạ độ là MPS thế giới; đổi bản đồ chỉ server làm được nên phải đi qua
	// cầu này thay vì gửi gói di chuyển.
	RequestRallyTeleport(role string, mapID, x, y int32, now time.Time) (string, error)
	// RequestRallyRevive nhờ GameServer hồi sinh nhân vật TẠI CHỖ trên chiến
	// trường, không dời vị trí. Chết thì hồi sinh rồi chạy bộ ra đánh tiếp, giống
	// cơ chế Tống Kim; chỉ hoạt động săn boss mới được dùng Càn Khôn Phù.
	RequestRallyRevive(role string, mapID int32, now time.Time) (string, error)
	// RequestMantleLadderRefresh nhờ GameServer mở một lượt phi phong cho cả hạm
	// đội. Xem adminqueue.OpMantleLadderRefresh: cấp bậc phi phong lấy từ Xếp
	// Hạng tài phú, mà xếp hạng là dữ liệu toàn cụm nên chỉ Gamecenter làm mới
	// được.
	RequestMantleLadderRefresh(role, runID string, epoch uint64, now time.Time) (string, error)
	RequestDuLongReputeConvert(role, periodKey string, tokenLevel, camp, class uint8,
		generation uint64, now time.Time) (string, error)
	NextActivityBuyback(role string, now time.Time) (adminqueue.ActivityBuybackCandidate, bool, string)
	RequestActivityBuybackDay(role string, candidate adminqueue.ActivityBuybackCandidate,
		now time.Time) (string, error)
	PublishDefenseIncident(incident adminqueue.DefenseIncident, now time.Time) (string, error)
	ActiveDefenseIncident(now time.Time) (adminqueue.DefenseIncident, bool)
	OperationStatus(requestID string) (status, detail string, found bool)
}

// ActivityBuybackEffectReader is optional so older bridge implementations fail
// closed in WAITING_RECEIPT instead of weakening the AdminOperations contract.
type ActivityBuybackEffectReader interface {
	ActivityBuybackEffectPhase(role, requestID string, now time.Time) (phase int, found bool)
}
