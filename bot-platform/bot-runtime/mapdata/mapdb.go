package mapdata

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"

	_ "modernc.org/sqlite" // driver SQLite thuần Go, chạy được với CGO_ENABLED=0
)

// Dữ liệu địa hình được đóng vào MỘT file SQLite nằm cạnh executable.
//
// Hai bảng tách bạch, và đây là điểm cốt lõi về đúng/sai chứ không phải về gọn:
//
//   - resources: dữ liệu VẬT LÝ, khoá theo tên tài nguyên. Nhiều map dùng chung
//     một tài nguyên nên ở đây khử trùng lặp thoải mái.
//   - maps: danh sách map id ĐƯỢC PHÉP, khoá theo map id, trỏ sang tài nguyên.
//
// Gộp hai thứ này làm một là cái bẫy đã được cảnh báo: tài nguyên linanfu bị
// mười một map id tham chiếu, nhưng chỉ id 29 được cấp phép. Khử trùng lặp theo
// tài nguyên KHÔNG bao giờ được nới rộng tập map id.
const mapDBSchema = `
CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS resources (
    resource      TEXT PRIMARY KEY,
    rect_left     INTEGER NOT NULL,
    rect_top      INTEGER NOT NULL,
    rect_right    INTEGER NOT NULL,
    rect_bottom   INTEGER NOT NULL,
    grid_width    INTEGER NOT NULL,
    grid_height   INTEGER NOT NULL,
    bus_count     INTEGER NOT NULL,
    walkable      INTEGER NOT NULL,
    region_count  INTEGER NOT NULL,
    path_sha256   TEXT NOT NULL,
    path_blob     BLOB NOT NULL,
    obstacle_blob BLOB
);
CREATE TABLE IF NOT EXISTS maps (
    map_id    INTEGER PRIMARY KEY,
    name      TEXT NOT NULL,
    resource  TEXT NOT NULL,
    info_file TEXT NOT NULL,
    map_type  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS maps_by_resource ON maps (resource);
CREATE TABLE IF NOT EXISTS traps (
    info_file   TEXT NOT NULL,
    destination TEXT NOT NULL,
    x           INTEGER NOT NULL,
    y           INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS traps_by_info_file ON traps (info_file);
`

// DB là file dữ liệu địa hình.
type DB struct {
	db       *sql.DB
	readConn *sql.Conn
}

// ResourceRecord là dữ liệu vật lý của một tài nguyên map.
type ResourceRecord struct {
	Resource    string
	Path        *NativePath
	PathRaw     []byte
	Regions     []*Region
	WalkableSum int
}

// OpenDB mở (và nếu cần thì tạo) file dữ liệu địa hình.
func OpenDB(path string) (*DB, error) {
	handle, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if _, err := handle.Exec(mapDBSchema); err != nil {
		handle.Close()
		return nil, fmt.Errorf("tạo bảng: %w", err)
	}
	return &DB{db: handle}, nil
}

// Close đóng file dữ liệu địa hình hoặc bản SQLite chỉ tồn tại trong RAM.
func (d *DB) Close() error {
	if d == nil {
		return nil
	}
	var first error
	if d.readConn != nil {
		first = d.readConn.Close()
		d.readConn = nil
	}
	if d.db != nil {
		if err := d.db.Close(); first == nil {
			first = err
		}
		d.db = nil
	}
	return first
}

func (d *DB) query(query string, arguments ...any) (*sql.Rows, error) {
	if d.readConn != nil {
		return d.readConn.QueryContext(context.Background(), query, arguments...)
	}
	return d.db.Query(query, arguments...)
}

func (d *DB) queryRow(query string, arguments ...any) *sql.Row {
	if d.readConn != nil {
		return d.readConn.QueryRowContext(context.Background(), query, arguments...)
	}
	return d.db.QueryRow(query, arguments...)
}

