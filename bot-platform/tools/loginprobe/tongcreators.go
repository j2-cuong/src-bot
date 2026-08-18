package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kiemthe/bot-platform/bot-runtime/accounts"
)

const tongCreatorRosterFileName = "bot_tong_creators.tsv"

// publishTongCreatorRoster xuất danh bạ BANG CHỦ từ catalog tài khoản nhúng.
//
// GameServer dùng file này để mở đúng hai điều cho việc lập bang của đàn bot
// (Gameserver\script\tong\tongnpc.lua: DlgCreateTong):
//
//   - lập bang mà KHÔNG cần một tổ đội ba tộc trưởng. Server chỉ đòi một gia
//     tộc: Tong:CanCreateTong nhận #anKinId >= 1.
//   - bỏ mốc tích luỹ nạp thẻ (task 3028/1 >= 1000). Đó là chốt của máy chủ tư
//     nhân dành cho người chơi thật; bot không có bản ghi nạp nào nên chốt đó
//     chặn 100% lượt lập bang.
//
// Cùng khuôn với publishKinCreatorRoster để một người đọc quen file này đọc
// được cả file kia: khớp CẢ tài khoản lẫn tên nhân vật, nên một người chơi thật
// trùng tên bang cũng không lọt.
func publishTongCreatorRoster(queueDirectory string, records []accounts.Account, enabled bool) (int, error) {
	var builder strings.Builder
	builder.WriteString("TongName\tAccountName\tRoleName\n")

	count := 0
	seen := make(map[string]string)
	if enabled {
		for _, record := range records {
			// Bang chủ là tộc trưởng mang chức Bang chủ trong catalog.
			if !record.IsKinLeader() || record.KinLeaderOffice != accounts.TongOfficeMaster {
				continue
			}

			tongName := strings.TrimSpace(record.TongName)
			accountName := strings.ToLower(strings.TrimSpace(record.Username))
			roleName := strings.TrimSpace(record.RoleName)
			if tongName == "" {
				continue
			}
			if err := validateKinCreatorField("TongName", tongName); err != nil {
				return 0, err
			}
			if err := validateKinCreatorField("AccountName", accountName); err != nil {
				return 0, err
			}
			if err := validateKinCreatorField("RoleName", roleName); err != nil {
				return 0, err
			}

			key := strings.ToLower(tongName)
			if previous, exists := seen[key]; exists {
				if previous != accountName {
					return 0, fmt.Errorf("Tong %q has multiple master accounts (%q and %q)",
						tongName, previous, accountName)
				}
				continue
			}
			seen[key] = accountName
			fmt.Fprintf(&builder, "%s\t%s\t%s\n", tongName, accountName, roleName)
			count++
		}
	}

	path := filepath.Join(queueDirectory, tongCreatorRosterFileName)
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(builder.String()), 0o600); err != nil {
		return 0, err
	}
	if err := os.Rename(temporary, path); err != nil {
		return 0, err
	}
	return count, nil
}
