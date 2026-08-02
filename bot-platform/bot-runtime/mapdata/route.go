package mapdata

import (
	"container/heap"
	"errors"
	"fmt"
)

// MaxLegDistance là độ dài tối đa của một chặng bot gửi cho server.
//
// Server huỷ lệnh khi đích cách quá MAX_MOVE_DIS = 5000 MPS trên MỘT TRỤC
// (KNpc::ServeMove). Giữ chặng ở 2000 MPS theo đường chim bay nghĩa là mỗi trục
// luôn dưới 2000, còn rất xa ngưỡng, kể cả khi vị trí bot lệch một nhịp so với
// server.
const MaxLegDistance = 2000

// Chi phí một bước trên lưới, giữ nguyên tỉ lệ 10/14 của engine gốc
// (KPathFinder::ExpandTargetPoint) để đường đi có hình dạng giống client thật.
const (
	stepCostStraight = 10
	stepCostDiagonal = 14
)

// ErrNoRoute là lỗi trả về khi không tồn tại đường đi giữa hai điểm.
var ErrNoRoute = errors.New("không có đường đi")

// RouteOptions là tham số của một lần tìm đường.
type RouteOptions struct {
	// MaxLeg là độ dài tối đa một chặng, theo MPS. Để 0 thì dùng MaxLegDistance.
	MaxLeg float64
	// AvoidCell đánh dấu ô cục bộ phải tránh, ví dụ ô có bẫy dịch chuyển sang
	// map khác. Ô đích được miễn trừ: nếu đội trưởng đứng ngay trên đó thì vẫn
	// phải tới được.
	AvoidCell func(x, y int) bool
	// Blocked kiểm tra chính xác tới NỬA Ô bằng dữ liệu region_s.dat của server.
	// Lưới path.txt chỉ có độ phân giải một ô nên không phân biệt được ô cản
	// hình tam giác; hàm này là lớp kiểm tra thứ hai. Để nil thì bỏ qua.
	Blocked func(Point) bool
	// NodeBudget giới hạn số ô mỗi lần tìm đường cục bộ được mở, chống việc một
	// map hỏng dữ liệu làm treo bot. Để 0 thì dùng defaultNodeBudget.
	NodeBudget int
	// RepairRadius là bán kính (tính theo ô) tìm ô đi được gần nhất khi điểm
	// xuất phát hoặc điểm đích rơi vào vật cản. Để 0 thì dùng defaultRepairRadius.
	RepairRadius int
}

const (
	defaultNodeBudget    = 60000
	defaultRepairRadius  = 24
	maxStringPullLookahd = 96
)

// Route là kết quả tìm đường, kèm số liệu để in ra log khi chạy thật.
type Route struct {
	// Legs là danh sách điểm MPS phải đi qua, KHÔNG gồm điểm xuất phát. Mỗi
	// phần tử là một lệnh c2s_npcrun.
	Legs []Point
	// GridCells là số ô của đường thô trước khi rút gọn.
	GridCells int
	// BusHops là số trạm trung chuyển đường đi phải đi qua.
	BusHops int
	// Expanded là tổng số ô A* đã mở, dùng để phát hiện map nặng bất thường.
	Expanded int
	// RepairedStart/RepairedGoal bật lên khi điểm đầu/cuối phải nắn về ô đi được
	// gần nhất. Bật thường xuyên nghĩa là dữ liệu địa hình lệch với server.
	RepairedStart bool
	RepairedGoal  bool
}

