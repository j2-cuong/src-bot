package gschat

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolClient uint8 = gsprotocol.C2SChat
	ProtocolServer uint8 = gsprotocol.S2CChat

	fixedPacketBytes = 80
	nameFieldBytes   = 32
	maxMessageBytes  = 1024 // Includes the trailing NUL, matching old_src.
)

// Command is the byCmd value carried after tagExtendProtoHeader.
type Command uint8

const (
	CommandPrivate         Command = 32
	CommandChannel         Command = 33
	CommandOfflinePrivate  Command = 36
	CommandReceiverOffline Command = 37
)

// Channel is the old_src KE_CHANNEL_TYPE value.
type Channel int32

const (
	ChannelNearby Channel = 1
	ChannelWorld  Channel = 3
	// ChannelTeam là kênh TỔ ĐỘI (emKCHANNEL_TEAM = 6, kchanneldef.h:49).
	//
	// CỐ Ý KHÔNG nằm trong Supported(): bot không nhận lệnh qua kênh này.
	//
	// Lý do: một tin trên kênh tổ đội tới MỌI thành viên, nên mỗi bot nghe được
	// sẽ tự chạy cùng một việc. Với luồng nhường PT thì hậu quả là nhiều PT cùng
	// đá người cùng lúc chỉ vì một câu chát. Lệnh của người chơi phải đi bằng
	// CHÁT MẬT — nó tới đúng một bot, nên phạm vi tự đúng một PT.
	ChannelTeam Channel = 6
	ChannelTong   Channel = 7
	ChannelKin    Channel = 9
	ChannelGM     Channel = 11
)

func (channel Channel) Supported() bool {
	switch channel {
	case ChannelNearby, ChannelWorld, ChannelTong, ChannelKin:
		return true
	default:
		return false
	}
}

func (channel Channel) supportedInbound() bool {
	return channel.Supported() || channel == ChannelGM
}

func (channel Channel) String() string {
	switch channel {
	case ChannelNearby:
		return "nearby"
	case ChannelWorld:
		return "world"
	case ChannelTeam:
		return "team"
	case ChannelTong:
		return "tong"
	case ChannelKin:
		return "kin"
	case ChannelGM:
		return "gm"
	default:
		return fmt.Sprintf("channel_%d", channel)
	}
}

// Message contains only bounded conversational fields. It never retains the
// stream-owned packet buffer.
type Message struct {
	Command             Command
	Channel             Channel
	SourcePlayerID      uint32
	DestinationPlayerID uint32
	Sender              string
	Receiver            string
	Text                string
	WireBytes           int
}

type ParseError struct {
	Reason  string
	Command Command
	Channel Channel
	Bytes   int
}

func (err *ParseError) Error() string {
	if err == nil {
		return "chat parse error"
	}
	return fmt.Sprintf("chat packet rejected: %s", err.Reason)
}

func RejectReason(err error) string {
	var parseErr *ParseError
	if errors.As(err, &parseErr) && parseErr.Reason != "" {
		return parseErr.Reason
	}
	if err == nil {
		return ""
	}
	return "invalid_packet"
}

// Parse validates the complete dynamic S2C packet, including wLength and the
// trailing message NUL, before copying the bounded fields used by chat logic.
func Parse(packet gsprotocol.Packet) (Message, error) {
	payload := packet.Payload
	if packet.Protocol != ProtocolServer || len(payload) == 0 || payload[0] != ProtocolServer {
		return Message{}, parseFailure("wrong_protocol", 0, 0, len(payload))
	}
	if len(payload) < 4 {
		return Message{}, parseFailure("short_extend_header", 0, 0, len(payload))
	}
	command := Command(payload[3])
	wireLength := 1 + int(binary.LittleEndian.Uint16(payload[1:3]))
	if wireLength != len(payload) {
		return Message{}, parseFailure("length_mismatch", command, 0, len(payload))
	}

	switch command {
	case CommandChannel:
		return parseChannel(payload, command)
	case CommandPrivate:
		return parsePrivate(payload, command)
	default:
		return Message{}, parseFailure("unsupported_command", command, 0, len(payload))
	}
}

func parseChannel(payload []byte, command Command) (Message, error) {
	if len(payload) < fixedPacketBytes {
		return Message{}, parseFailure("short_channel_header", command, 0, len(payload))
	}
	channel := Channel(int32(binary.LittleEndian.Uint32(payload[36:40])))
	if !channel.supportedInbound() {
		return Message{}, parseFailure("unsupported_channel", command, channel, len(payload))
	}
	text, err := parseMessageText(payload, command, channel)
	if err != nil {
		return Message{}, err
	}
	sender, ok := parseFixedName(payload[44:76])
	if !ok {
		return Message{}, parseFailure("invalid_sender", command, channel, len(payload))
	}
	return Message{
		Command:        command,
		Channel:        channel,
		SourcePlayerID: binary.LittleEndian.Uint32(payload[40:44]),
		Sender:         sender,
		Text:           text,
		WireBytes:      len(payload),
	}, nil
}

func parsePrivate(payload []byte, command Command) (Message, error) {
	if len(payload) < fixedPacketBytes {
		return Message{}, parseFailure("short_private_header", command, 0, len(payload))
	}
	text, err := parseMessageText(payload, command, 0)
	if err != nil {
		return Message{}, err
	}
	sender, ok := parseFixedName(payload[12:44])
	if !ok {
		return Message{}, parseFailure("invalid_sender", command, 0, len(payload))
	}
	receiver, ok := parseFixedName(payload[44:76])
	if !ok {
		return Message{}, parseFailure("invalid_receiver", command, 0, len(payload))
	}
	return Message{
		Command:             command,
		SourcePlayerID:      binary.LittleEndian.Uint32(payload[4:8]),
		DestinationPlayerID: binary.LittleEndian.Uint32(payload[8:12]),
		Sender:              sender,
		Receiver:            receiver,
		Text:                text,
		WireBytes:           len(payload),
	}, nil
}

