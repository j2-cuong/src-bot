package main

import (
	"strings"

	"kiemthe/bot-platform/bot-runtime/botbehavior"
)

const (
	gameCodeLogin      byte = 0
	gameCodePing       byte = 1
	gameCodeActionLock byte = 2
)

// gameCodeValue mirrors Sever/Gameserver/script/player/gamecode.lua. Keep the
// arithmetic in int64, then apply the legacy 32-bit Number2Int result once.
func gameCodeValue(gameCodeType byte, account string, state botbehavior.GameCodeSnapshot) (int32, string, bool) {
	switch gameCodeType {
	case gameCodeLogin:
		s := "tt" + strings.ToLower(account)
		if len(s) < 2 {
			return 0, "account", false
		}
		value := int64(s[len(s)-2])*45678 + int64(s[len(s)-1])*56789*213 - int64(len(s))*110
		return int32(value), "", true
	case gameCodePing:
		if !state.BindCoinKnown {
			return 0, "bind_coin", false
		}
		if !state.MoneyKnown {
			return 0, "total_money", false
		}
		return int32(int64(state.BindCoin)*321 + int64(state.TotalMoney) + 123), "", true
	case gameCodeActionLock:
		if !state.PlayerIDKnown {
			return 0, "player_id", false
		}
		if !state.LevelKnown {
			return 0, "level", false
		}
		return int32(int64(state.PlayerID) + int64(state.Level)*123), "", true
	default:
		return 0, "unsupported_type", false
	}
}

func gameCodeTypeName(gameCodeType byte) string {
	switch gameCodeType {
	case gameCodeLogin:
		return "login"
	case gameCodePing:
		return "ping"
	case gameCodeActionLock:
		return "action_lock"
	default:
		return "unsupported"
	}
}

// Log the first success immediately for UAT, then only powers of two so a
// long-running session cannot turn frequent ping challenges into log spam.
func gameCodeReplyMilestone(count uint64) bool {
	return count != 0 && count&(count-1) == 0
}
