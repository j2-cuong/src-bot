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

// teamStatusStaleAfter là lúc một mảnh shard bị coi là CŨ. Dòng của nó vẫn
// được ghép vào, nhưng có dấu để admin biết số liệu chưa được làm mới.
const teamStatusStaleAfter = 6 * teamStatusInterval

// teamStatusDropAfter là lúc một mảnh shard bị BỎ HẲN, coi như shard đó đã tắt.
//
// Cửa sổ cũ là 3×5=15 giây, quá hẹp: một shard đang bị ép RAM hoặc đang gom
// snapshot có thể trượt nhịp ghi lâu hơn thế, và khi đó shard còn lại ghép
// file tổng mà thiếu toàn bộ team của shard kia — đúng cảnh danh sách "Thao
// tác với Team" bị thiếu team dù bot vẫn đang online.
const teamStatusDropAfter = 24 * teamStatusInterval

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

// teamStatusHeader noi them hai cot o CUOI, khong doi hai cot cu.
//
// Thu tu cot la hop dong voi The Admin: menu cu doc cot 1 (Target) va cot 2
// (Description). Them cot moi vao cuoi thi ban Lua cu van chay y nguyen, con ban
// moi doc them duoc PlayerID cua doi truong - thu ma GM.tbGMRole:SendMeThere doi
// hoi va khong suy ra duoc tu ten.
const teamStatusHeader = "Target\tDescription\tLeaderPlayerId\tLeader\tLeaderMapId\n"

// writeTeamStatus ghi một lần. Lỗi không làm chết tiến trình: đây chỉ là
// thông tin hiển thị cho admin, không phải một kênh điều khiển bot.
func writeTeamStatus(queueDirectory string) {
	summaries := runtimeCoordinator.TeamSummaries()
	var builder strings.Builder
	builder.WriteString(teamStatusHeader)
	for _, summary := range summaries {
		target := fmt.Sprintf("TEAM:%d", summary.TeamID)
		description := summary.Describe()
		leader := summary.Leader
		if leader == "" {
			leader = "-"
		}
		if strings.ContainsAny(leader, "\t\r\n") {
			continue
		}
		if strings.ContainsAny(target, "\t\r\n") || strings.ContainsAny(description, "\t\r\n") {
			// Tên tộc/bang trong catalog đã được kiểm ở BuildCatalog, không bao
			// giờ tới đây; chặn lại để không ghi một dòng TSV vỡ nếu có gì lạ.
			continue
		}
		fmt.Fprintf(&builder, "%s\t%s\t%d\t%s\t%d\n",
			target, description, summary.LeaderPlayerID, leader, summary.LeaderMapID)
	}

	path := filepath.Join(queueDirectory, teamStatusFileName)
	if err := publishShardStatus(path, teamStatusHeader, builder.String()); err != nil {
		fmt.Fprintf(stderrTarget, "TEAM_STATUS_WRITE_ERROR path=%q error=%q\n", path, clean(err))
	}
}

// writeKinStatus ghi trạng thái TỔNG QUÁT của mọi tộc (kể cả đã lập xong từ
// lâu), gồm tiến độ hảo hữu — mục "Danh sách Bang - Tộc" trong Thẻ Admin đọc
// file này. Dạng bảng có đủ cột để Lua dựng menu phân cấp Bang -> Tộc ->
// chi tiết: bang nào, tộc nào trong bang, tộc đã lập chưa, thành viên thực tế
// trên server bao nhiêu, theo data cấu hình bao nhiêu.
//
// kinStatusHeader giu nguyen 6 cot cu roi noi them o CUOI - cung ly do voi
// teamStatusHeader.
const kinStatusHeader = "Tong\tKin\tLeader\tCreated\tRoster\tConfigured\t" +
	"LeaderPlayerId\tInTong\tMaster\tMasterPlayerId\tOnlineIn\tOnlineMissing\n"

func writeKinStatus(queueDirectory string) {
	summaries := runtimeCoordinator.KinSummaries()
	var builder strings.Builder
	builder.WriteString(kinStatusHeader)
	for _, summary := range summaries {
		fields := []string{summary.TongName, summary.Name, summary.Leader, summary.MasterName}
		invalid := false
		for _, field := range fields {
			if strings.ContainsAny(field, "\t\r\n") {
				invalid = true
				break
			}
		}
		if invalid {
			// Tên bang/tộc trong catalog đã được kiểm ở BuildCatalog, không bao
			// giờ tới đây; chặn lại để không ghi một dòng TSV vỡ nếu có gì lạ.
			continue
		}
		created := 0
		if summary.Created {
			created = 1
		}
		inTong := 0
		if summary.InTong {
			inTong = 1
		}
		master := summary.MasterName
		if master == "" {
			master = "-"
		}
		fmt.Fprintf(&builder, "%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%s\t%d\t%d\t%d\n",
			fields[0], fields[1], fields[2], created,
			summary.RosterCount, summary.ConfiguredCount,
			summary.LeaderPlayerID, inTong, master, summary.MasterPlayerID,
			len(summary.OnlineMembers), len(summary.MissingMembers))
	}

	path := filepath.Join(queueDirectory, kinStatusFileName)
	if err := publishShardStatus(path, kinStatusHeader, builder.String()); err != nil {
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
		if statErr != nil {
			continue
		}
		age := now.Sub(info.ModTime())
		if age > teamStatusDropAfter {
			fmt.Fprintf(stderrTarget, "TEAM_STATUS_SHARD_DROPPED path=%q shard=%d age_seconds=%d\n",
				candidate, index, int(age.Seconds()))
			continue
		}
		data, readErr := os.ReadFile(candidate)
		if readErr != nil {
			continue
		}
		body := strings.TrimPrefix(string(data), header)
		if age > teamStatusStaleAfter {
			body = markStaleStatusRows(body, index, age)
		}
		merged.WriteString(body)
	}
	return writeStatusAtomic(path, merged.String())
}

// markStaleStatusRows gắn dấu "dữ liệu cũ" vào cuối cột Description của mọi
// dòng thuộc một mảnh shard đã lâu không được ghi lại.
//
// Giữ dòng lại thay vì bỏ đi: cột Target vẫn dùng để giải tán team được, và
// một danh sách thiếu team khiến admin tưởng bot chưa lập team bao giờ — sai
// nhiều hơn là một danh sách có ghi rõ số liệu đang cũ.
func markStaleStatusRows(body string, shardIndex int, age time.Duration) string {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		// Dấu cũ phải là một CỘT RIÊNG, không nối vào cột cuối.
		//
		// Trước đây cột cuối của cả hai tệp đều là chuỗi mô tả nên nối thẳng vào
		// là vô hại. Từ khi org_kins.tsv có cột cuối là một con số (OnlineMissing)
		// thì nối vào biến nó thành "3 (shard 0, dữ liệu cũ 40s)" và tonumber phía
		// Lua trả nil — một dòng cũ sẽ hiện thành 0 người thay vì hiện đúng số cũ.
		lines[i] = fmt.Sprintf("%s\t(shard %d, dữ liệu cũ %ds)", line, shardIndex, int(age.Seconds()))
	}
	return strings.Join(lines, "\n")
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
