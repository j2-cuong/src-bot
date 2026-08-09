// Package rolename defines character names that satisfy both the legacy
// Bishop packet and this server's display-width configuration.
package rolename

import (
	"errors"
	"unicode"
	"unicode/utf8"
)

const (
	MinCharacters         = 5
	MaxCharacters         = 14
	MinPacketBytes        = 6
	MaxPacketBytes        = 31
	MaxServerDisplayWidth = 16
)

var (
	ErrLength       = errors.New("ROLE_NAME_LENGTH_INVALID")
	ErrCharacters   = errors.New("ROLE_NAME_CHARACTERS_INVALID")
	ErrDisplayWidth = errors.New("ROLE_NAME_DISPLAY_WIDTH_INVALID")
)

// ValidateCreate accepts Unicode letters only. The display-width calculation
// is deliberately conservative for non-ASCII runes, and the raw name must fit
// in the server's 32-byte NUL-terminated field.
func ValidateCreate(name string) error {
	if !utf8.ValidString(name) || len(name) < MinPacketBytes || len(name) > MaxPacketBytes {
		return ErrLength
	}
	characterCount := utf8.RuneCountInString(name)
	if characterCount < MinCharacters || characterCount > MaxCharacters {
		return ErrLength
	}
	displayWidth := 0
	for _, value := range name {
		if !unicode.IsLetter(value) {
			return ErrCharacters
		}
		if value <= unicode.MaxASCII {
			displayWidth++
		} else {
			displayWidth += 2
		}
	}
	if displayWidth > MaxServerDisplayWidth {
		return ErrDisplayWidth
	}
	return nil
}
