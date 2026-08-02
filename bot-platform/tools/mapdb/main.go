// Lệnh mapdb đóng dữ liệu địa hình gốc của game thành một file SQLite duy nhất
// để bot đọc lúc chạy.
//
// Công cụ chạy LÚC BUILD trên máy dev. Nó KHÔNG tự nghĩ ra đồ thị đường đi: nó
// chỉ lấy nguyên lưới tìm đường của client (path.txt: ô đi được, trạm trung
// chuyển, bảng next-hop) cộng dữ liệu vật cản của server (region_s.dat, có cả ô
// cản hình tam giác) và các ô bẫy dịch chuyển sang map khác.
//
// Hai bảng tách bạch có chủ đích:
//
//   - resources: dữ liệu vật lý, khử trùng lặp theo tên tài nguyên.
//   - maps:      danh sách map id được phép, lấy từ manifest tuyển chọn.
//
// Khử trùng lặp theo tài nguyên KHÔNG được nới rộng tập map id. Ví dụ điển hình:
// tài nguyên linanfu bị mười một map id tham chiếu nhưng chỉ id 29 được chọn.
//
// Chạy từ thư mục bot-platform:
//
//	go run ./tools/mapdb -assets ..\build\map-assets-extracted -gs "D:\Soucre\dev_kiemthe\Sever\Gameserver" -out ..\build\bot-platform\mapdata.db
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// main dựng lại toàn bộ file dữ liệu địa hình từ bộ tài sản đã trích xuất.
func main() {
	assets := flag.String("assets", `..\build\map-assets-extracted`, "thư mục tài sản map đã trích xuất")
	gameServer := flag.String("gs", `D:\Soucre\dev_kiemthe\Sever\Gameserver`, "thư mục Gameserver, để đọc ô bẫy và đối chiếu maplist")
	out := flag.String("out", "mapdata.db", "file SQLite đầu ra")
	only := flag.String("only", "", "chỉ dựng các tài nguyên này, phân tách bằng dấu phẩy (chỉ dùng khi thử nghiệm)")
	skipObstacles := flag.Bool("skip-obstacles", false, "bỏ dữ liệu vật cản của server; đường đi vẫn chạy nhưng mất kiểm tra nửa ô")
	flag.Parse()

	manifestPath := filepath.Join(*assets, "manifest", "selected-map-ids.tsv")
	clientRoot := filepath.Join(*assets, "client-named", "map_publish")
	serverRoot := filepath.Join(*assets, "server", "map_publish")
	settingRoot := filepath.Join(*gameServer, "setting")

	selected, err := mapdata.LoadSelectedMapIDs(manifestPath)
	if err != nil {
		fail("đọc manifest tuyển chọn: %v", err)
	}
	manifestSum, err := fileSHA256(manifestPath)
	if err != nil {
		fail("băm manifest: %v", err)
	}

	filter := parseFilter(*only)
	resources := distinctResources(selected, filter)
	fmt.Printf("MAPDB_SCOPE maps=%d resources=%d manifest_sha256=%s\n", len(selected), len(resources), manifestSum)

	crossCheckOfficialList(settingRoot, selected)

	database, err := mapdata.OpenDB(*out)
	if err != nil {
		fail("mở file dữ liệu: %v", err)
	}
	defer database.Close()
	if err := database.Reset(); err != nil {
		fail("xoá dữ liệu cũ: %v", err)
	}

	built := make(map[string]bool, len(resources))
	var failedResources int
	for _, resource := range resources {
		if err := buildResource(database, clientRoot, serverRoot, resource, *skipObstacles); err != nil {
			failedResources++
			fmt.Fprintf(os.Stderr, "MAPDB_RESOURCE_ERROR resource=%s error=%q\n", resource, err)
			continue
		}
		built[resource] = true
	}

	// Chỉ ghi map id nào có dữ liệu vật lý thật. Ghi một id không có địa hình
	// nghĩa là lúc chạy bot sẽ tin là mình đi được ở đó rồi thất bại giữa chừng.
	var savedMaps, skippedMaps int
	infoFiles := make(map[string]bool, len(selected))
	for _, info := range selected {
		if !built[info.Resource] {
			skippedMaps++
			continue
		}
		if err := database.SaveMap(info); err != nil {
			fail("ghi map %d: %v", info.TemplateID, err)
		}
		savedMaps++
		infoFiles[info.InfoFile] = true
	}

	trapTotal := 0
	trapMaps := 0
	for _, infoFile := range sortedKeys(infoFiles) {
		traps, err := mapdata.LoadTraps(settingRoot, infoFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "MAPDB_TRAP_ERROR info_file=%s error=%q\n", infoFile, err)
			continue
		}
		if len(traps) == 0 {
			continue
		}
		if err := database.SaveTraps(infoFile, traps); err != nil {
			fail("ghi ô bẫy %s: %v", infoFile, err)
		}
		trapTotal += len(traps)
		trapMaps++
	}

	for key, value := range map[string]string{
		"selection_manifest_sha256": manifestSum,
		"generated_at":              time.Now().UTC().Format(time.RFC3339),
		"assets_root":               *assets,
		"selected_map_ids":          fmt.Sprint(len(selected)),
	} {
		if err := database.SetMeta(key, value); err != nil {
			fail("ghi thông tin chung: %v", err)
		}
	}

	maps, resourceCount, traps, err := database.Counts()
	if err != nil {
		fail("đếm dữ liệu: %v", err)
	}
	size := int64(0)
	if stat, err := os.Stat(*out); err == nil {
		size = stat.Size()
	}
	fmt.Printf("MAPDB_OK out=%q maps=%d resources=%d traps=%d trap_maps=%d bytes=%d\n",
		*out, maps, resourceCount, traps, trapMaps, size)
	if skippedMaps > 0 {
		fmt.Fprintf(os.Stderr, "MAPDB_MAPS_SKIPPED count=%d reason=%q\n", skippedMaps, "tài nguyên chưa dựng được")
	}
	if failedResources > 0 || maps == 0 {
		os.Exit(1)
	}
}

