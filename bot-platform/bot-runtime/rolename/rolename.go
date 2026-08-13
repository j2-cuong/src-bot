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
// mirrors the Windows server after CP_UTF8 conversion: UTF-16 values up to 255
// use one display cell and higher values use CharShowWidth=2. The raw name must
// also fit in the server's 32-byte NUL-terminated field.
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
		if value <= 255 {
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
