package botbehavior

import "time"

// AdminOperations is the bot-only server bridge used for exact deficits and
// idempotent daily grants. Implementations must validate every operation again
// on the GameServer side.
type AdminOperations interface {
	MarkOnline(role string, now time.Time)
	MarkOffline(role string, now time.Time)
	RequestLifeSkillRecipe(role string, recipeID uint16, now time.Time) (string, error)
	RequestPartyDailyResource(role string, teamNumber uint16, now time.Time) (string, error)
	RequestCraftGoodsCash(role string, shopID, goodsID, count int, now time.Time) (string, error)
	RequestRecycleCraftItems(role string, itemIDs []uint32, now time.Time) (string, error)
	RequestKimTe(role string, equipmentID uint32, now time.Time) (string, error)
	RequestCrystalExchange(role string, fromLevel, toLevel, bind, batches int, now time.Time) (string, error)
	RequestEnhanceEquipmentDirect(role string, equipmentID uint32, fromEnhance, targetEnhance uint8,
		crystalIDs []uint32, now time.Time) (string, error)
	RequestEnhanceTransferDirect(role string, oldID, newID uint32, expectedEnhance uint8, now time.Time) (string, error)
	OperationStatus(requestID string) (status, detail string, found bool)
}
