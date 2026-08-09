package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// teamStatusFileName is the live status of every configured persistent bot team.
// và kênh cấp đồ (grants*.tsv) vì đây là một chiều NGƯỢC LẠI: Go ghi, Lua đọc,
// nhưng để HIỂN THỊ chứ không phải để cấp phát gì.
const teamStatusFileName = "org_teams.tsv"

// kinStatusFileName is the general state of every configured Kin.
// Cần file riêng vì hảo hữu chỉ chạy sau khi tộc đã lập xong, đúng lúc
// org_teams.tsv đã ngừng nhắc tới tộc đó.
const kinStatusFileName = "org_kins.tsv"

// teamStatusInterval là nhịp ghi lại file trạng thái team. Không cần dày: admin
// chỉ mở menu thỉnh thoảng, và mỗi tộc/bang chỉ đổi trạng thái vài giây một lần.
const teamStatusInterval = 5 * time.Second

// runTeamStatusWriter writes persistent team status periodically.
// queueDirectory, để mục "Thao tác với Team" trong Thẻ Admin đọc được. Dừng khi
// ctx bị huỷ (tiến trình đang tắt).
//
// Không chạy nếu phần tổ chức không bật: khi đó runtimeCoordinator luôn nil và
// danh sách luôn rỗng, ghi file liên tục chỉ tốn đĩa vô ích.
func runTeamStatusWriter(ctx context.Context, queueDirectory string) {
	if runtimeCoordinator == nil {
		return
	}
	ticker := time.NewTicker(teamStatusInterval)
	defer ticker.Stop()
	writeTeamStatus(queueDirectory)
	writeKinStatus(queueDirectory)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			writeTeamStatus(queueDirectory)
			writeKinStatus(queueDirectory)
		}
	}
}

// writeTeamStatus ghi một lần. Lỗi không làm chết tiến trình: đây chỉ là
// thông tin hiển thị cho admin, không phải một kênh điều khiển bot.
func writeTeamStatus(queueDirectory string) {
	summaries := runtimeCoordinator.TeamSummaries()
	var builder strings.Builder
	builder.WriteString("Target\tDescription\n")
	for _, summary := range summaries {
		target := fmt.Sprintf("TEAM:%d", summary.TeamID)
		description := summary.Describe()
		if strings.ContainsAny(target, "\t\r\n") || strings.ContainsAny(description, "\t\r\n") {
			// Tên tộc/bang trong catalog đã được kiểm ở BuildCatalog, không bao
			// giờ tới đây; chặn lại để không ghi một dòng TSV vỡ nếu có gì lạ.
			continue
		}
		fmt.Fprintf(&builder, "%s\t%s\n", target, description)
	}

	path := filepath.Join(queueDirectory, teamStatusFileName)
	if err := publishShardStatus(path, "Target\tDescription\n", builder.String()); err != nil {
		fmt.Fprintf(stderrTarget, "TEAM_STATUS_WRITE_ERROR path=%q error=%q\n", path, clean(err))
	}
}

// writeKinStatus ghi trạng thái TỔNG QUÁT của mọi tộc (kể cả đã lập xong từ
// lâu), gồm tiến độ hảo hữu — mục "Danh sách Tộc/Bang" trong Thẻ Admin đọc file
// này. Chỉ một cột Description vì đây là danh sách XEM, không có thao tác nào
// đi kèm (khác org_teams.tsv, có cột Target để gọi giải tán).
func writeKinStatus(queueDirectory string) {
	summaries := runtimeCoordinator.KinSummaries()
	var builder strings.Builder
	builder.WriteString("Description\n")
	for _, summary := range summaries {
		description := summary.Describe()
		if strings.ContainsAny(description, "\t\r\n") {
			continue
		}
		fmt.Fprintf(&builder, "%s\n", description)
	}

	path := filepath.Join(queueDirectory, kinStatusFileName)
	if err := publishShardStatus(path, "Description\n", builder.String()); err != nil {
		fmt.Fprintf(stderrTarget, "TEAM_STATUS_WRITE_ERROR path=%q error=%q\n", path, clean(err))
	}
}

func publishShardStatus(path, header, content string) error {
	if runtimeShardConfig.Count <= 1 {
		return writeStatusAtomic(path, content)
	}
	fragment := fmt.Sprintf("%s.shard-%02d-of-%02d", path,
		runtimeShardConfig.Index, runtimeShardConfig.Count)
	if err := writeStatusAtomic(fragment, content); err != nil {
		return err
	}
	lease, acquired, err := acquireProcessLease(path, "status-merge")
	if err != nil || !acquired {
		return err
	}
	defer lease.Close()

	var merged strings.Builder
	merged.WriteString(header)
	now := time.Now()
	for index := 0; index < runtimeShardConfig.Count; index++ {
		candidate := fmt.Sprintf("%s.shard-%02d-of-%02d", path, index, runtimeShardConfig.Count)
		info, statErr := os.Stat(candidate)
		if statErr != nil || now.Sub(info.ModTime()) > 3*teamStatusInterval {
			continue
		}
		data, readErr := os.ReadFile(candidate)
		if readErr != nil {
			continue
		}
		body := strings.TrimPrefix(string(data), header)
		merged.WriteString(body)
	}
	return writeStatusAtomic(path, merged.String())
}

func writeStatusAtomic(path, content string) error {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".loginprobe-status-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := temporary.WriteString(content); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return replaceDesiredStateFile(temporaryPath, path)
}
