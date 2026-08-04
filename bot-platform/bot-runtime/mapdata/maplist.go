package mapdata

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// MapInfo là một dòng trong maplist.txt của server.
//
// InfoFile được giữ nguyên chứ không suy ra từ Resource: nhiều map dùng chung
// một thư mục địa hình nhưng khác bộ NPC/bẫy, và đó chính là chỗ dễ nhầm lẫn
// nhất khi gộp dữ liệu theo tài nguyên.
type MapInfo struct {
	TemplateID int    // id map server dùng (cột TemplateId)
	Name       string // tên hiển thị
	Resource   string // tên thư mục trong map_publish (cột ResName)
	InfoFile   string // thư mục setting/map/map_info (cột InfoFile)
	Type       string // village, city, tasksafe, fight, faction...
}

// Safe cho biết map có thuộc nhóm an toàn để bot đi lang thang hay không.
func (m MapInfo) Safe() bool {
	return m.Type == "village" || m.Type == "city" || m.Type == "tasksafe"
}

// Chỉ số cột trong maplist.txt:
// MapName, TemplateId, ResName, InfoFile, MapType, ...
const (
	mapListColumnName     = 0
	mapListColumnID       = 1
	mapListColumnResource = 2
	mapListColumnInfoFile = 3
	mapListColumnType     = 4
	mapListColumnCount    = 5
)

// LoadMapList đọc maplist.txt và trả về danh sách map, bỏ hai dòng tiêu đề.
func LoadMapList(path string) ([]MapInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	result := make([]MapInfo, 0, 1024)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for line := 0; scanner.Scan(); line++ {
		if line < 2 {
			continue // dòng 0 là tên cột, dòng 1 là mô tả cột
		}
		columns := strings.Split(strings.TrimRight(scanner.Text(), "\r"), "\t")
		if len(columns) < mapListColumnCount {
			continue
		}
		templateID, err := strconv.Atoi(strings.TrimSpace(columns[mapListColumnID]))
		if err != nil {
			continue
		}
		resource := strings.TrimSpace(columns[mapListColumnResource])
		if resource == "" {
			continue
		}
		// InfoFile giữ nguyên, kể cả khi trống. Một số map thật sự không có thư
		// mục info (ví dụ id 1720), và tự thay bằng tên tài nguyên sẽ khiến bot
		// đi đọc bẫy của một map khác.
		infoFile := strings.TrimSpace(columns[mapListColumnInfoFile])
		result = append(result, MapInfo{
			TemplateID: templateID,
			Name:       strings.TrimSpace(columns[mapListColumnName]),
			Resource:   resource,
			InfoFile:   infoFile,
			Type:       strings.TrimSpace(columns[mapListColumnType]),
		})
	}
	return result, scanner.Err()
}

