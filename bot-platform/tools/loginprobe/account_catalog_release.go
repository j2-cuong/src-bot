//go:build release

package main

import "kiemthe/bot-platform/bot-runtime/accountvault"

func openAccountCatalog(journalPath string) (*accountvault.Vault, error) {
	return accountvault.Open(journalPath)
}