// Route tìm đường từ from tới to trên map này.
//
// Thuật toán bám đúng KPathFinder::SearchNextPath của client:
//
//  1. Quy hai đầu về ô lưới, nắn vào ô đi được gần nhất nếu rơi vào vật cản.
//  2. Tra trạm của hai đầu. Cùng trạm thì tìm đường cục bộ thẳng tới đích.
//  3. Khác trạm thì lần theo bảng next-hop để có dãy trạm phải đi qua, rồi tìm
//     đường cục bộ giữa từng cặp trạm liền kề.
//  4. Rút gọn đường thô bằng kiểm tra tầm nhìn thẳng, rồi cắt thành chặng ngắn
//     hơn MaxLeg.
//
// Đây là điểm khác cốt lõi so với đồ thị waypoint tự chế: bảng next-hop do
// chính công cụ của game sinh ra nên nó biết mọi hành lang hẹp, còn đồ thị lấy
// mẫu thưa thì không.
func (p *NativePath) Route(from, to Point, options RouteOptions) (Route, error) {
	result := Route{}
	maxLeg := options.MaxLeg
	if maxLeg <= 0 {
		maxLeg = MaxLegDistance
	}
	if options.NodeBudget <= 0 {
		options.NodeBudget = defaultNodeBudget
	}
	if options.RepairRadius <= 0 {
		options.RepairRadius = defaultRepairRadius
	}

	startX, startY, ok := p.LocalCell(from)
	if !ok {
		return result, fmt.Errorf("%s: điểm xuất phát %d,%d ngoài map", p.Resource, from.X, from.Y)
	}
	goalX, goalY, ok := p.LocalCell(to)
	if !ok {
		return result, fmt.Errorf("%s: điểm đích %d,%d ngoài map", p.Resource, to.X, to.Y)
	}

	// Điểm đích được phép nằm trên ô cần tránh, điểm xuất phát cũng vậy: bot có
	// thể đang đứng sẵn ở đó. Chỉ đường đi ở giữa mới phải né.
	if startX, startY, ok = p.repair(startX, startY, options.RepairRadius, nil); !ok {
		return result, fmt.Errorf("%s: không có ô đi được quanh điểm xuất phát", p.Resource)
	}
	result.RepairedStart = startX != mustCellX(p, from) || startY != mustCellY(p, from)
	if goalX, goalY, ok = p.repair(goalX, goalY, options.RepairRadius, nil); !ok {
		return result, fmt.Errorf("%s: không có ô đi được quanh điểm đích", p.Resource)
	}
	result.RepairedGoal = goalX != mustCellX(p, to) || goalY != mustCellY(p, to)

	if startX == goalX && startY == goalY {
		return result, nil
	}

	waypoints, hops, err := p.busChain(startX, startY, goalX, goalY)
	if err != nil {
		return result, err
	}
	result.BusHops = hops

	grid := make([]int32, 0, 256)
	grid = append(grid, p.key(startX, startY))
	for index := 1; index < len(waypoints); index++ {
		fromKey := grid[len(grid)-1]
		fx, fy := p.unkey(fromKey)
		tx, ty := waypoints[index].x, waypoints[index].y
		if fx == tx && fy == ty {
			continue
		}
		segment, expanded, err := p.search(fx, fy, tx, ty, goalX, goalY, options)
		result.Expanded += expanded
		if err != nil {
			// Một trạm trung gian không tới được thì thử bắn thẳng tới đích:
			// bảng next-hop được sinh ngoại tuyến, có map nó lệch với địa hình
			// đã sửa về sau.
			segment, expanded, err = p.search(fx, fy, goalX, goalY, goalX, goalY, options)
			result.Expanded += expanded
			if err != nil {
				return result, err
			}
			grid = append(grid, segment...)
			break
		}
		grid = append(grid, segment...)
	}
	result.GridCells = len(grid)
	if len(grid) < 2 {
		return result, ErrNoRoute
	}

	result.Legs = p.stringPull(grid, from, to, maxLeg, options)
	if len(result.Legs) == 0 {
		return result, ErrNoRoute
	}
	return result, nil
}

// busChain dựng dãy ô phải đi qua: ô xuất phát, các trạm trung chuyển theo bảng
// next-hop, rồi ô đích.
func (p *NativePath) busChain(startX, startY, goalX, goalY int) ([]gridCell, int, error) {
	chain := []gridCell{{startX, startY}}

	startBus := p.Bus(startX, startY)
	goalBus := p.Bus(goalX, goalY)
	if startBus <= 0 || goalBus <= 0 {
		return nil, 0, fmt.Errorf("%s: ô không thuộc trạm nào (start=%d goal=%d)", p.Resource, startBus, goalBus)
	}
	if startBus == goalBus {
		return append(chain, gridCell{goalX, goalY}), 0, nil
	}

	current := startBus - 1
	target := goalBus - 1
	hops := 0
	for current != target {
		next := p.NextBus(current, target)
		if next < 0 {
			return nil, hops, fmt.Errorf("%w: trạm %d không tới được trạm %d", ErrNoRoute, current, target)
		}
		if next == current {
			return nil, hops, fmt.Errorf("%w: bảng next-hop quẩn tại trạm %d", ErrNoRoute, current)
		}
		x, y, ok := p.BusCell(next)
		if !ok {
			return nil, hops, fmt.Errorf("%w: trạm %d không có toạ độ", ErrNoRoute, next)
		}
		chain = append(chain, gridCell{x, y})
		current = next
		hops++
		if hops > p.busN {
			return nil, hops, fmt.Errorf("%w: chuỗi trạm dài bất thường", ErrNoRoute)
		}
	}
	return append(chain, gridCell{goalX, goalY}), hops, nil
}

