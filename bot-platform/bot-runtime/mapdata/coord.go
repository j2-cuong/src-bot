// Package mapdata đọc dữ liệu bản đồ của server và dựng đồ thị đường đi.
//
// Package này KHÔNG biết gì về mạng hay về bot: nó chỉ parse file và tính toán
// hình học. Nhờ vậy cả công cụ chạy lúc build (tools/mapdb) lẫn runtime đều
// dùng chung được, không phải chép code.
package mapdata

// Kích thước lưới của game, lấy từ engine gốc:
//   - defLOGIC_CELL_WIDTH = defLOGIC_CELL_HEIGHT = 32 MPS cho mỗi ô
//   - REGION_GRID_WIDTH = 16 ô, REGION_GRID_HEIGHT = 32 ô cho mỗi region
//
// Suy ra: một region rộng 512 MPS và cao 1024 MPS.
const (
	CellSize     = 32
	RegionCellsX = 16
	RegionCellsY = 32
	RegionSizeX  = CellSize * RegionCellsX // 512
	RegionSizeY  = CellSize * RegionCellsY // 1024
)

// Point là một điểm trong hệ toạ độ MPS (toạ độ thế giới).
type Point struct {
	X int32
	Y int32
}

// Cell là một ô lưới, đánh số toàn cục trên cả bản đồ (không phải trong region).
type Cell struct {
	X int32
	Y int32
}

// RegionIndex là chỉ số region, tương ứng thư mục v_<Y> và file <X>_region_s.dat.
type RegionIndex struct {
	X int32
	Y int32
}

// PointToCell đổi toạ độ MPS sang ô lưới toàn cục.
func PointToCell(p Point) Cell {
	return Cell{X: floorDiv(p.X, CellSize), Y: floorDiv(p.Y, CellSize)}
}

// CellCenter trả về toạ độ MPS ở giữa một ô. Luôn nhắm vào giữa ô khi gửi lệnh
// di chuyển để tránh đứng sát mép vật cản.
func CellCenter(c Cell) Point {
	return Point{X: c.X*CellSize + CellSize/2, Y: c.Y*CellSize + CellSize/2}
}

// PointToRegion đổi toạ độ MPS sang chỉ số region chứa nó.
func PointToRegion(p Point) RegionIndex {
	return RegionIndex{X: floorDiv(p.X, RegionSizeX), Y: floorDiv(p.Y, RegionSizeY)}
}

// CellToRegion đổi một ô lưới toàn cục sang chỉ số region chứa nó.
func CellToRegion(c Cell) RegionIndex {
	return RegionIndex{X: floorDiv(c.X, RegionCellsX), Y: floorDiv(c.Y, RegionCellsY)}
}

// CellInRegion trả về toạ độ của ô bên trong region của nó, tức chỉ số dùng để
// tra mảng obstacle[16][32].
func CellInRegion(c Cell) (int, int) {
	return int(floorMod(c.X, RegionCellsX)), int(floorMod(c.Y, RegionCellsY))
}

// Distance trả về khoảng cách Euclid giữa hai điểm MPS.
func Distance(a, b Point) float64 {
	dx := float64(a.X - b.X)
	dy := float64(a.Y - b.Y)
	return sqrt(dx*dx + dy*dy)
}

// floorDiv chia lấy phần nguyên làm tròn xuống, đúng cả với số âm (toạ độ có
// thể âm ở rìa bản đồ, phép chia mặc định của Go làm tròn về 0 nên sẽ sai).
func floorDiv(value, divisor int32) int32 {
	quotient := value / divisor
	if value%divisor != 0 && (value < 0) != (divisor < 0) {
		quotient--
	}
	return quotient
}

// floorMod trả về phần dư luôn không âm, đi kèm floorDiv.
func floorMod(value, divisor int32) int32 {
	remainder := value % divisor
	if remainder != 0 && (remainder < 0) != (divisor < 0) {
		remainder += divisor
	}
	return remainder
}

// sqrt tính căn bậc hai bằng Newton, tránh kéo cả package math vào chỉ vì một hàm.
func sqrt(value float64) float64 {
	if value <= 0 {
		return 0
	}
	guess := value
	for range 24 {
		guess = 0.5 * (guess + value/guess)
	}
	return guess
}
