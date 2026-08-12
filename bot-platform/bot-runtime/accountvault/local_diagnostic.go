//go:build !release

package accountvault

import (
	"fmt"

	"kiemthe/bot-platform/bot-runtime/accounts"
)

// OpenLocal loads the raw development catalog without a build key. The
// password-change journal remains machine-protected local state.
func OpenLocal(catalogPath, journalPath string) (*Vault, error) {
	records, err := accounts.LoadFile(catalogPath)
	if err != nil {
		return nil, fmt.Errorf("load local account catalog: %w", err)
	}
	protector, err := newEmbeddedProtector()
	if err != nil {
		return nil, err
	}
	packed, err := packEmbedded(records, protector)
	if err != nil {
		return nil, fmt.Errorf("prepare local account catalog: %w", err)
	}
	defer clear(packed)
	return openEmbedded(packed, len(records), journalPath, protector, machineProtector{})
}
