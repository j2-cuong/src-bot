//go:build !release

package main

import (
	"os"
	"path/filepath"

	"kiemthe/bot-platform/bot-runtime/accountvault"
)

func openAccountCatalog(journalPath string) (*accountvault.Vault, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return accountvault.OpenLocal(
		filepath.Join(filepath.Dir(executable), "data_account.txt"), journalPath)
}
