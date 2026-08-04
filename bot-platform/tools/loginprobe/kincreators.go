package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kiemthe/bot-platform/bot-runtime/accounts"
)

const kinCreatorRosterFileName = "bot_kin_creators.tsv"

// publishKinCreatorRoster exports Kin ownership from the embedded account
// catalog. GameServer uses this local file to authorize the bot-only creation
// path without hard-coding accounts in Lua.
func publishKinCreatorRoster(queueDirectory string, records []accounts.Account, enabled bool) (int, error) {
	var builder strings.Builder
	builder.WriteString("KinName\tAccountName\tRoleName\n")

	count := 0
	seen := make(map[string]string)
	if enabled {
		for _, record := range records {
			if !record.IsKinLeader() {
				continue
			}

			kinName := strings.TrimSpace(record.KinName)
			accountName := strings.ToLower(strings.TrimSpace(record.Username))
			roleName := strings.TrimSpace(record.RoleName)
			if err := validateKinCreatorField("KinName", kinName); err != nil {
				return 0, err
			}
			if err := validateKinCreatorField("AccountName", accountName); err != nil {
				return 0, err
			}
			if err := validateKinCreatorField("RoleName", roleName); err != nil {
				return 0, err
			}

			key := strings.ToLower(kinName)
			if previous, exists := seen[key]; exists {
				if previous != accountName {
					return 0, fmt.Errorf("Kin %q has multiple creator accounts (%q and %q)",
						kinName, previous, accountName)
				}
				continue
			}
			seen[key] = accountName
			fmt.Fprintf(&builder, "%s\t%s\t%s\n", kinName, accountName, roleName)
			count++
		}
	}

	path := filepath.Join(queueDirectory, kinCreatorRosterFileName)
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(builder.String()), 0o600); err != nil {
		return 0, err
	}
	if err := os.Rename(temporary, path); err != nil {
		return 0, err
	}
	return count, nil
}

func validateKinCreatorField(name, value string) error {
	if value == "" {
		return fmt.Errorf("%s is empty", name)
	}
	if strings.ContainsAny(value, "\t\r\n") {
		return fmt.Errorf("%s %q contains a TSV control character", name, value)
	}
	return nil
}
