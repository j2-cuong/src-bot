// Package gsfriend builds and parses the native chat-friend protocol.
package gsfriend

import (
	"strings"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolApplyC2S  uint8 = 97  // c2s_chatapplyaddfriend
	ProtocolAcceptC2S uint8 = 98  // c2s_chataddfriend
	ProtocolApplyS2C  uint8 = 110 // s2c_chatapplyaddfriend
	ProtocolAddedS2C  uint8 = 111 // s2c_chataddfriend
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
	PlayerID   uint32
	PlayerIndex uint32
	Name       string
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
