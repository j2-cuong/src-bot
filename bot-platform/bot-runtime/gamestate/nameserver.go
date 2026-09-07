package gamestate

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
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
	// [FIX_PURGE_EMPTY_NAMESERVER 2026-09-07] preferredQueried = đã HỎI ĐƯỢC
	// bảng chuẩn `rolename`.`RoleName` (câu lệnh chạy xong, không lỗi) — kể cả
	// khi nó trả về 0 dòng. Phân biệt được "bảng rỗng" với "không đọc được" là
	// điều kiện để dọn state khi vận hành vừa xoá sạch nameserver.
	preferredQueried := false
	for _, candidate := range candidates {
		preferred := strings.EqualFold(candidate.table, nameserverPreferredTable) &&
			strings.EqualFold(candidate.column, nameserverPreferredColumn)
		// Tên bảng/cột đến từ information_schema của chính server, không phải
		// đầu vào người dùng; backquote để an toàn với ký tự đặc biệt.
		//
		// [FIX_NAMESERVER_CHARSET 2026-09-06] ĐỌC BẰNG BYTE THÔ, không để MySQL
		// chuyển bảng mã.
		//
		// `wsjx_nameserver`.`rolename` khai báo CHARSET=latin1 nhưng BÊN TRONG
		// chứa byte UTF-8 (Goddess ghi thẳng byte tên tiếng Việt). Client Go nối
		// bằng utf8/utf8mb4, nên MySQL "chuyển" latin1→utf8: mỗi byte thành một
		// ký tự Latin-1 rồi mã hóa lại. "CôngTônChỉ" (43 C3B4 6E67 …) về tới Go
		// thành "CÃ´ngTÃ´nChá»‰" (43 C383C2B4 6E67 …) — không bao giờ khớp với
		// `wsjx_botstate` (utf8mb4, byte đúng).
		//
		// Hậu quả đo được ngày 06/09/2026: 13/13 nhân vật tên tiếng Việt ĐANG
		// SỐNG bị coi là "đã xóa" (orphan 276/300 thay vì 263/300), mà nhánh
		// `trusted` lại bỏ qua rào tỉ lệ → một lần chạy shard 0 là xóa sạch state
		// của chính những nhân vật đang chơi. Nhân vật tên thuần ASCII
		// (DioBrando, Kitana…) khớp bình thường, nên lỗi này ẩn kỹ.
		//
		// CAST(... AS BINARY) trả VARBINARY: MySQL không đụng bảng mã, Go nhận
		// đúng byte đang nằm trên đĩa. Cột utf8 thật cũng trả về đúng byte UTF-8
		// của nó, nên cách đọc này ĐÚNG cho mọi schema, không riêng Goddess.
		query := fmt.Sprintf("SELECT CAST(`%s`.`%s` AS BINARY) FROM `%s`.`%s` LIMIT %d",
			candidate.table, candidate.column, store.cfg.NameserverDatabase,
			candidate.table, nameserverReadCap+1)
		nameRows, err := store.db.QueryContext(ctx, query)
		if err != nil {
			continue
		}
		if preferred {
			preferredQueried = true
		}
		names := map[string]struct{}{}
		scanned := 0
		for nameRows.Next() {
			var raw []byte
			scanned++
			if err := nameRows.Scan(&raw); err == nil {
				if name := strings.ToLower(strings.TrimSpace(string(raw))); name != "" {
					names[name] = struct{}{}
				}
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
		// [FIX_PURGE_EMPTY_NAMESERVER 2026-09-07] Bảng chuẩn đọc được nhưng
		// KHÔNG có dòng nào là một câu trả lời HỢP LỆ, không phải lỗi: vận hành
		// vừa xoá và tạo lại `wsjx_nameserver` thì đúng lúc đó không còn nhân
		// vật nào cả, và luật đã chốt là "không còn trong nameserver ⇒ xoá khỏi
		// state". Gộp nó vào nhánh lỗi (bản trước) chính là lý do lượt khởi
		// động luôn fail-open và state lứa cũ nằm lại tới 5–9 phút sau.
		if preferredQueried {
			return map[string]struct{}{}, true, nil
		}
		return nil, false, fmt.Errorf("nameserver %s has no readable role names", store.cfg.NameserverDatabase)
	}
	return best, trusted, nil
}

// KnownRoleCount đếm nhân vật nameserver đang quản lý, dùng cho bước ĐỢI
// nameserver ổn định trước khi dọn.
//
// [FIX_PURGE_STARTUP_RACE 2026-09-07] Vì sao cần: đối soát chạy MỘT LẦN lúc mở
// store, tức TRƯỚC khi con bot đầu tiên đăng nhập. Vận hành vừa xoá và tạo lại
// `wsjx_nameserver` thì đúng lúc đó bảng `rolename` RỖNG — chính bot mới là
// thứ tạo lại nhân vật sau đó (log 07/09/2026: bảng tạo lúc 00:23:23, bot chạy
// 00:26:15, mọi dòng ONBOARD_ARMED mang role_created=true). Tập dò rỗng ⇒
// knownRoleNames trả lỗi ⇒ fail-open ⇒ KHÔNG dọn gì, và lượt đối soát không
// bao giờ chạy lại trong cả đời tiến trình. Đó là lý do 264 role của lứa cũ
// nằm lại qua nhiều lần khởi động.
//
// Trả (số role, tập dò có tin cậy không, lỗi). [FIX_PURGE_EMPTY_NAMESERVER
// 2026-09-07] (0, true, nil) = đọc được bảng chuẩn và nó RỖNG — đó là kết luận
// "không còn nhân vật nào", không phải lỗi; người gọi phải dọn, không được chờ.
func (store *Store) KnownRoleCount(ctx context.Context) (int, bool, error) {
	if store == nil || store.closed.Load() {
		return 0, false, fmt.Errorf("state store is closed")
	}
	probeCtx, cancel := context.WithTimeout(ctx, store.cfg.Timeout)
	defer cancel()
	known, trusted, err := store.knownRoleNames(probeCtx)
	if err != nil {
		return 0, false, err
	}
	return len(known), trusted, nil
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
			"UNION ALL SELECT `role_name` FROM `pending_op` "+
			// [FIX_PURGE_EMPTY_NAMESERVER 2026-09-07] kin_member cũng khoá theo
			// tên: role chỉ còn dấu vết ở đây (đã mất state) vẫn phải bị dọn,
			// nếu không cái vỏ tộc của lứa cũ sống lại lúc hydrate roster.
			"UNION ALL SELECT `role_name` FROM `kin_member`"+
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
// notePurge ghi lại kết quả lượt đối soát để LastPurge() đọc được.
func (store *Store) notePurge(summary PurgeSummary) {
	store.mu.Lock()
	store.lastPurge = summary
	store.mu.Unlock()
}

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
		store.notePurge(PurgeSummary{Checked: true})
		return 0, true, nil
	}

	known, trusted, err := store.knownRoleNames(purgeCtx)
	if err != nil {
		store.notePurge(PurgeSummary{Tracked: len(tracked)})
		return 0, false, err
	}
	// [FIX_PURGE_EMPTY_NAMESERVER 2026-09-07] Tập rỗng KHÔNG còn là lý do bỏ
	// qua — nhưng chỉ khi nó đến từ bảng chuẩn `rolename`.`RoleName`. Tập rỗng
	// đọc bằng heuristic vẫn fail-open: ở đó "rỗng" có thể chỉ là dò nhầm bảng.
	if len(known) == 0 && !trusted {
		store.notePurge(PurgeSummary{Tracked: len(tracked)})
		return 0, false, fmt.Errorf(
			"nameserver %s probe returned no role names from an untrusted table — "+
				"refusing to treat that as 'every role deleted' (fail-safe, nothing deleted)",
			store.cfg.NameserverDatabase)
	}

	orphaned := make([]string, 0, 16)
	for _, role := range tracked {
		if _, exists := known[role]; !exists {
			orphaned = append(orphaned, role)
		}
	}
	if len(orphaned) == 0 {
		store.notePurge(PurgeSummary{Tracked: len(tracked), Known: len(known),
			Trusted: trusted, Checked: true})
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
	// [FIX_PURGE_CHARSET_FALSE_POSITIVE 2026-09-07] Rào bảng mã nay KIỂM CHỨNG
	// CHÍNH TẬP ĐỌC ĐƯỢC, không còn suy ra từ kết quả so khớp.
	//
	// Bản trước hỏi "có tên-có-dấu nào khớp không"; không có thì coi là đọc sai
	// bảng mã và ABORT. Chữ ký đó SAI khi hạm đội thay lứa nhân vật: đo trên DB
	// thật ngày 07/09/2026 — nameserver còn 37 nhân vật (13 tên tiếng Việt, đều
	// MỚI nên chưa có dòng state nào), bot state còn 300 nhân vật của lứa cũ
	// (49 tên tiếng Việt, đều đã bị xóa thật). Giao của hai tập tên-có-dấu là
	// RỖNG một cách hợp lệ ⇒ rào nổ, 276 role rác nằm lại vĩnh viễn. Đây đúng
	// là lỗi vận hành báo hai lần liên tiếp.
	//
	// Cách đúng để bắt lỗi đọc là NHÌN VÀO BYTE, không nhìn vào kết quả: mã hóa
	// hai lần latin1→utf8 để lại chữ ký hình thức trong chính chuỗi đọc được
	// (xem nameserverProbeDoubleEncoded). Phép thử đó không phụ thuộc bot state,
	// nên nó không thể nhầm "hạm đội thay lứa" thành "đọc sai bảng mã".
	if suspect, sample := nameserverProbeDoubleEncoded(known); suspect {
		return 0, false, fmt.Errorf(
			"nameserver purge aborted: probe set looks double-encoded (latin1→utf8), "+
				"sample=%q — read the column as raw bytes before purging "+
				"(fail-safe, nothing deleted)", sample)
	}
	if broken, sample := nameserverProbeInvalidUTF8(known); broken > 0 {
		return 0, false, fmt.Errorf(
			"nameserver purge aborted: %d probed role names are not valid UTF-8 (sample=%s) — "+
				"the column holds text in another charset, comparison against wsjx_botstate "+
				"would silently miss (fail-safe, nothing deleted)", broken, sample)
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
	// [FIX_PURGE_ORPHAN_GROUPS 2026-09-07] Dọn nốt TỘC/BANG rỗng.
	//
	// Xóa thành viên khỏi `kin_member` mà để nguyên `kin` là còn lại cái vỏ:
	// đo trên DB thật 07/09/2026 có 7 dòng `kin` với 54 thành viên toàn nhân vật
	// của lứa cũ. Vỏ đó không vô hại — cache tộc nạp lúc Open đọc thẳng bảng
	// này, nên tên tộc chết vẫn được coi là "đã lập" ở lần chạy sau.
	//
	// Điều kiện xóa là "không còn thành viên nào", đo SAU khi đã xóa role mồ
	// côi trong cùng transaction. Tộc còn dù chỉ một thành viên sống thì giữ
	// nguyên — dọn theo bằng chứng, không theo phỏng đoán.
	if _, err := tx.ExecContext(purgeCtx,
		"DELETE FROM `kin` WHERE `kin_name` NOT IN (SELECT `kin_name` FROM `kin_member`)"); err != nil {
		_ = tx.Rollback()
		return 0, false, fmt.Errorf("purge empty kin: %w", err)
	}
	if _, err := tx.ExecContext(purgeCtx,
		"DELETE FROM `tong_kin` WHERE `kin_name` NOT IN (SELECT `kin_name` FROM `kin_member`)"); err != nil {
		_ = tx.Rollback()
		return 0, false, fmt.Errorf("purge orphan tong_kin: %w", err)
	}
	if _, err := tx.ExecContext(purgeCtx,
		"DELETE FROM `tong` WHERE `tong_name` NOT IN (SELECT `tong_name` FROM `tong_kin`)"); err != nil {
		_ = tx.Rollback()
		return 0, false, fmt.Errorf("purge empty tong: %w", err)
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
	for key, info := range store.kin {
		if len(info.Members) == 0 {
			delete(store.kin, key)
		}
	}
	store.lastPurge = PurgeSummary{Tracked: len(tracked), Known: len(known),
		Purged: len(orphaned), Trusted: trusted, Checked: true,
		PurgedRoles: nameserverSampleRoles(orphaned)}
	store.mu.Unlock()
	return len(orphaned), true, nil
}

// nameserverProbeDoubleEncoded nói tập tên vừa đọc từ nameserver có phải là
// bản MÃ HÓA HAI LẦN hay không — tức bot đọc sai bảng mã, không phải nameserver
// thiếu nhân vật.
//
// [FIX_PURGE_CHARSET_FALSE_POSITIVE 2026-09-07] Vì sao phép thử này thay cho
// rào cũ: rào cũ hỏi "tên có dấu bên bot state có khớp cái nào không". Câu đó
// trộn hai chuyện khác hẳn nhau — đọc sai byte, và hạm đội đã thay lứa nhân
// vật — nên nó chặn luôn đợt dọn hợp lệ. Phép thử ở đây chỉ nhìn vào CHÍNH
// chuỗi đọc được, nên nó không quan tâm bot state có gì.
//
// Chữ ký của lỗi: MySQL chuyển latin1→utf8 biến MỖI BYTE thành một ký tự
// cp1252, nên chuỗi hỏng luôn ánh xạ ngược được về một dãy byte, và dãy byte đó
// lại là UTF-8 hợp lệ (chính là tên gốc). Tên UTF-8 ĐÚNG không có tính chất đó:
// tiếng Việt đầy ký tự ngoài U+00FF (ă ơ ư ị ệ …) nên ánh xạ ngược thất bại
// ngay ký tự đầu tiên.
//
// Đòi ĐA SỐ tên có dấu cùng mang chữ ký để một trùng hợp lẻ không chặn được cả
// đợt dọn.
func nameserverProbeDoubleEncoded(known map[string]struct{}) (bool, string) {
	nonASCII, suspect := 0, 0
	sample := ""
	for name := range known {
		if !hasNonASCII(name) {
			continue
		}
		nonASCII++
		decoded, doubled := nameserverDecodeDoubleEncoded(name)
		if !doubled {
			continue
		}
		suspect++
		if sample == "" {
			sample = name + " => " + decoded
		}
	}
	return nonASCII > 0 && suspect*2 > nonASCII, sample
}

// nameserverProbeInvalidUTF8 đếm tên đọc về KHÔNG phải UTF-8 hợp lệ. Cột chứa
// văn bản latin1 thật (không phải byte UTF-8) rơi vào đây: so khớp với
// wsjx_botstate (utf8mb4) sẽ trượt âm thầm, nên thà hoãn dọn còn hơn xóa nhầm.
func nameserverProbeInvalidUTF8(known map[string]struct{}) (int, string) {
	count := 0
	sample := ""
	for name := range known {
		if utf8.ValidString(name) {
			continue
		}
		count++
		if sample == "" {
			sample = strconv.QuoteToASCII(name)
		}
	}
	return count, sample
}

// nameserverDecodeDoubleEncoded thử gỡ một lần mã hóa thừa. Trả (tên gốc, true)
// khi chuỗi mang đúng chữ ký mã hóa hai lần.
func nameserverDecodeDoubleEncoded(value string) (string, bool) {
	raw := make([]byte, 0, len(value))
	multiByte := false
	for _, symbol := range value {
		mapped, ok := cp1252Byte(symbol)
		if !ok {
			return "", false
		}
		if mapped >= 0x80 {
			multiByte = true
		}
		raw = append(raw, mapped)
	}
	// Không có byte cao nào thì chuỗi thuần ASCII — không thể là bản hỏng.
	if !multiByte {
		return "", false
	}
	decoded := string(raw)
	if decoded == value || !utf8.ValidString(decoded) {
		return "", false
	}
	// Bản gỡ ra phải THẬT SỰ là chữ: một dãy byte ngẫu nhiên hợp lệ UTF-8 vẫn
	// có thể chứa ký tự điều khiển, còn tên nhân vật thì không bao giờ.
	for _, symbol := range decoded {
		if symbol < 0x20 || symbol == utf8.RuneError {
			return "", false
		}
	}
	return decoded, true
}

// cp1252High là dải 0x80–0x9F của cp1252 — bảng mã mà MySQL dùng khi nói
// "latin1". Đây chính là chỗ latin1 thuần (ISO-8859-1) và latin1 của MySQL
// khác nhau, và bỏ qua nó là bỏ sót đúng những byte hay gặp nhất trong UTF-8
// tiếng Việt (0x89, 0x8F, 0x99…).
var cp1252High = [32]rune{
	0x20AC, 0xFFFD, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0xFFFD, 0x017D, 0xFFFD,
	0xFFFD, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0xFFFD, 0x017E, 0x0178,
}

// cp1252Byte ánh xạ NGƯỢC một ký tự về byte cp1252 đã sinh ra nó.
func cp1252Byte(symbol rune) (byte, bool) {
	switch {
	case symbol < 0x80:
		return byte(symbol), true
	case symbol >= 0xA0 && symbol <= 0xFF:
		return byte(symbol), true
	}
	for offset, mapped := range cp1252High {
		if mapped != 0xFFFD && mapped == symbol {
			return byte(0x80 + offset), true
		}
	}
	return 0, false
}

func hasNonASCII(value string) bool {
	for index := 0; index < len(value); index++ {
		if value[index] >= 0x80 {
			return true
		}
	}
	return false
}

// nameserverSampleRoles trả một mẫu tên đã dọn để log đọc được "đã xóa những
// AI", không phải chỉ "đã xóa mấy con". Cắt ở 12 tên: một dòng log phải đọc
// được, và số đầy đủ đã nằm ở PurgeSummary.Purged.
func nameserverSampleRoles(roles []string) []string {
	const cap = 12
	if len(roles) <= cap {
		sample := make([]string, len(roles))
		copy(sample, roles)
		return sample
	}
	sample := make([]string, cap)
	copy(sample, roles[:cap])
	return sample
}