// gridCell là một ô cục bộ trong chuỗi điểm phải đi qua.
type gridCell struct{ x, y int }

// search chạy A* trên lưới ô giữa hai điểm, có phạt theo factor và CẤM cắt góc
// vật cản. Trả về danh sách khoá ô, không gồm ô xuất phát.
//
// finalX/finalY là ô đích cuối cùng của cả hành trình: ô đó luôn được phép đi
// vào kể cả khi nằm trong vùng cần tránh.
func (p *NativePath) search(startX, startY, goalX, goalY, finalX, finalY int, options RouteOptions) ([]int32, int, error) {
	if !p.Walkable(startX, startY) || !p.Walkable(goalX, goalY) {
		return nil, 0, fmt.Errorf("%w: đầu chặng nằm trong vật cản", ErrNoRoute)
	}
	startKey := p.key(startX, startY)
	goalKey := p.key(goalX, goalY)
	if startKey == goalKey {
		return nil, 0, nil
	}

	blockedByAvoid := func(x, y int) bool {
		if options.AvoidCell == nil {
			return false
		}
		if x == finalX && y == finalY {
			return false
		}
		if x == goalX && y == goalY {
			return false
		}
		return options.AvoidCell(x, y)
	}

	cost := map[int32]int{startKey: 0}
	parent := make(map[int32]int32, 256)
	closed := make(map[int32]bool, 256)
	queue := &cellQueue{}
	heap.Init(queue)
	heap.Push(queue, cellItem{key: startKey, priority: octile(startX, startY, goalX, goalY)})

	expanded := 0
	for queue.Len() > 0 {
		item := heap.Pop(queue).(cellItem)
		if closed[item.key] {
			continue
		}
		closed[item.key] = true
		expanded++
		if item.key == goalKey {
			return reconstructCells(parent, startKey, goalKey), expanded, nil
		}
		if expanded > options.NodeBudget {
			return nil, expanded, fmt.Errorf("%w: vượt ngân sách %d ô", ErrNoRoute, options.NodeBudget)
		}

		x, y := p.unkey(item.key)
		currentCost := cost[item.key]
		currentFactor := p.Factor(x, y)
		for _, step := range neighbourSteps {
			nx, ny := x+step.dx, y+step.dy
			if !p.Walkable(nx, ny) {
				continue
			}
			nextKey := p.key(nx, ny)
			if closed[nextKey] {
				continue
			}
			if blockedByAvoid(nx, ny) {
				continue
			}
			base := stepCostStraight
			if step.dx != 0 && step.dy != 0 {
				// Cấm cắt góc: đi chéo chỉ hợp lệ khi cả hai ô kề đều trống.
				// Server đi từng bước nhỏ và né vật cản cục bộ, nên một đường
				// chéo lách qua khe góc sẽ làm nhân vật đứng chết tại chỗ.
				if !p.Walkable(x+step.dx, y) || !p.Walkable(x, y+step.dy) {
					continue
				}
				base = stepCostDiagonal
			}
			candidate := currentCost + base*(currentFactor+p.Factor(nx, ny))/2
			if existing, seen := cost[nextKey]; seen && candidate >= existing {
				continue
			}
			cost[nextKey] = candidate
			parent[nextKey] = item.key
			heap.Push(queue, cellItem{key: nextKey, priority: candidate + octile(nx, ny, goalX, goalY)})
		}
	}
	return nil, expanded, fmt.Errorf("%w: hết ô để mở", ErrNoRoute)
}

// neighbourSteps là 8 hướng đi, đúng thứ tự quét của engine gốc.
var neighbourSteps = [8]struct{ dx, dy int }{
	{-1, -1}, {0, -1}, {1, -1},
	{-1, 0}, {1, 0},
	{-1, 1}, {0, 1}, {1, 1},
}