func parseMessageText(payload []byte, command Command, channel Channel) (string, error) {
	messageLength := int(int32(binary.LittleEndian.Uint32(payload[76:80])))
	if messageLength < 1 || messageLength > maxMessageBytes {
		return "", parseFailure("message_length_out_of_range", command, channel, len(payload))
	}
	if fixedPacketBytes+messageLength != len(payload) {
		return "", parseFailure("message_size_mismatch", command, channel, len(payload))
	}
	raw := payload[fixedPacketBytes:]
	if raw[len(raw)-1] != 0 {
		return "", parseFailure("message_missing_nul", command, channel, len(payload))
	}
	raw = raw[:len(raw)-1]
	if len(raw) == 0 {
		return "", parseFailure("empty_message", command, channel, len(payload))
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return "", parseFailure("embedded_nul", command, channel, len(payload))
	}
	if !utf8.Valid(raw) {
		return "", parseFailure("invalid_utf8", command, channel, len(payload))
	}
	text := strings.TrimSpace(string(raw))
	if text == "" || !conversationText(text) {
		return "", parseFailure("binary_or_control_text", command, channel, len(payload))
	}
	return text, nil
}

func parseFixedName(field []byte) (string, bool) {
	if len(field) != nameFieldBytes {
		return "", false
	}
	end := bytes.IndexByte(field, 0)
	if end <= 0 {
		// The legacy role buffer is CHAR[32], with valid names limited to 31
		// bytes. Requiring the terminator also rejects a truncated 32-byte name.
		return "", false
	}
	for _, value := range field[end+1:] {
		if value != 0 {
			// Hidden or stale bytes after the first terminator are never part of
			// a canonical role name and must not influence identity handling.
			return "", false
		}
	}
	field = field[:end]
	if len(field) == 0 || !utf8.Valid(field) {
		return "", false
	}
	name := strings.TrimSpace(string(field))
	if name == "" {
		return "", false
	}
	for _, char := range name {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) || char == unicode.ReplacementChar {
			return "", false
		}
	}
	return name, true
}

func conversationText(text string) bool {
	for _, char := range text {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) || char == unicode.ReplacementChar {
			return false
		}
	}
	return true
}

func parseFailure(reason string, command Command, channel Channel, bytes int) error {
	return &ParseError{Reason: reason, Command: command, Channel: channel, Bytes: bytes}
}

// BuildChannel creates exactly sizeof(KCHATPROTO_CHANNELCHAT)+nMsgLen bytes.
// The gateway field stays zeroed; this avoids the uninitialized stack bytes in
// the legacy client builder.
func BuildChannel(sourcePlayerID uint32, sender string, channel Channel, text string) ([]byte, error) {
	if sourcePlayerID == 0 {
		return nil, fmt.Errorf("chat source player id is unknown")
	}
	if !channel.Supported() {
		return nil, fmt.Errorf("unsupported chat channel %d", channel)
	}
	packet, err := newPacket(CommandChannel, text)
	if err != nil {
		return nil, err
	}
	if err := putFixedName(packet[44:76], sender); err != nil {
		return nil, fmt.Errorf("chat sender: %w", err)
	}
	binary.LittleEndian.PutUint32(packet[36:40], uint32(int32(channel)))
	binary.LittleEndian.PutUint32(packet[40:44], sourcePlayerID)
	return packet, nil
}

// BuildPrivate mirrors KChatChannel_Client::SendPrivateMsg. nDstPlayerID is
// deliberately zero because the GS resolves the receiver by szReceiver.
func BuildPrivate(sourcePlayerID uint32, sender, receiver, text string) ([]byte, error) {
	if sourcePlayerID == 0 {
		return nil, fmt.Errorf("chat source player id is unknown")
	}
	packet, err := newPacket(CommandPrivate, text)
	if err != nil {
		return nil, err
	}
	if err := putFixedName(packet[12:44], sender); err != nil {
		return nil, fmt.Errorf("chat sender: %w", err)
	}
	if err := putFixedName(packet[44:76], receiver); err != nil {
		return nil, fmt.Errorf("chat receiver: %w", err)
	}
	binary.LittleEndian.PutUint32(packet[4:8], sourcePlayerID)
	return packet, nil
}

func newPacket(command Command, text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	if text == "" || !utf8.ValidString(text) || !conversationText(text) {
		return nil, fmt.Errorf("invalid chat text")
	}
	messageLength := len(text) + 1
	if messageLength > maxMessageBytes {
		return nil, fmt.Errorf("chat text is %d bytes; maximum is %d", len(text), maxMessageBytes-1)
	}
	packet := make([]byte, fixedPacketBytes+messageLength)
	packet[0] = ProtocolClient
	binary.LittleEndian.PutUint16(packet[1:3], uint16(len(packet)-1))
	packet[3] = byte(command)
	binary.LittleEndian.PutUint32(packet[76:80], uint32(messageLength))
	copy(packet[fixedPacketBytes:], text)
	return packet, nil
}

func putFixedName(field []byte, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || len(name) >= nameFieldBytes {
		return fmt.Errorf("name must contain 1..%d UTF-8 bytes", nameFieldBytes-1)
	}
	for _, char := range name {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) || char == unicode.ReplacementChar {
			return fmt.Errorf("name contains unsafe Unicode data")
		}
	}
	copy(field, name)
	return nil
}
