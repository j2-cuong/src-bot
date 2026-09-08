package botbehavior

// [FLOW_COMBAT_ACTIVITY_POLICY 2026-09-09] Quyết định theo map thực đang
// đứng, không để một thông báo boss/rally cũ tắt radar trên chiến trường.
func (b *Bot) radarWhileMoving() bool {
	if b == nil || b.world == nil {
		return false
	}
	mapID := b.world.MapTemplateID()
	return mapID == tongKimBattleMapID || baiHuTangMap(mapID) && !baiHuTangHallMap(mapID)
}