// LoadSelectedMapIDs đọc manifest selected-map-ids.tsv — danh sách map id ĐƯỢC
// PHÉP, do bước trích xuất dữ liệu địa hình sinh ra.
//
// File này là quyền cao nhất. Nhiều map id dùng chung một thư mục tài nguyên
// (ví dụ mười một id trỏ vào linanfu), nên KHÔNG bao giờ được suy ngược từ tài
// nguyên ra map id: làm vậy là tự cấp phép cho những id chưa từng được chọn.
func LoadSelectedMapIDs(path string) ([]MapInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	result := make([]MapInfo, 0, 1024)
	seen := make(map[int]bool, 1024)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for line := 0; scanner.Scan(); line++ {
		text := strings.TrimRight(scanner.Text(), "\r")
		if line == 0 {
			continue // map_id, map_name, resource, info_file, map_type, selection_source
		}
		columns := strings.Split(text, "\t")
		if len(columns) < 5 {
			continue
		}
		templateID, err := strconv.Atoi(strings.TrimSpace(columns[0]))
		if err != nil {
			continue
		}
		if seen[templateID] {
			return nil, fmt.Errorf("map id %d xuất hiện hai lần trong %s", templateID, path)
		}
		seen[templateID] = true
		result = append(result, MapInfo{
			TemplateID: templateID,
			Name:       strings.TrimSpace(columns[1]),
			Resource:   strings.TrimSpace(columns[2]),
			InfoFile:   strings.TrimSpace(columns[3]),
			Type:       strings.TrimSpace(columns[4]),
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("%s không có dòng map nào", path)
	}
	return result, nil
}

// MapBounds là phạm vi region của một map, đọc từ khoá rect trong file .wor.
type MapBounds struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

// Contains cho biết một region có nằm trong phạm vi map hay không.
func (b MapBounds) Contains(index RegionIndex) bool {
	return index.X >= b.Left && index.X <= b.Right && index.Y >= b.Top && index.Y <= b.Bottom
}

// LoadMapBounds đọc file <tài nguyên>.wor và lấy khoá rect = left,top,right,bottom
// theo chỉ số region.
func LoadMapBounds(path string) (MapBounds, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return MapBounds{}, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found || !strings.EqualFold(strings.TrimSpace(key), "rect") {
			continue
		}
		parts := strings.Split(strings.TrimSpace(value), ",")
		if len(parts) != 4 {
			continue
		}
		numbers := make([]int32, 4)
		for index, part := range parts {
			parsed, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil {
				return MapBounds{}, fmt.Errorf("rect có giá trị không phải số: %q", part)
			}
			numbers[index] = int32(parsed)
		}
		return MapBounds{Left: numbers[0], Top: numbers[1], Right: numbers[2], Bottom: numbers[3]}, nil
	}
	return MapBounds{}, fmt.Errorf("không tìm thấy khoá rect trong %s", path)
}

// TrapPoint là một ô bẫy dịch chuyển: bước lên là bị đưa sang map khác.
//
// Đây chính là "giao điểm giữa các map". Với chế độ bám đội trưởng nó là mối
// nguy: đi ngang qua một ô như vậy là đổi map ngoài ý muốn, mất dấu đội trưởng
// và kéo theo cả việc server phải nạp region ở map mới.
type TrapPoint struct {
	Destination string // tên file bẫy, thường là to_<tài nguyên đích>
	Position    Point
}

// LoadTraps đọc mọi file bẫy của một map trong thư mục setting của server:
// setting/map/map_info/<info_file>/trap/*.txt, mỗi file hai cột TRAPX, TRAPY
// theo toạ độ MPS.
func LoadTraps(settingRoot, infoFile string) ([]TrapPoint, error) {
	if strings.TrimSpace(infoFile) == "" {
		return nil, nil // map không khai thư mục info thì cũng không có bẫy
	}
	directory := filepath.Join(settingRoot, "map", "map_info", infoFile, "trap")
	entries, err := os.ReadDir(directory)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	result := make([]TrapPoint, 0, 64)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".txt") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		destination := strings.TrimSuffix(name, filepath.Ext(name))
		file, err := os.Open(filepath.Join(directory, name))
		if err != nil {
			return nil, err
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 32*1024), 256*1024)
		for line := 0; scanner.Scan(); line++ {
			if line == 0 {
				continue // TRAPX \t TRAPY
			}
			columns := strings.Split(strings.TrimRight(scanner.Text(), "\r"), "\t")
			if len(columns) < 2 {
				continue
			}
			x, errX := strconv.Atoi(strings.TrimSpace(columns[0]))
			y, errY := strconv.Atoi(strings.TrimSpace(columns[1]))
			if errX != nil || errY != nil {
				continue
			}
			result = append(result, TrapPoint{
				Destination: destination,
				Position:    Point{X: int32(x), Y: int32(y)},
			})
		}
		readErr := scanner.Err()
		file.Close()
		if readErr != nil {
			return nil, readErr
		}
	}
	return result, nil
}

