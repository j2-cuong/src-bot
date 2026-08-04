package bishop

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// CreateRoleResult is the decoded result of a Bishop create-role request.
type CreateRoleResult struct {
	RoleName   string
	Succeeded  bool
	FailReason byte
}

const (
	CreateRoleFailureNone byte = iota
	CreateRoleFailurePasswordInvalid
	CreateRoleFailureNotAllowed
	CreateRoleFailureUnknown
	CreateRoleFailureNameFiltered
	CreateRoleFailureNameExists
	CreateRoleFailureMaxRolesGateway
	CreateRoleFailureMaxRolesZone
)

// BuildCreateRolePacket builds the fixed-size legacy create-role request.
func BuildCreateRolePacket(roleName string, gender byte, nativePlace uint16) ([]byte, error) {
	if len(roleName) < 6 || len(roleName) > 31 || bytes.IndexByte([]byte(roleName), 0) >= 0 {
		return nil, errors.New("ROLE_NAME_LENGTH_INVALID")
	}
	if gender > 1 {
		return nil, errors.New("ROLE_GENDER_INVALID")
	}

	packet := make([]byte, CreateRolePacketSize)
	packet[0] = CreateRoleRequestProtocol
	packet[1] = gender
	packet[2] = 0 // series_none
	binary.LittleEndian.PutUint16(packet[3:5], nativePlace)
	copy(packet[5:37], roleName)
	return packet, nil
}

// ParseCreateRoleResponse decodes the fixed-size legacy create-role result.
func ParseCreateRoleResponse(payload []byte) (CreateRoleResult, error) {
	if len(payload) < CreateRoleResponseSize || payload[0] != CreateRoleResponseProtocol {
		return CreateRoleResult{}, fmt.Errorf("ROLE_CREATE_RESPONSE_INVALID_bytes_%d", len(payload))
	}

	name := payload[5:37]
	if end := bytes.IndexByte(name, 0); end >= 0 {
		name = name[:end]
	}
	result := CreateRoleResult{
		RoleName:   string(name),
		Succeeded:  payload[37] != 0,
		FailReason: payload[38],
	}
	return result, nil
}

// RoleCreateFailureName returns the symbolic legacy failure reason.
func RoleCreateFailureName(reason byte) string {
	switch reason {
	case CreateRoleFailureNone:
		return "NONE"
	case CreateRoleFailurePasswordInvalid:
		return "PASSWORD_INVALID"
	case CreateRoleFailureNotAllowed:
		return "NOT_ALLOWED"
	case CreateRoleFailureUnknown:
		return "UNKNOWN"
	case CreateRoleFailureNameFiltered:
		return "NAME_FILTERED"
	case CreateRoleFailureNameExists:
		return "NAME_EXISTS"
	case CreateRoleFailureMaxRolesGateway:
		return "MAX_ROLES_GATEWAY"
	case CreateRoleFailureMaxRolesZone:
		return "MAX_ROLES_ZONE"
	default:
		return "UNRECOGNIZED"
	}
}
