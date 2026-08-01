// Package bishop implements the packets exchanged with the Kiem The Bishop
// gateway before a bot connects to a game server.
package bishop

const (
	LoginProtocol              byte = 0x20
	RoleListProtocol           byte = 0x21
	CreateRoleRequestProtocol  byte = 0x21
	CreateRoleResponseProtocol byte = 0x22
	SelectRoleProtocol         byte = 0x23

	OldLoginPacketSize     = 203
	CreateRolePacketSize   = 37
	CreateRoleResponseSize = 39
)
