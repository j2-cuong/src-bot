package gamestate

import (
	"context"
	"fmt"
	"strings"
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

// knownRoleNames đọc danh sách tên nhân vật mà nameserver đang quản lý.
// Trả về (danh sách, true, nil) khi dò thành công; (nil, false, err) khi không
// dò được.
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

	// 2) thử từng ứng viên, bảng nào đọc được nhiều dòng nhất thắng.
	var best map[string]struct{}
	for _, candidate := range candidates {
		// Tên bảng/cột đến từ information_schema của chính server, không phải
		// đầu vào người dùng; backquote để an toàn với ký tự đặc biệt.
		query := fmt.Sprintf("SELECT `%s`.`%s` FROM `%s`.`%s` LIMIT 200000",
			candidate.table, candidate.column, store.cfg.NameserverDatabase, candidate.table)
		nameRows, err := store.db.QueryContext(ctx, query)
		if err != nil {
			continue
		}
		names := map[string]struct{}{}
		for nameRows.Next() {
			var name string
			if err := nameRows.Scan(&name); err == nil && strings.TrimSpace(name) != "" {
				names[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
			}
		}
		nameRows.Close()
		if len(names) > len(best) {
			best = names
		}
	}
	if len(best) == 0 {
		return nil, false, fmt.Errorf("nameserver %s has no readable role names", store.cfg.NameserverDatabase)
	}
	return best, true, nil
}

// PurgeDeletedRoles đối soát nhân vật bot state với wsjx_nameserver: nhân vật
// nào client đã xóa (không còn trong nameserver) thì xóa đồng bộ toàn bộ state
// của nhân vật đó (permanent/daily/hourly/monthly + membership). Chạy đồng bộ,
// gọi một lần lúc shard 0 khởi động.
//
// Trả về số role đã dọn. nameserver không đọc được → trả (0, false, nil) và
// KHÔNG dọn gì (fail-open để không bao giờ xóa nhầm).
func (store *Store) PurgeDeletedRoles(ctx context.Context) (int, bool, error) {
	if store == nil || store.closed.Load() || store.cfg.DisableNameserverSync {
		return 0, false, nil
	}
	purgeCtx, cancel := context.WithTimeout(ctx, store.cfg.Timeout*3)
	defer cancel()
	known, ok, err := store.knownRoleNames(purgeCtx)
	if err != nil || !ok {
		return 0, false, err
	}

	// Không chỉ đọc state_permanent: nhân vật mới có thể mới phát sinh state
	// ngày/tháng/giờ hoặc pending op mà chưa có hàng vĩnh viễn. Nếu chỉ lấy
	// state_permanent, các dòng đó sẽ sống sót sau khi client xóa nhân vật và
	// lần chạy lại sau vẫn kích hoạt nhầm state cũ.
	rows, err := store.db.QueryContext(purgeCtx,
		"SELECT DISTINCT `role_name` FROM ("+
			"SELECT `role_name` FROM `state_permanent` "+
			"UNION ALL SELECT `role_name` FROM `state_daily` "+
			"UNION ALL SELECT `role_name` FROM `state_hourly` "+
			"UNION ALL SELECT `role_name` FROM `state_monthly` "+
			"UNION ALL SELECT `role_name` FROM `pending_op`"+
			") AS tracked_roles")
	if err != nil {
		return 0, false, fmt.Errorf("list tracked roles: %w", err)
	}
	tracked := make([]string, 0, 1024)
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err == nil && strings.TrimSpace(role) != "" {
			tracked = append(tracked, strings.ToLower(strings.TrimSpace(role)))
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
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
	if len(tracked) > 0 && len(orphaned)*2 > len(tracked) {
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
