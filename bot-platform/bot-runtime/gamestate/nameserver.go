package gamestate

import (
	"context"
	"fmt"
	"strings"
)

// nameserverPreferredTable/Column là bảng+cột tên nhân vật THẬT của Goddess
// NameServer, đã đối chiếu trực tiếp trên DB server (`wsjx_nameserver`.`rolename`
// cột `RoleName`). Dò ưu tiên cặp này để không phụ thuộc vào heuristic; heuristic
// bên dưới chỉ là lưới đỡ khi server dùng schema khác.
const (
	nameserverPreferredTable  = "rolename"
	nameserverPreferredColumn = "RoleName"
)

// nameserverNameColumnCandidates là các tên cột "tên nhân vật" thường gặp trong
// DB wsjx_nameserver (schema của Goddess là nội bộ binary, không có .sql trong
// repo). Bot dò qua information_schema và dùng bảng+cột đầu tiên khớp.
//
// Nếu dò không ra (server khác schema) thì bỏ qua bước đối soát một cách an
// toàn: chỉ mất tính năng dọn state nhân vật đã xóa, không ảnh hưởng gì khác.
var nameserverNameColumnCandidates = []string{
	"szName", "name", "Name", "role_name", "roleName", "RoleName", "rolename", "cRoleName", "accName",
}

// nameserverReadCap là trần số dòng đọc một lần. Vượt trần thì KHÔNG được dùng
// tập đọc được để so khớp: một tập bị cắt cụt sẽ biến nhân vật thật thành "đã xóa".
const nameserverReadCap = 500000