// octile là hàm ước lượng khoảng cách còn lại, nhân với chân thang phạt để luôn
// nhỏ hơn hoặc bằng chi phí thật (điều kiện A* cho đường ngắn nhất).
func octile(x1, y1, x2, y2 int) int {
	dx := abs(x1 - x2)
	dy := abs(y1 - y2)
	shorter := min(dx, dy)
	return (stepCostStraight*(dx+dy) - (2*stepCostStraight-stepCostDiagonal)*shorter) * FactorBase
}

// reconstructCells dựng lại đường đi từ bảng cha, bỏ ô xuất phát.
func reconstructCells(parent map[int32]int32, startKey, goalKey int32) []int32 {
	reversed := make([]int32, 0, 64)
	for key := goalKey; key != startKey; {
		reversed = append(reversed, key)
		previous, ok := parent[key]
		if !ok {
			break
		}
		key = previous
	}
	path := make([]int32, 0, len(reversed))
	for index := len(reversed) - 1; index >= 0; index-- {
		path = append(path, reversed[index])
	}
	return path
}

// stringPull rút gọn đường thô trên lưới thành ít chặng nhất mà vẫn bảo đảm mỗi
// chặng là một đoạn thẳng đi được, rồi cắt các chặng dài quá ngưỡng.
//
// Bước này quan trọng với tải server: server không tìm đường dài hộ, nó chỉ bước
// dần về đích và né vật cản cục bộ. Chặng thẳng và trống thì server đi một mạch;
// chặng cắt qua tường thì nhân vật đứng chết.
func (p *NativePath) stringPull(grid []int32, from, to Point, maxLeg float64, options RouteOptions) []Point {
	points := make([]Point, 0, len(grid))
	for _, key := range grid {
		x, y := p.unkey(key)
		points = append(points, p.CellPoint(x, y))
	}
	// Chặng cuối nhắm đúng vào điểm đích thật chứ không phải tâm ô, để bot dừng
	// sát đội trưởng thay vì lệch nửa ô.
	if last := len(points) - 1; last >= 0 && p.clearLine(points[last], to, options) {
		points[last] = to
	}

	legs := make([]Point, 0, 16)
	anchor := from
	index := 0
	for index < len(points) {
		best := index
		for candidate := index; candidate < len(points) && candidate < index+maxStringPullLookahd; candidate++ {
			if Distance(anchor, points[candidate]) > maxLeg {
				break
			}
			if !p.clearLine(anchor, points[candidate], options) {
				continue
			}
			best = candidate
		}
		target := points[best]
		if Distance(anchor, target) < 1 {
			// Ô này trùng vị trí hiện tại, bỏ qua để không gửi lệnh rỗng.
			index = best + 1
			continue
		}
		legs = append(legs, target)
		anchor = target
		index = best + 1
	}
	if len(legs) == 0 {
		return nil
	}
	return splitLongLegs(from, legs, maxLeg)
}

// clearLine kiểm tra đoạn thẳng giữa hai điểm MPS có đi được suốt hay không.
//
// Lấy mẫu theo bước 1/4 ô: đủ dày để không lọt qua một ô cản đơn lẻ, mà vẫn rẻ.
// Với mỗi mẫu kiểm tra hai lớp: lưới path.txt (độ phân giải một ô) và, nếu có
// dữ liệu region của server, cả nửa ô cản hình tam giác.
func (p *NativePath) clearLine(from, to Point, options RouteOptions) bool {
	distance := Distance(from, to)
	steps := int(distance/(CellSize/4)) + 1
	for step := 0; step <= steps; step++ {
		ratio := float64(step) / float64(steps)
		sample := Point{
			X: from.X + int32(float64(to.X-from.X)*ratio),
			Y: from.Y + int32(float64(to.Y-from.Y)*ratio),
		}
		x, y, ok := p.LocalCell(sample)
		if !ok || !p.Walkable(x, y) {
			return false
		}
		if options.AvoidCell != nil && options.AvoidCell(x, y) && step != steps {
			return false
		}
		if options.Blocked != nil && options.Blocked(sample) {
			return false
		}
	}
	return true
}