// buildResource đọc dữ liệu vật lý của một tài nguyên và ghi vào file.
func buildResource(database *mapdata.DB, clientRoot, serverRoot, resource string, skipObstacles bool) error {
	pathFile := mapdata.NativePathFile(clientRoot, resource)
	raw, err := os.ReadFile(pathFile)
	if err != nil {
		return fmt.Errorf("đọc path.txt: %w", err)
	}
	native, err := mapdata.ParseNativePath(resource, raw)
	if err != nil {
		return err
	}

	// Đối chiếu phạm vi region với file .wor của server, nhưng CHỈ để ghi log.
	//
	// Hai bên lệch nhau ở khá nhiều map, cả rộng hơn lẫn hẹp hơn, và kiểm tra
	// thực tế cho thấy path.txt mới là bản đúng: hanshuigudu ghi right=124
	// trong .wor nhưng thư mục region chỉ có tới 123, còn daoxiangcun ghi
	// bottom=108 trong khi có tới v_109. Client cũng dựng lưới từ RECT nằm
	// trong chính path.txt (KPathFinder::Init), nên bot làm y hệt.
	//
	// Toạ độ region là tuyệt đối trên toàn thế giới nên lệch phạm vi không làm
	// sai phép quy đổi MPS <-> ô; chỗ nào path.txt không phủ thì coi như ngoài
	// map và phần di chuyển tự lùi về chế độ đi thẳng.
	worFile := mapdata.WorldFilePath(serverRoot, resource)
	if bounds, err := mapdata.LoadMapBounds(worFile); err == nil {
		if bounds != native.Bounds {
			fmt.Printf("MAPDB_RECT_DIFFERS resource=%s path=%v wor=%v\n", resource, native.Bounds, bounds)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("đọc %s.wor: %w", resource, err)
	}

	walkable := 0
	for x := range native.Width {
		for y := range native.Height {
			if native.Walkable(x, y) {
				walkable++
			}
		}
	}

	var regions []*mapdata.Region
	if !skipObstacles {
		regions, err = loadRegions(serverRoot, resource, native.Bounds)
		if err != nil {
			return err
		}
	}

	if err := database.SaveResource(mapdata.ResourceRecord{
		Resource:    resource,
		Path:        native,
		PathRaw:     raw,
		Regions:     regions,
		WalkableSum: walkable,
	}); err != nil {
		return err
	}
	fmt.Printf("MAPDB_RESOURCE_OK resource=%s grid=%dx%d bus=%d walkable=%d regions=%d path_bytes=%d\n",
		resource, native.Width, native.Height, native.BusCount(), walkable, len(regions), len(raw))
	return nil
}

// loadRegions đọc mọi file region_s.dat trong phạm vi của một map.
func loadRegions(serverRoot, resource string, bounds mapdata.MapBounds) ([]*mapdata.Region, error) {
	regions := make([]*mapdata.Region, 0, 512)
	for y := bounds.Top; y <= bounds.Bottom; y++ {
		for x := bounds.Left; x <= bounds.Right; x++ {
			index := mapdata.RegionIndex{X: x, Y: y}
			region, err := mapdata.LoadRegionFile(mapdata.RegionFilePath(serverRoot, resource, index), index)
			if err != nil {
				if os.IsNotExist(err) {
					continue // region rỗng không có file, đó là bình thường
				}
				return nil, fmt.Errorf("đọc region %d/%d: %w", x, y, err)
			}
			regions = append(regions, region)
		}
	}
	return regions, nil
}

// crossCheckOfficialList đối chiếu manifest tuyển chọn với maplist.txt gốc.
//
// Đây là chốt chặn chống tình trạng manifest bị sửa tay: nếu một map id trong
// manifest trỏ sang tài nguyên khác với danh sách chính thức thì mọi thứ phía
// sau đều sai, và sai lặng lẽ.
func crossCheckOfficialList(settingRoot string, selected []mapdata.MapInfo) {
	official, err := mapdata.LoadMapList(mapdata.MapListPath(settingRoot))
	if err != nil {
		fmt.Fprintf(os.Stderr, "MAPDB_MAPLIST_SKIP error=%q\n", err)
		return
	}
	byID := make(map[int]mapdata.MapInfo, len(official))
	for _, info := range official {
		byID[info.TemplateID] = info
	}

	mismatches := 0
	missing := 0
	for _, info := range selected {
		reference, ok := byID[info.TemplateID]
		if !ok {
			missing++
			fmt.Fprintf(os.Stderr, "MAPDB_MAPLIST_MISSING map_id=%d\n", info.TemplateID)
			continue
		}
		if !strings.EqualFold(reference.Resource, info.Resource) ||
			!strings.EqualFold(reference.InfoFile, info.InfoFile) ||
			!strings.EqualFold(reference.Type, info.Type) {
			mismatches++
			fmt.Fprintf(os.Stderr, "MAPDB_MAPLIST_MISMATCH map_id=%d manifest=%s/%s/%s official=%s/%s/%s\n",
				info.TemplateID, info.Resource, info.InfoFile, info.Type,
				reference.Resource, reference.InfoFile, reference.Type)
		}
	}
	fmt.Printf("MAPDB_MAPLIST_CHECK official=%d selected=%d mismatches=%d missing=%d\n",
		len(official), len(selected), mismatches, missing)
	if mismatches > 0 || missing > 0 {
		fail("manifest tuyển chọn không khớp maplist.txt chính thức")
	}
}

// distinctResources trả về danh sách tài nguyên cần dựng, đã sắp xếp.
func distinctResources(selected []mapdata.MapInfo, filter map[string]bool) []string {
	seen := make(map[string]bool, len(selected))
	for _, info := range selected {
		if len(filter) > 0 && !filter[strings.ToLower(info.Resource)] {
			continue
		}
		seen[info.Resource] = true
	}
	return sortedKeys(seen)
}

// sortedKeys trả về khoá của một tập theo thứ tự tăng dần, để mỗi lần chạy cho
// ra cùng một kết quả.
func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// parseFilter đổi tham số -only thành tập tên tài nguyên viết thường.
func parseFilter(value string) map[string]bool {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	filter := make(map[string]bool)
	for _, item := range strings.Split(value, ",") {
		if item = strings.ToLower(strings.TrimSpace(item)); item != "" {
			filter[item] = true
		}
	}
	return filter
}

// fileSHA256 tính mã băm của một file để ghi vào bảng thông tin chung.
func fileSHA256(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// fail in lỗi ra stderr rồi thoát với mã lỗi 1.
func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "MAPDB_ERROR "+format+"\n", args...)
	os.Exit(1)
}
