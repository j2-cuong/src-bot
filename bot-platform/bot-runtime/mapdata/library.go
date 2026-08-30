package mapdata

import (
	"fmt"
	"math/rand"
	"sync"
	"time"
)

// Library là lớp dùng lúc CHẠY: nó biết map id nào được phép, nạp lười dữ liệu
// địa hình của map đang cần, và tìm đường trên đó.
//
// Nạp lười và có giới hạn số map giữ trong bộ nhớ: một đàn bot có thể rải khắp
// nhiều map, còn map lớn nhất tốn khoảng 4 MB lưới cộng vài MB bảng next-hop.
type Library struct {
	mu sync.Mutex

	db      *DB
	byMapID map[int32]MapInfo

	terrain   map[string]*terrainData // khoá theo TÀI NGUYÊN
	prepared  map[int32]*mapRuntime   // khoá theo MAP ID
	order     []string                // thứ tự nạp tài nguyên, để loại bớt cái cũ nhất
	maxLoaded int

	failed map[string]error

	// Options là tham số tìm đường dùng chung cho mọi map.
	Options RouteOptions
}

// terrainData là dữ liệu vật lý của một tài nguyên đã nằm sẵn trong bộ nhớ.
type terrainData struct {
	path      *NativePath
	obstacles *ObstacleSet
	loadedAt  time.Time
}

// mapRuntime là dữ liệu đã sẵn sàng dùng của MỘT map id: lưới địa hình dùng
// chung theo tài nguyên, cộng tập ô phải tránh riêng của map đó.
//
// Ô phải tránh tính theo InfoFile chứ không theo tài nguyên: hai map dùng chung
// một thư mục địa hình vẫn có thể khai bẫy dịch chuyển khác nhau.
type mapRuntime struct {
	info    MapInfo
	terrain *terrainData
	avoid   map[int32]bool
	traps   int
	// dead là các ô mà LƯỚI nói đi được nhưng SERVER thì không.
	//
	// Lưới path.txt và region_s.dat là ảnh chụp dữ liệu, còn thứ quyết định
	// cuối cùng là server. Có những ô server không cho ai đứng vào — kể cả tài
	// khoản quản trị — mà hai nguồn dữ liệu trên đều khai là đi được. Khi bot
	// gửi lệnh đi, server ACK, rồi nhân vật đứng yên không nhích một MPS nào,
	// thì đó chính là bằng chứng thực nghiệm về một ô như vậy.
	//
	// Ghi lại để lần tìm đường sau né hẳn ra. Không bền hoá xuống đĩa: đây là
	// quan sát của phiên chạy, và dữ liệu địa hình mới nạp lại phải được quyền
	// tự chứng minh.
	dead map[int32]bool
}

// LibraryStats là số liệu để in ra log lúc khởi động.
type LibraryStats struct {
	Maps      int
	Resources int
	Traps     int
	Manifest  string
}

// OpenLibrary mở file dữ liệu địa hình và đọc danh sách map được phép.
func OpenLibrary(path string, maxLoadedMaps int) (*Library, LibraryStats, error) {
	db, err := OpenDB(path)
	if err != nil {
		return nil, LibraryStats{}, err
	}
	return openLibraryDB(db, path, maxLoadedMaps)
}

// OpenLibraryBytes nạp ảnh SQLite đã xác thực thẳng vào RAM. SQLite tự sao
// chép dữ liệu, nên caller có thể xóa slice đầu vào ngay khi hàm trả về.
func OpenLibraryBytes(database []byte, maxLoadedMaps int) (*Library, LibraryStats, error) {
	db, err := openMemoryDB(database)
	if err != nil {
		return nil, LibraryStats{}, err
	}
	return openLibraryDB(db, "embedded protected mapdata", maxLoadedMaps)
}