// Reset xoá sạch dữ liệu cũ trước khi dựng lại, để một lần chạy công cụ luôn
// cho ra nội dung xác định thay vì trộn với lần trước.
func (d *DB) Reset() error {
	for _, statement := range []string{"DELETE FROM traps", "DELETE FROM maps", "DELETE FROM resources", "DELETE FROM meta"} {
		if _, err := d.db.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}

// SetMeta ghi một dòng thông tin chung, ví dụ mã băm manifest tuyển chọn.
func (d *DB) SetMeta(key, value string) error {
	_, err := d.db.Exec("INSERT OR REPLACE INTO meta (key, value) VALUES (?, ?)", key, value)
	return err
}

// Meta đọc lại một dòng thông tin chung; chuỗi rỗng khi chưa có.
func (d *DB) Meta(key string) (string, error) {
	var value string
	err := d.queryRow("SELECT value FROM meta WHERE key = ?", key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return value, err
}

// SaveResource ghi dữ liệu vật lý của một tài nguyên map.
func (d *DB) SaveResource(record ResourceRecord) error {
	pathBlob, err := compress(record.PathRaw)
	if err != nil {
		return fmt.Errorf("nén path.txt: %w", err)
	}
	var obstacleBlob []byte
	if len(record.Regions) > 0 {
		obstacleBlob, err = compress(PackObstacles(record.Regions))
		if err != nil {
			return fmt.Errorf("nén vật cản: %w", err)
		}
	}
	sum := sha256.Sum256(record.PathRaw)

	_, err = d.db.Exec(`
INSERT OR REPLACE INTO resources
    (resource, rect_left, rect_top, rect_right, rect_bottom,
     grid_width, grid_height, bus_count, walkable, region_count, path_sha256, path_blob, obstacle_blob)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.Resource,
		record.Path.Bounds.Left, record.Path.Bounds.Top, record.Path.Bounds.Right, record.Path.Bounds.Bottom,
		record.Path.Width, record.Path.Height, record.Path.BusCount(), record.WalkableSum,
		len(record.Regions), hex.EncodeToString(sum[:]), pathBlob, obstacleBlob)
	return err
}

// SaveMap ghi một map id được phép.
func (d *DB) SaveMap(info MapInfo) error {
	_, err := d.db.Exec(
		"INSERT OR REPLACE INTO maps (map_id, name, resource, info_file, map_type) VALUES (?, ?, ?, ?, ?)",
		info.TemplateID, info.Name, info.Resource, info.InfoFile, info.Type)
	return err
}

// SaveTraps ghi danh sách ô bẫy của một thư mục info_file.
func (d *DB) SaveTraps(infoFile string, traps []TrapPoint) error {
	transaction, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if _, err := transaction.Exec("DELETE FROM traps WHERE info_file = ?", infoFile); err != nil {
		return err
	}
	statement, err := transaction.Prepare("INSERT INTO traps (info_file, destination, x, y) VALUES (?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, trap := range traps {
		if _, err := statement.Exec(infoFile, trap.Destination, trap.Position.X, trap.Position.Y); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

// HasResource cho biết một tài nguyên đã có dữ liệu vật lý hay chưa, để công cụ
// dựng không phải đọc và nén lại thứ đã có.
func (d *DB) HasResource(resource string) (bool, error) {
	var one int
	err := d.db.QueryRow("SELECT 1 FROM resources WHERE resource = ?", resource).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// LoadMaps đọc toàn bộ danh sách map được phép.
func (d *DB) LoadMaps() ([]MapInfo, error) {
	rows, err := d.query("SELECT map_id, name, resource, info_file, map_type FROM maps ORDER BY map_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]MapInfo, 0, 1024)
	for rows.Next() {
		var info MapInfo
		if err := rows.Scan(&info.TemplateID, &info.Name, &info.Resource, &info.InfoFile, &info.Type); err != nil {
			return nil, err
		}
		result = append(result, info)
	}
	return result, rows.Err()
}

// LoadNativePath nạp và giải nén lưới tìm đường của một tài nguyên.
func (d *DB) LoadNativePath(resource string) (*NativePath, error) {
	var blob []byte
	err := d.queryRow("SELECT path_blob FROM resources WHERE resource = ?", resource).Scan(&blob)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("tài nguyên %q không có trong dữ liệu địa hình", resource)
	}
	if err != nil {
		return nil, err
	}
	raw, err := decompress(blob)
	if err != nil {
		return nil, fmt.Errorf("giải nén path.txt %s: %w", resource, err)
	}
	return ParseNativePath(resource, raw)
}

// LoadObstacles nạp và giải nén dữ liệu vật cản của một tài nguyên. Trả về nil
// khi tài nguyên không kèm dữ liệu vật cản; đó không phải lỗi.
func (d *DB) LoadObstacles(resource string) (*ObstacleSet, error) {
	var blob []byte
	err := d.queryRow("SELECT obstacle_blob FROM resources WHERE resource = ?", resource).Scan(&blob)
	if err == sql.ErrNoRows || len(blob) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw, err := decompress(blob)
	if err != nil {
		return nil, fmt.Errorf("giải nén vật cản %s: %w", resource, err)
	}
	return UnpackObstacles(raw)
}

// LoadTraps đọc danh sách ô bẫy của một thư mục info_file.
func (d *DB) LoadTraps(infoFile string) ([]TrapPoint, error) {
	rows, err := d.query("SELECT destination, x, y FROM traps WHERE info_file = ?", infoFile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]TrapPoint, 0, 32)
	for rows.Next() {
		var trap TrapPoint
		if err := rows.Scan(&trap.Destination, &trap.Position.X, &trap.Position.Y); err != nil {
			return nil, err
		}
		result = append(result, trap)
	}
	return result, rows.Err()
}

// Counts đếm số map, số tài nguyên và số ô bẫy, dùng để in log lúc khởi động.
func (d *DB) Counts() (maps int, resources int, traps int, err error) {
	if err = d.queryRow("SELECT COUNT(*) FROM maps").Scan(&maps); err != nil {
		return
	}
	if err = d.queryRow("SELECT COUNT(*) FROM resources").Scan(&resources); err != nil {
		return
	}
	err = d.queryRow("SELECT COUNT(*) FROM traps").Scan(&traps)
	return
}

// compress nén một khối bằng zlib. Bảng next-hop chiếm phần lớn dung lượng và
// lặp rất nhiều, nên nén lại nhỏ đi vài lần.
func compress(raw []byte) ([]byte, error) {
	var buffer bytes.Buffer
	writer, err := zlib.NewWriterLevel(&buffer, zlib.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(raw); err != nil {
		writer.Close()
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// decompress giải nén khối do compress sinh ra.
func decompress(blob []byte) ([]byte, error) {
	reader, err := zlib.NewReader(bytes.NewReader(blob))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}
