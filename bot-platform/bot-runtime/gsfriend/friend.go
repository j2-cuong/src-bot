// Package gsfriend builds and parses the native chat-friend protocol.
package gsfriend

import (
	"strings"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolApplyC2S       uint8 = 97  // c2s_chatapplyaddfriend
	ProtocolAcceptC2S      uint8 = 98  // c2s_chataddfriend
	ProtocolApplyS2C       uint8 = 110 // s2c_chatapplyaddfriend
	ProtocolAddedS2C       uint8 = 111 // s2c_chataddfriend
	ProtocolLoginNoNameS2C uint8 = 114 // s2c_chatloginfriendnoname
	ProtocolLoginNameS2C   uint8 = 115 // s2c_chatloginfriendname
	ProtocolOneDataS2C     uint8 = 116 // s2c_chatonefrienddata
	ProtocolOnlineS2C      uint8 = 117 // s2c_chatfriendonline
	ProtocolDeleteS2C      uint8 = 118 // s2c_chatdeletefriend
	ProtocolOfflineS2C     uint8 = 119 // s2c_chatfriendoffline
)

const (
	nameSize        = 32
	maxSentenceSize = 384
)

// Request is a native friend request forwarded by the GameServer.
type Request struct {
	SourcePlayerIndex uint32
	SourceName        string
	Message           string
}

// Added confirms that the server persisted a chat-friend relation.
type Added struct {
	PlayerID    uint32
	PlayerIndex uint32
	Name        string
}

// State is the authoritative friend data synchronized by the GameServer.
type State struct {
	PlayerID    uint32
	PlayerIndex uint32
	Name        string
	Online      bool
}

// BuildApply builds CHAT_APPLY_ADD_FRIEND_COMMAND. targetNPCID is the target's
// live world NPC id, not its persistent PlayerID.
func BuildApply(targetNPCID uint32, message string) []byte {
	message = strings.TrimSpace(message)
	if len(message) > maxSentenceSize-1 {
		message = message[:maxSentenceSize-1]
	}
	packet := make([]byte, 7+len(message))
	packet[0] = ProtocolApplyC2S
	gsprotocol.PutU16(packet, 1, uint16(len(packet)-1))
	gsprotocol.PutU32(packet, 3, targetNPCID)
	copy(packet[7:], message)
	return packet
}

// ParseRequest reads CHAT_APPLY_ADD_FRIEND_SYNC.
func ParseRequest(payload []byte) (Request, bool) {
	if len(payload) < 5+nameSize {
		return Request{}, false
	}
	request := Request{
		SourcePlayerIndex: gsprotocol.U32(payload, 1),
		SourceName:        gsprotocol.CString(payload, 5, nameSize),
	}
	if len(payload) > 5+nameSize {
		request.Message = gsprotocol.CString(payload, 5+nameSize, maxSentenceSize)
	}
	return request, request.SourcePlayerIndex != 0 && request.SourceName != ""
}

// BuildAccept builds CHAT_ADD_FRIEND_COMMAND using the transient Player-array
// index carried by the request packet.
func BuildAccept(sourcePlayerIndex uint32) []byte {
	packet := make([]byte, 5)
	packet[0] = ProtocolAcceptC2S
	gsprotocol.PutU32(packet, 1, sourcePlayerIndex)
	return packet
}

// ParseAdded reads CHAT_ADD_FRIEND_SYNC.
func ParseAdded(payload []byte) (Added, bool) {
	if len(payload) < 9+nameSize {
		return Added{}, false
	}
	added := Added{
		PlayerID:    gsprotocol.U32(payload, 1),
		PlayerIndex: gsprotocol.U32(payload, 5),
		Name:        gsprotocol.CString(payload, 9, nameSize),
	}
	return added, added.PlayerID != 0 && added.Name != ""
}

// ParseLoginNoName reads the compact login record sent before the server has
// supplied a display name.
func ParseLoginNoName(payload []byte) (State, bool) {
	if len(payload) < 9 {
		return State{}, false
	}
	state := State{
		PlayerID:    gsprotocol.U32(payload, 1),
		PlayerIndex: gsprotocol.U32(payload, 5),
	}
	state.Online = state.PlayerIndex != 0
	return state, state.PlayerID != 0
}

// ParseLoginName reads the length-prefixed login friend record.
func ParseLoginName(payload []byte) (State, bool) {
	if len(payload) < 11 {
		return State{}, false
	}
	wireLength := int(gsprotocol.U16(payload, 1)) + 1
	if wireLength > len(payload) || wireLength < 11 {
		return State{}, false
	}
	state := State{
		PlayerID:    gsprotocol.U32(payload, 3),
		PlayerIndex: gsprotocol.U32(payload, 7),
		Name:        gsprotocol.CString(payload, 11, wireLength-11),
	}
	state.Online = state.PlayerIndex != 0
	return state, state.PlayerID != 0 && state.Name != ""
}

// ParseOneData reads a complete single-friend update.
func ParseOneData(payload []byte) (State, bool) {
	if len(payload) < 9+nameSize {
		return State{}, false
	}
	state := State{
		PlayerID:    gsprotocol.U32(payload, 1),
		PlayerIndex: gsprotocol.U32(payload, 5),
		Name:        gsprotocol.CString(payload, 9, nameSize),
	}
	state.Online = state.PlayerIndex != 0
	return state, state.PlayerID != 0 && state.Name != ""
}

// ParsePresence reads an online notification for an existing friend.
func ParsePresence(payload []byte) (playerID, playerIndex uint32, ok bool) {
	if len(payload) < 9 {
		return 0, 0, false
	}
	playerID = gsprotocol.U32(payload, 1)
	playerIndex = gsprotocol.U32(payload, 5)
	return playerID, playerIndex, playerID != 0
}

// ParsePlayerID reads delete/offline notifications containing only a role ID.
func ParsePlayerID(payload []byte) (uint32, bool) {
	if len(payload) < 5 {
		return 0, false
	}
	playerID := gsprotocol.U32(payload, 1)
	return playerID, playerID != 0
}