// splitLongLegs cắt các chặng dài hơn ngưỡng thành nhiều chặng ngắn. Đoạn thẳng
// đã được xác nhận trống nên cắt ở đâu cũng an toàn.
func splitLongLegs(start Point, legs []Point, maxLeg float64) []Point {
	result := make([]Point, 0, len(legs)+4)
	previous := start
	for _, leg := range legs {
		distance := Distance(previous, leg)
		if distance <= maxLeg {
			result = append(result, leg)
			previous = leg
			continue
		}
		pieces := int(distance/maxLeg) + 1
		for piece := 1; piece <= pieces; piece++ {
			ratio := float64(piece) / float64(pieces)
			result = append(result, Point{
				X: previous.X + int32(float64(leg.X-previous.X)*ratio),
				Y: previous.Y + int32(float64(leg.Y-previous.Y)*ratio),
			})
		}
		previous = leg
	}
	return result
}

// repair tìm ô đi được gần nhất quanh một ô, quét theo vành tăng dần.
//
// Engine chỉ xét 8 ô kề (KPathFinder::RepairPos). Bot cần rộng hơn: toạ độ đội
// trưởng do server báo có thể rơi vào ô mà lưới path.txt coi là cản, và bỏ cuộc
// ở đó nghĩa là không bao giờ bám theo được.
func (p *NativePath) repair(x, y, radius int, avoid func(int, int) bool) (int, int, bool) {
	usable := func(cx, cy int) bool {
		if !p.Walkable(cx, cy) || p.Bus(cx, cy) <= 0 {
			return false
		}
		return avoid == nil || !avoid(cx, cy)
	}
	if usable(x, y) {
		return x, y, true
	}
	for ring := 1; ring <= radius; ring++ {
		for offset := -ring; offset <= ring; offset++ {
			candidates := [4][2]int{
				{x + offset, y - ring},
				{x + offset, y + ring},
				{x - ring, y + offset},
				{x + ring, y + offset},
			}
			for _, candidate := range candidates {
				if usable(candidate[0], candidate[1]) {
					return candidate[0], candidate[1], true
				}
			}
		}
	}
	return x, y, false
}

// NearestWalkable nắn một điểm MPS về tâm ô đi được gần nhất. Dùng khi cần một
// đích chắc chắn hợp lệ, ví dụ điểm đứng cạnh đội trưởng.
func (p *NativePath) NearestWalkable(point Point, radius int) (Point, bool) {
	x, y, ok := p.LocalCell(point)
	if !ok {
		return point, false
	}
	if radius <= 0 {
		radius = defaultRepairRadius
	}
	x, y, ok = p.repair(x, y, radius, nil)
	if !ok {
		return point, false
	}
	return p.CellPoint(x, y), true
}

// key gói toạ độ ô cục bộ thành một số nguyên để làm khoá bảng băm.
func (p *NativePath) key(x, y int) int32 {
	return int32(x*p.Height + y)
}

// unkey tách khoá ngược lại thành toạ độ ô.
func (p *NativePath) unkey(key int32) (int, int) {
	return int(key) / p.Height, int(key) % p.Height
}

// mustCellX/mustCellY trả về toạ độ ô của một điểm MPS mà không kiểm tra biên,
// chỉ dùng để so xem điểm có bị nắn hay không.
func mustCellX(p *NativePath, point Point) int {
	return int(PointToCell(point).X - p.OriginCell().X)
}

func mustCellY(p *NativePath, point Point) int {
	return int(PointToCell(point).Y - p.OriginCell().Y)
}

// abs trả về trị tuyệt đối của một số nguyên.
func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// cellItem là một phần tử trong hàng đợi ưu tiên của A* trên lưới ô.
type cellItem struct {
	key      int32
	priority int
}

// cellQueue là hàng đợi ưu tiên nhỏ nhất theo priority.
type cellQueue []cellItem

// Len trả về số phần tử trong hàng đợi.
func (q cellQueue) Len() int { return len(q) }

// Less so sánh độ ưu tiên; giá trị nhỏ hơn được lấy ra trước.
func (q cellQueue) Less(a, b int) bool { return q[a].priority < q[b].priority }

// Swap đổi chỗ hai phần tử, phục vụ container/heap.
func (q cellQueue) Swap(a, b int) { q[a], q[b] = q[b], q[a] }

// Push thêm một phần tử vào hàng đợi.
func (q *cellQueue) Push(value any) { *q = append(*q, value.(cellItem)) }

// Pop lấy phần tử cuối mảng ra, phục vụ container/heap.
func (q *cellQueue) Pop() any {
	old := *q
	item := old[len(old)-1]
	*q = old[:len(old)-1]
	return item
}