// NpcSpot là vị trí một NPC đứng, lấy từ info.txt của map. NPC không bao giờ
// được đặt trong vật cản nên đây là điểm đi được đã xác nhận sẵn.
type NpcSpot struct {
	Name       string
	TemplateID uint16
	Position   Point
}

// LoadNpcSpots đọc info.txt của một map và trả về mọi NPC có toạ độ hợp lệ.
func LoadNpcSpots(path string) ([]NpcSpot, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	const columnName, columnTemplateID, columnX, columnY = 0, 2, 14, 15
	result := make([]NpcSpot, 0, 128)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for line := 0; scanner.Scan(); line++ {
		if line == 0 {
			continue // dòng tiêu đề
		}
		columns := strings.Split(strings.TrimRight(scanner.Text(), "\r"), "\t")
		if len(columns) <= columnY {
			continue
		}
		templateID, errTemplate := strconv.Atoi(strings.TrimSpace(columns[columnTemplateID]))
		x, errX := strconv.Atoi(strings.TrimSpace(columns[columnX]))
		y, errY := strconv.Atoi(strings.TrimSpace(columns[columnY]))
		if errTemplate != nil || templateID <= 0 || templateID > 0xffff || errX != nil || errY != nil || x <= 0 || y <= 0 {
			continue
		}
		result = append(result, NpcSpot{
			Name:       strings.TrimSpace(columns[columnName]),
			TemplateID: uint16(templateID),
			Position:   Point{X: int32(x), Y: int32(y)},
		})
	}
	return result, scanner.Err()
}

// LoadNpcTemplateSpots reads every map with an info file and indexes all spawn
// points for one NPC template by map template id. Characters can reconnect in
// task and event maps, so restricting this to city/village maps can strand them.
func LoadNpcTemplateSpots(settingRoot string, templateID uint16) (map[int32][]Point, error) {
	maps, err := LoadMapList(MapListPath(settingRoot))
	if err != nil {
		return nil, err
	}
	result := make(map[int32][]Point)
	spotsByInfoFile := make(map[string][]NpcSpot)
	missingInfoFiles := make(map[string]bool)
	for _, info := range maps {
		if info.InfoFile == "" {
			continue
		}
		if missingInfoFiles[info.InfoFile] {
			continue
		}
		spots, loaded := spotsByInfoFile[info.InfoFile]
		if !loaded {
			spots, err = LoadNpcSpots(NpcInfoPath(settingRoot, info.InfoFile))
			if err != nil {
				if os.IsNotExist(err) {
					missingInfoFiles[info.InfoFile] = true
					continue
				}
				return nil, fmt.Errorf("load NPC spots for map %d: %w", info.TemplateID, err)
			}
			spotsByInfoFile[info.InfoFile] = spots
		}
		for _, spot := range spots {
			if spot.TemplateID == templateID {
				mapID := int32(info.TemplateID)
				result[mapID] = append(result[mapID], spot.Position)
			}
		}
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("NPC template %d has no spawn in %s", templateID, settingRoot)
	}
	return result, nil
}

// NpcInfoPath dựng đường dẫn tới info.txt của một map trong thư mục setting.
func NpcInfoPath(settingRoot, infoFile string) string {
	return filepath.Join(settingRoot, "map", "map_info", infoFile, "info.txt")
}

// MapListPath dựng đường dẫn tới maplist.txt trong thư mục setting.
func MapListPath(settingRoot string) string {
	return filepath.Join(settingRoot, "map", "maplist.txt")
}

// WorldFilePath dựng đường dẫn tới file .wor mô tả phạm vi region của một map.
func WorldFilePath(mapPublishRoot, resource string) string {
	return filepath.Join(mapPublishRoot, resource+".wor")
}

// NativePathFile dựng đường dẫn tới path.txt của một tài nguyên trong bộ dữ liệu
// đã trích xuất từ client.
func NativePathFile(clientRoot, resource string) string {
	return filepath.Join(clientRoot, resource, "path.txt")
}