func openLibraryDB(db *DB, source string, maxLoadedMaps int) (*Library, LibraryStats, error) {
	stats := LibraryStats{}
	maps, err := db.LoadMaps()
	if err != nil {
		db.Close()
		return nil, stats, err
	}
	if len(maps) == 0 {
		db.Close()
		return nil, stats, fmt.Errorf("%s chưa có map nào; chạy tools/mapdb để dựng lại", source)
	}
	mapCount, resourceCount, trapCount, err := db.Counts()
	if err != nil {
		db.Close()
		return nil, stats, err
	}
	manifest, _ := db.Meta("selection_manifest_sha256")

	if maxLoadedMaps <= 0 {
		maxLoadedMaps = 8
	}
	library := &Library{
		db:        db,
		byMapID:   make(map[int32]MapInfo, len(maps)),
		terrain:   make(map[string]*terrainData, maxLoadedMaps),
		prepared:  make(map[int32]*mapRuntime, maxLoadedMaps),
		maxLoaded: maxLoadedMaps,
		failed:    make(map[string]error),
		Options:   RouteOptions{MaxLeg: MaxLegDistance},
	}
	for _, info := range maps {
		library.byMapID[int32(info.TemplateID)] = info
	}
	stats = LibraryStats{Maps: mapCount, Resources: resourceCount, Traps: trapCount, Manifest: manifest}
	return library, stats, nil
}

// Close đóng file dữ liệu địa hình.
func (l *Library) Close() error { return l.db.Close() }

// Info trả về thông tin của một map id. Kết quả thứ hai là false khi map id
// KHÔNG nằm trong danh sách được phép — đây là hàng rào duy nhất, và nó phải
// dựa trên map id chứ không phải tên tài nguyên.
func (l *Library) Info(mapID int32) (MapInfo, bool) {
	info, ok := l.byMapID[mapID]
	return info, ok
}

// Known cho biết map id có dữ liệu địa hình dùng được hay không.
func (l *Library) Known(mapID int32) bool {
	_, ok := l.byMapID[mapID]
	return ok
}

// MapCount trả về số map được phép.
func (l *Library) MapCount() int { return len(l.byMapID) }