// knownRoleNames đọc danh sách tên nhân vật mà nameserver đang quản lý.
//
// Trả về (danh sách, trusted, nil) khi dò thành công; (nil, false, err) khi
// không dò được. `trusted` = đã đọc đúng cặp bảng/cột chuẩn của Goddess
// (`rolename`.`RoleName`), tức KHÔNG phải đoán — người gọi được phép nới rào
// tỉ lệ an toàn khi tập này đáng tin.
func (store *Store) knownRoleNames(ctx context.Context) (map[string]struct{}, bool, error) {
	// 1) tìm (table, column) ứng viên: bảng có cột varchar/chuỗi tên khớp danh sách trên.
	tableQuery := "SELECT `TABLE_NAME`, `COLUMN_NAME` FROM `information_schema`.`COLUMNS` " +
		"WHERE `TABLE_SCHEMA` = ? AND `COLUMN_NAME` IN (" +
		"'" + strings.Join(nameserverNameColumnCandidates, "','") + "')"
	rows, err := store.db.QueryContext(ctx, tableQuery, store.cfg.NameserverDatabase)
	if err != nil {
		return nil, false, fmt.Errorf("probe nameserver schema: %w", err)
	}
	type tableColumn struct{ table, column string }
	candidates := make([]tableColumn, 0, 4)
	for rows.Next() {
		var candidate tableColumn
		if err := rows.Scan(&candidate.table, &candidate.column); err == nil {
			candidates = append(candidates, candidate)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(candidates) == 0 {
		return nil, false, fmt.Errorf("nameserver %s has no known name column", store.cfg.NameserverDatabase)
	}
	// [FIX_NAMESERVER_PROBE 2026-09-06] Cặp đã biết chắc của Goddess được thử
	// TRƯỚC. Heuristic "bảng nào nhiều dòng nhất thắng" từng là chỗ có thể chọn
	// nhầm bảng account rồi coi mọi nhân vật là đã xóa.
	for index, candidate := range candidates {
		if strings.EqualFold(candidate.table, nameserverPreferredTable) &&
			strings.EqualFold(candidate.column, nameserverPreferredColumn) {
			candidates[0], candidates[index] = candidates[index], candidates[0]
			break
		}
	}

	// 2) thử từng ứng viên, bảng nào đọc được nhiều dòng nhất thắng.
	var best map[string]struct{}
	trusted := false
	for _, candidate := range candidates {
		preferred := strings.EqualFold(candidate.table, nameserverPreferredTable) &&
			strings.EqualFold(candidate.column, nameserverPreferredColumn)
		// Tên bảng/cột đến từ information_schema của chính server, không phải
		// đầu vào người dùng; backquote để an toàn với ký tự đặc biệt.
		query := fmt.Sprintf("SELECT `%s`.`%s` FROM `%s`.`%s` LIMIT %d",
			candidate.table, candidate.column, store.cfg.NameserverDatabase,
			candidate.table, nameserverReadCap+1)
		nameRows, err := store.db.QueryContext(ctx, query)
		if err != nil {
			continue
		}
		names := map[string]struct{}{}
		scanned := 0
		for nameRows.Next() {
			var name string
			scanned++
			if err := nameRows.Scan(&name); err == nil && strings.TrimSpace(name) != "" {
				names[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
			}
		}
		nameRows.Close()
		// [FIX_NAMESERVER_TRUNCATION 2026-09-06] Chạm trần đọc nghĩa là tập tên
		// KHÔNG đầy đủ; dùng tiếp là xóa nhầm nhân vật nằm ngoài trần.
		if scanned > nameserverReadCap {
			return nil, false, fmt.Errorf(
				"nameserver %s.%s has more than %d rows — refusing a truncated probe set",
				store.cfg.NameserverDatabase, candidate.table, nameserverReadCap)
		}
		if len(names) > len(best) {
			best = names
			trusted = preferred
		}
	}
	if len(best) == 0 {
		return nil, false, fmt.Errorf("nameserver %s has no readable role names", store.cfg.NameserverDatabase)
	}
	return best, trusted, nil
}

// trackedRoleNames đọc mọi tên nhân vật đang có DẤU VẾT trong DB state của bot.
//
// Không chỉ đọc state_permanent: nhân vật mới có thể mới phát sinh state
// ngày/tháng/giờ hoặc pending op mà chưa có hàng vĩnh viễn. Nếu chỉ lấy
// state_permanent, các dòng đó sẽ sống sót sau khi client xóa nhân vật và
// lần chạy lại sau vẫn kích hoạt nhầm state cũ.
func (store *Store) trackedRoleNames(ctx context.Context) ([]string, error) {
	rows, err := store.db.QueryContext(ctx,
		"SELECT DISTINCT `role_name` FROM ("+
			"SELECT `role_name` FROM `state_permanent` "+
			"UNION ALL SELECT `role_name` FROM `state_daily` "+
			"UNION ALL SELECT `role_name` FROM `state_hourly` "+
			"UNION ALL SELECT `role_name` FROM `state_monthly` "+
			"UNION ALL SELECT `role_name` FROM `pending_op`"+
			") AS tracked_roles")
	if err != nil {
		return nil, fmt.Errorf("list tracked roles: %w", err)
	}
	defer rows.Close()
	tracked := make([]string, 0, 1024)
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err == nil && strings.TrimSpace(role) != "" {
			tracked = append(tracked, strings.ToLower(strings.TrimSpace(role)))
		}
	}
	return tracked, rows.Err()
}

// PurgeDeletedRoles đối soát nhân vật bot state với wsjx_nameserver: nhân vật
// nào client đã xóa (không còn trong nameserver) thì xóa đồng bộ toàn bộ state
// của nhân vật đó (permanent/daily/hourly/monthly + membership). Chạy đồng bộ,
// gọi một lần lúc shard 0 khởi động.
//
// Trình tự (theo yêu cầu vận hành, chốt 2026-09-06):
//
//  1. Đọc TRƯỚC danh sách nhân vật đang có dấu vết trong DB state của bot.
//  2. DB state trắng ⇒ không có gì để đối soát ⇒ trả về ngay, KHÔNG chạm
//     nameserver. Đây đúng là ca "cả hai DB đều trắng thì bắt đầu từ con số 0":
//     server mới toanh không được sinh cảnh báo, càng không được chặn khởi động.
//  3. Chỉ khi bot state CÓ dữ liệu mới đi dò nameserver để biết nhân vật nào
//     đã bị client xóa.
//
// Trả về (số role đã dọn, đã-đối-soát-được, lỗi). nameserver không đọc được →
// (0, false, err) và KHÔNG dọn gì (fail-open để không bao giờ xóa nhầm).
func (store *Store) PurgeDeletedRoles(ctx context.Context) (int, bool, error) {
	if store == nil || store.closed.Load() || store.cfg.DisableNameserverSync {
		return 0, false, nil
	}
	purgeCtx, cancel := context.WithTimeout(ctx, store.cfg.Timeout*3)
	defer cancel()

	tracked, err := store.trackedRoleNames(purgeCtx)
	if err != nil {
		return 0, false, err
	}
	if len(tracked) == 0 {
		// DB state của bot chưa có nhân vật nào: không có gì để đối soát và
		// cũng không có gì để mất. Coi như đã đối soát xong sạch sẽ.
		return 0, true, nil
	}

	known, trusted, err := store.knownRoleNames(purgeCtx)
	if err != nil || len(known) == 0 {
		return 0, false, err
	}

	orphaned := make([]string, 0, 16)
	for _, role := range tracked {
		if _, exists := known[role]; !exists {
			orphaned = append(orphaned, role)
		}
	}
	if len(orphaned) == 0 {
		return 0, true, nil
	}
	// [FIX_PURGE_RATIO_GUARD 2026-09-05] LỖ HỔNG ĐÃ SỬA: heuristic dò (table,
	// column) có thể nhầm bảng có cột "accName"/"name" CHỨ KHÔNG PHẢI tên nhân
	// vật — tập "known" khi đó không chứa role nào của bot và ~100% tracked bị
	// coi là orphan, tức một lần chạy shard 0 là XÓA SẠCH state mọi nhân vật.
	// Rào chắn: orphan quá 50% danh sách tracked thì coi là DÒ NHẦM, bỏ qua an
	// toàn và chờ vận hành kiểm tra. Xóa nhầm là tai họa không phục hồi được,
	// còn một đợt xóa nhân vật thật thì chạy lại lần sau vẫn đủ (purge idempotent).
	//
	// [FIX_PURGE_TRUSTED_PROBE 2026-09-06] Rào này CHỈ áp cho tập dò bằng
	// heuristic. Khi đã đọc đúng `rolename`.`RoleName` — bảng tên nhân vật
	// chuẩn của Goddess — thì không còn khả năng "nhầm bảng" nữa, và giữ rào
	// 50% sẽ chặn đúng ca vận hành thật: fleet nhỏ (3 bot) xóa 2 nhân vật thì
	// state cũ nằm lại mãi mãi, trái yêu cầu "không còn trong nameserver ⇒
	// phải xóa khỏi DB state".
	if !trusted && len(orphaned)*2 > len(tracked) {
		return 0, false, fmt.Errorf(
			"nameserver purge aborted: %d/%d tracked roles missing from probe set — "+
				"probed nameserver table/column looks wrong (fail-safe, nothing deleted)",
			len(orphaned), len(tracked))
	}

	tx, err := store.db.BeginTx(purgeCtx, nil)
	if err != nil {
		return 0, false, err
	}
	for _, role := range orphaned {
		for _, statement := range []string{
			"DELETE FROM `state_permanent` WHERE `role_name` = ?",
			"DELETE FROM `state_daily` WHERE `role_name` = ?",
			"DELETE FROM `state_hourly` WHERE `role_name` = ?",
			"DELETE FROM `state_monthly` WHERE `role_name` = ?",
			"DELETE FROM `pending_op` WHERE `role_name` = ?",
			"DELETE FROM `kin_member` WHERE `role_name` = ?",
			// [FIX_PURGE_KIN_FRIEND 2026-09-05] Xóa cả chủ danh sách và người bạn đã bị xóa; nếu chỉ lọc role_name
			// thì friend_role mồ côi vẫn làm state cũ sống lại khi hydrate roster.
			"DELETE FROM `kin_friend` WHERE `role_name` = ? OR `friend_role` = ?",
		} {
			var execErr error
			if strings.Contains(statement, "friend_role") {
				_, execErr = tx.ExecContext(purgeCtx, statement, role, role)
			} else {
				_, execErr = tx.ExecContext(purgeCtx, statement, role)
			}
			if execErr != nil {
				_ = tx.Rollback()
				return 0, false, fmt.Errorf("purge role %s: %w", role, execErr)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, false, fmt.Errorf("purge commit: %w", err)
	}

	// Dọn cache theo. [FIX_PURGE_CACHE_MEMBERS 2026-09-05] cả roster tộc trong
	// RAM cũng phải trôi theo DB, không để thành viên đã xóa nằm lại cache.
	store.mu.Lock()
	for _, role := range orphaned {
		delete(store.permanent, role)
		delete(store.daily, role)
		delete(store.hourly, role)
		delete(store.monthly, role)
		for key, info := range store.kin {
			if _, member := info.Members[role]; member {
				delete(info.Members, role)
			}
			for owner, friends := range info.Friends {
				delete(friends, role)
				if len(friends) == 0 {
					delete(info.Friends, owner)
				}
			}
			store.kin[key] = info
		}
	}
	store.mu.Unlock()
	return len(orphaned), true, nil
}
