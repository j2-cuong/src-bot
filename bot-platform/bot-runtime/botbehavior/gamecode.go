package botbehavior

import "kiemthe/bot-platform/bot-runtime/gstask"

// GameCodeSnapshot exposes only the server-owned values used by the deployed
// player/gamecode.lua challenges. Known flags prevent a guessed reply while
// the initial character snapshot is still incomplete.
type GameCodeSnapshot struct {
	PlayerID      uint32
	PlayerIDKnown bool
	Level         uint8
	LevelKnown    bool
	BindCoin      int32
	BindCoinKnown bool
	TotalMoney    int32
	MoneyKnown    bool
}

// GameCodeSnapshot returns a small allocation-free view of the latest
// authoritative character state.
func (b *Bot) GameCodeSnapshot() GameCodeSnapshot {
	var snapshot GameCodeSnapshot
	if b == nil {
		return snapshot
	}
	if b.character != nil {
		state := b.character.State()
		snapshot.Level = state.Level
		snapshot.LevelKnown = state.HasLevel
		if state.HasCash {
			snapshot.TotalMoney = int32(state.Cash + state.SaveMoney)
			snapshot.MoneyKnown = true
		}
	}
	if b.tasks != nil {
		snapshot.BindCoin, snapshot.BindCoinKnown = b.tasks.Value(gstask.BindCoinTaskID)
	}
	if b.world != nil {
		if self, known := b.world.Self(); known && self.PlayerID != 0 {
			snapshot.PlayerID = self.PlayerID
			snapshot.PlayerIDKnown = true
		}
	}
	return snapshot
}