// prepare nạp (nếu cần) dữ liệu của một map id và trả về bản dùng được.
func (l *Library) prepare(mapID int32) (*mapRuntime, error) {
	info, ok := l.byMapID[mapID]
	if !ok {
		return nil, fmt.Errorf("map id %d không nằm trong danh sách được phép", mapID)
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if runtime, ok := l.prepared[mapID]; ok {
		l.touch(info.Resource)
		return runtime, nil
	}
	if err, failedBefore := l.failed[info.Resource]; failedBefore {
		return nil, err
	}

	terrain, ok := l.terrain[info.Resource]
	if !ok {
		path, err := l.db.LoadNativePath(info.Resource)
		if err != nil {
			l.failed[info.Resource] = err
			return nil, err
		}
		obstacles, err := l.db.LoadObstacles(info.Resource)
		if err != nil {
			// Thiếu hoặc hỏng dữ liệu vật cản không chặn được việc đi lại: lưới
			// path.txt vẫn đủ để tìm đường, chỉ mất lớp kiểm tra nửa ô.
			obstacles = nil
		}
		terrain = &terrainData{path: path, obstacles: obstacles, loadedAt: time.Now()}
		l.terrain[info.Resource] = terrain
		l.order = append(l.order, info.Resource)
		l.evict()
	} else {
		l.touch(info.Resource)
	}

	traps, err := l.db.LoadTraps(info.InfoFile)
	if err != nil {
		traps = nil
	}
	runtime := &mapRuntime{
		info:    info,
		terrain: terrain,
		avoid:   buildAvoidSet(terrain.path, traps),
		traps:   len(traps),
	}
	l.prepared[mapID] = runtime
	return runtime, nil
}

// touch đánh dấu một tài nguyên vừa được dùng, đẩy nó xuống cuối hàng loại bỏ.
func (l *Library) touch(resource string) {
	for index, name := range l.order {
		if name == resource {
			l.order = append(append(l.order[:index:index], l.order[index+1:]...), resource)
			return
		}
	}
}

// evict bỏ bớt tài nguyên nạp lâu nhất khi vượt giới hạn bộ nhớ.
func (l *Library) evict() {
	for len(l.order) > l.maxLoaded {
		oldest := l.order[0]
		l.order = l.order[1:]
		delete(l.terrain, oldest)
		for mapID, runtime := range l.prepared {
			if runtime.info.Resource == oldest {
				delete(l.prepared, mapID)
			}
		}
	}
}

// buildAvoidSet đổi danh sách ô bẫy sang tập ô cục bộ phải tránh, có nới thêm
// một ô mỗi phía.
//
// Nới biên là cần: server kiểm tra bẫy theo ô mà nhân vật ĐI QUA, còn bot chỉ
// kiểm soát được các điểm mẫu trên đường thẳng. Chừa một ô đệm thì đường đi
// không bao giờ liếm vào mép ô bẫy.
func buildAvoidSet(path *NativePath, traps []TrapPoint) map[int32]bool {
	if len(traps) == 0 {
		return nil
	}
	avoid := make(map[int32]bool, len(traps)*9)
	for _, trap := range traps {
		x, y, ok := path.LocalCell(trap.Position)
		if !ok {
			continue
		}
		for dx := -1; dx <= 1; dx++ {
			for dy := -1; dy <= 1; dy++ {
				if path.InGrid(x+dx, y+dy) {
					avoid[path.key(x+dx, y+dy)] = true
				}
			}
		}
	}
	return avoid
}

// routeOptions dựng tham số tìm đường cho một map cụ thể.
func (l *Library) routeOptions(runtime *mapRuntime) RouteOptions {
	options := l.Options
	if len(runtime.avoid) > 0 || len(runtime.dead) > 0 {
		path := runtime.terrain.path
		avoid := runtime.avoid
		dead := runtime.dead
		options.AvoidCell = func(x, y int) bool {
			key := path.key(x, y)
			return avoid[key] || dead[key]
		}
	}
	if runtime.terrain.obstacles != nil {
		obstacles := runtime.terrain.obstacles
		options.Blocked = obstacles.Blocked
	}
	return options
}

// MarkDeadCell ghi nhận một ô mà server đã CHỨNG MINH là không đi vào được, để
// mọi lần tìm đường sau trên map đó né hẳn nó.
//
// Nơi gọi phải chắc chắn: chỉ dùng khi đã gửi lệnh đi, server ACK, mà nhân vật
// không dịch chuyển sau nhiều nhịp. Đánh dấu nhầm chỉ làm đường đi dài thêm
// một ô, còn không đánh dấu thì nhân vật lặp lại đúng lệnh hỏng vô hạn.
//
// Trả về true khi đây là lần đầu ô này bị đánh dấu, để nơi gọi ghi log đúng một
// lần thay vì mỗi nhịp.
func (l *Library) MarkDeadCell(mapID int32, point Point) bool {
	runtime, err := l.prepare(mapID)
	if err != nil {
		return false
	}
	x, y, ok := runtime.terrain.path.LocalCell(point)
	if !ok {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if runtime.dead == nil {
		runtime.dead = make(map[int32]bool, 8)
	}
	key := runtime.terrain.path.key(x, y)
	if runtime.dead[key] {
		return false
	}
	runtime.dead[key] = true
	return true
}

// Route tìm đường trên một map. Đây là điểm vào duy nhất của phần hành vi bot.
func (l *Library) Route(mapID int32, from, to Point) (Route, error) {
	runtime, err := l.prepare(mapID)
	if err != nil {
		return Route{}, err
	}
	return runtime.terrain.path.Route(from, to, l.routeOptions(runtime))
}

// Terrain trả về lưới địa hình của một map, để nơi gọi nắn điểm đích về ô đi
// được trước khi tìm đường.
func (l *Library) Terrain(mapID int32) (*NativePath, error) {
	runtime, err := l.prepare(mapID)
	if err != nil {
		return nil, err
	}
	return runtime.terrain.path, nil
}

// Walkable cho biết một điểm MPS trên map có đứng được hay không, xét cả lưới
// path.txt lẫn nửa ô cản hình tam giác của server.
func (l *Library) Walkable(mapID int32, point Point) bool {
	runtime, err := l.prepare(mapID)
	if err != nil {
		return false
	}
	x, y, ok := runtime.terrain.path.LocalCell(point)
	if !ok || !runtime.terrain.path.Walkable(x, y) {
		return false
	}
	if runtime.terrain.obstacles != nil && runtime.terrain.obstacles.Blocked(point) {
		return false
	}
	return true
}

// NearestWalkable nắn một điểm về ô đi được gần nhất, tránh cả ô bẫy.
//
// Dùng cho điểm đứng cạnh đội trưởng: điểm tính bằng lượng giác rất dễ rơi vào
// tường, mà gửi lệnh đi vào tường thì server chỉ cho nhân vật đứng chết.
func (l *Library) NearestWalkable(mapID int32, point Point) (Point, bool) {
	return l.NearestWalkableWithin(mapID, point, defaultRepairRadius)
}

// NearestWalkableWithin giống NearestWalkable nhưng chặn bán kính nắn theo số ô
// cho trước.
//
// Bán kính mặc định là 24 ô, tức 768 MPS. Với một ĐÍCH ĐƯỜNG DÀI thì rộng như
// vậy là đúng: thà tới gần còn hơn không đi. Nhưng với một điểm chỉ cách mốc
// vài chục MPS — chỗ đứng trong đội hình chẳng hạn — nó cho phép điểm nắn nhảy
// xa gấp nhiều lần chính khoảng cách đội hình, và rơi vào bất kỳ ô trống nào
// tìm thấy trước, kể cả ô bot đang đứng. Người gọi phải tự chọn bán kính hợp
// với ý nghĩa của điểm mình đang nắn.
func (l *Library) NearestWalkableWithin(mapID int32, point Point, radiusCells int) (Point, bool) {
	runtime, err := l.prepare(mapID)
	if err != nil {
		return point, false
	}
	if radiusCells <= 0 {
		radiusCells = defaultRepairRadius
	}
	path := runtime.terrain.path
	x, y, ok := path.LocalCell(point)
	if !ok {
		return point, false
	}
	avoid := func(cx, cy int) bool { return runtime.avoid[path.key(cx, cy)] }
	fixedX, fixedY, ok := path.repair(x, y, radiusCells, avoid)
	if !ok {
		// Toàn vùng quanh đó là bẫy hoặc vật cản: thử lại mà không né bẫy còn
		// hơn là bỏ hẳn việc bám theo. Vẫn giữ nguyên bán kính người gọi đã
		// chọn — nới ra ở đây là lại đưa điểm nắn đi xa đúng như trước.
		fixedX, fixedY, ok = path.repair(x, y, radiusCells, nil)
		if !ok {
			return point, false
		}
	}
	candidate := path.CellPoint(fixedX, fixedY)
	if runtime.terrain.obstacles != nil && runtime.terrain.obstacles.Blocked(candidate) {
		// Tâm ô rơi đúng nửa tam giác bị cản: thử bốn góc phần tư của ô.
		for _, offset := range [4]Point{{X: -8, Y: -8}, {X: 8, Y: -8}, {X: -8, Y: 8}, {X: 8, Y: 8}} {
			shifted := Point{X: candidate.X + offset.X, Y: candidate.Y + offset.Y}
			if !runtime.terrain.obstacles.Blocked(shifted) {
				return shifted, true
			}
		}
	}
	return candidate, true
}

// RandomWalkable chọn ngẫu nhiên một điểm đi được trong bán kính cho trước,
// dùng cho chế độ đi lang thang khi bot không bám theo ai.
func (l *Library) RandomWalkable(mapID int32, from Point, radius float64, random *rand.Rand) (Point, bool) {
	runtime, err := l.prepare(mapID)
	if err != nil {
		return from, false
	}
	path := runtime.terrain.path
	if radius <= 0 {
		radius = 4 * MaxLegDistance
	}
	cellRadius := max(int(radius)/CellSize, 4)
	originX, originY, ok := path.LocalCell(from)
	if !ok {
		return from, false
	}
	for range 64 {
		x := originX + random.Intn(2*cellRadius+1) - cellRadius
		y := originY + random.Intn(2*cellRadius+1) - cellRadius
		if !path.Walkable(x, y) || path.Bus(x, y) <= 0 {
			continue
		}
		if runtime.avoid[path.key(x, y)] {
			continue
		}
		candidate := path.CellPoint(x, y)
		if Distance(from, candidate) < float64(CellSize*8) {
			continue
		}
		if runtime.terrain.obstacles != nil && runtime.terrain.obstacles.Blocked(candidate) {
			continue
		}
		return candidate, true
	}
	return from, false
}

// LoadedResources trả về số tài nguyên đang giữ trong bộ nhớ, dùng cho log.
func (l *Library) LoadedResources() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.terrain)
}

// Describe mô tả ngắn gọn một map để in ra log.
func (l *Library) Describe(mapID int32) string {
	info, ok := l.byMapID[mapID]
	if !ok {
		return fmt.Sprintf("id=%d chưa được cấp phép", mapID)
	}
	return fmt.Sprintf("%s (%s/%s)", info.Name, info.Resource, info.Type)
}
