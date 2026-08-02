package mapdata

import (
	"encoding/binary"
	"fmt"
)

// NativePath là dữ liệu tìm đường GỐC của client (file path.txt trong
// map_publish_c.pak), đọc đúng theo KPathFinder::LoadFromBuf của engine.
//
// Đây là nguồn địa hình chuẩn, không phải đồ thị tự chế: chính client thật dùng
// nó để đi đường dài. Ba phần:
//
//  1. Lưới ô: mỗi ô đi được mang một BUS POINT (1-based) và một FACTOR phạt
//     (32..47, càng gần vật cản càng lớn). Ô không đi được bị nén RLE.
//  2. Danh sách bus point: toạ độ ô CỤC BỘ của từng trạm.
//  3. Bảng next-hop N x N: đi từ trạm i muốn tới trạm j thì trạm kế tiếp là
//     nextHop[i*N+j] (0-based), -1 nghĩa là không tới được.
//
// Bảng next-hop chính là thứ thay thế A* toàn map: định tuyến thô chạy trên vài
// trăm trạm thay vì hàng triệu ô, phần còn lại chỉ là tìm đường cục bộ giữa hai
// trạm kề nhau.
type NativePath struct {
	Resource string
	Bounds   MapBounds // phạm vi region, bao gồm cả hai đầu
	Width    int       // số ô theo trục X
	Height   int       // số ô theo trục Y

	// cells lưu nguyên giá trị đã đọc: -1 là ô cản, còn lại là
	// (busPoint << 4) | (factor - 32). Chỉ số là x*Height + y (x-major, đúng
	// theo cách engine cấp phát m_map[w][h]).
	cells []int16

	busX    []int16
	busY    []int16
	nextHop []int16
	busN    int
}

// FactorBase là chân thang phạt của engine (cFactorBase = cnFactorRadius * 2).
const FactorBase = 32

// ParseNativePath đọc nội dung một file path.txt.
//
// Thứ tự đọc phải khớp tuyệt đối với KPathFinder::LoadFromBuf:
// RECT -> LoadMapPoint -> KBusPointList::LoadFromBuf -> KEdgeList::LoadFromBuf,
// và phải kết thúc đúng cuối file. Lệch một byte là toàn bộ bảng next-hop sai.
func ParseNativePath(resource string, raw []byte) (*NativePath, error) {
	reader := &leReader{data: raw}

	left, ok := reader.int32()
	top, ok2 := reader.int32()
	right, ok3 := reader.int32()
	bottom, ok4 := reader.int32()
	if !ok || !ok2 || !ok3 || !ok4 {
		return nil, fmt.Errorf("path.txt %s: thiếu RECT", resource)
	}
	if right < left || bottom < top {
		return nil, fmt.Errorf("path.txt %s: RECT không hợp lệ %d,%d,%d,%d", resource, left, top, right, bottom)
	}

	width := int(right-left+1) * RegionCellsX
	height := int(bottom-top+1) * RegionCellsY
	total := width * height
	if total <= 0 || total > 250_000_000 {
		return nil, fmt.Errorf("path.txt %s: kích thước lưới bất thường %dx%d", resource, width, height)
	}

	path := &NativePath{
		Resource: resource,
		Bounds:   MapBounds{Left: left, Top: top, Right: right, Bottom: bottom},
		Width:    width,
		Height:   height,
		cells:    make([]int16, total),
	}

	// Giải nén RLE: số âm là bỏ qua N ô cản, số không âm là một ô đi được.
	index := 0
	for index < total {
		value, ok := reader.int16()
		if !ok {
			return nil, fmt.Errorf("path.txt %s: RLE hết sớm ở ô %d/%d", resource, index, total)
		}
		if value < 0 {
			skip := -int(value)
			if skip > total-index {
				return nil, fmt.Errorf("path.txt %s: RLE tràn lưới ở ô %d", resource, index)
			}
			for range skip {
				path.cells[index] = -1
				index++
			}
			continue
		}
		path.cells[index] = value
		index++
	}

	busCount, ok := reader.int16()
	if !ok || busCount <= 0 {
		return nil, fmt.Errorf("path.txt %s: số bus point không hợp lệ", resource)
	}
	path.busN = int(busCount)
	path.busX = make([]int16, path.busN)
	path.busY = make([]int16, path.busN)
	for i := range path.busX {
		if path.busX[i], ok = reader.int16(); !ok {
			return nil, fmt.Errorf("path.txt %s: thiếu bus X", resource)
		}
	}
	for i := range path.busY {
		if path.busY[i], ok = reader.int16(); !ok {
			return nil, fmt.Errorf("path.txt %s: thiếu bus Y", resource)
		}
	}

	edgeN, ok := reader.int32()
	if !ok || int(edgeN) != path.busN {
		return nil, fmt.Errorf("path.txt %s: số cạnh %d khác số bus %d", resource, edgeN, path.busN)
	}
	matrix := path.busN * path.busN
	path.nextHop = make([]int16, matrix)
	for i := range path.nextHop {
		if path.nextHop[i], ok = reader.int16(); !ok {
			return nil, fmt.Errorf("path.txt %s: thiếu bảng next-hop ở %d/%d", resource, i, matrix)
		}
	}
	if reader.offset != len(raw) {
		return nil, fmt.Errorf("path.txt %s: thừa %d byte sau bảng next-hop", resource, len(raw)-reader.offset)
	}
	return path, nil
}

// BusCount trả về số trạm trung chuyển của map.
func (p *NativePath) BusCount() int { return p.busN }

// CellCount trả về tổng số ô của lưới.
func (p *NativePath) CellCount() int { return p.Width * p.Height }

// InGrid cho biết một ô cục bộ có nằm trong lưới hay không.
func (p *NativePath) InGrid(x, y int) bool {
	return x >= 0 && y >= 0 && x < p.Width && y < p.Height
}

// Walkable cho biết một ô cục bộ có đi được hay không.
func (p *NativePath) Walkable(x, y int) bool {
	if !p.InGrid(x, y) {
		return false
	}
	return p.cells[x*p.Height+y] >= 0
}

// Bus trả về số hiệu trạm (1-based) của một ô, 0 nếu ô không đi được.
func (p *NativePath) Bus(x, y int) int {
	if !p.InGrid(x, y) {
		return 0
	}
	value := p.cells[x*p.Height+y]
	if value < 0 {
		return 0
	}
	return int(value >> 4)
}

// Factor trả về giá trị phạt của một ô (32..47). Ô càng sát vật cản thì giá trị
// càng lớn, nên dùng nó làm chi phí sẽ tự đẩy đường đi ra giữa lối, đúng như
// KPathFinder::ExpandTargetPoint của engine.
func (p *NativePath) Factor(x, y int) int {
	if !p.InGrid(x, y) {
		return FactorBase
	}
	value := p.cells[x*p.Height+y]
	if value < 0 {
		return FactorBase
	}
	return FactorBase + int(value&0x0f)
}

// BusCell trả về toạ độ ô cục bộ của một trạm theo chỉ số 0-based.
func (p *NativePath) BusCell(index int) (int, int, bool) {
	if index < 0 || index >= p.busN {
		return 0, 0, false
	}
	return int(p.busX[index]), int(p.busY[index]), true
}

// NextBus tra bảng next-hop: đứng ở trạm from muốn tới trạm to thì phải qua
// trạm nào tiếp theo. Cả hai tham số và kết quả đều 0-based; -1 là không tới được.
func (p *NativePath) NextBus(from, to int) int {
	if from < 0 || to < 0 || from >= p.busN || to >= p.busN {
		return -1
	}
	return int(p.nextHop[from*p.busN+to])
}

// OriginCell trả về toạ độ ô TOÀN CỤC của ô cục bộ (0,0).
//
// Engine tính đúng như vậy trong KPathFinder::GetMapLeftTop: gốc lưới nằm ở
// region trái-trên nhân với kích thước region tính theo ô.
func (p *NativePath) OriginCell() Cell {
	return Cell{X: p.Bounds.Left * RegionCellsX, Y: p.Bounds.Top * RegionCellsY}
}

// LocalCell đổi một điểm MPS sang ô cục bộ của lưới. Kết quả thứ ba là false
// khi điểm nằm ngoài phạm vi map.
func (p *NativePath) LocalCell(point Point) (int, int, bool) {
	origin := p.OriginCell()
	cell := PointToCell(point)
	x := int(cell.X - origin.X)
	y := int(cell.Y - origin.Y)
	if !p.InGrid(x, y) {
		return 0, 0, false
	}
	return x, y, true
}

// CellPoint đổi một ô cục bộ về điểm MPS ở TÂM ô.
//
// Luôn nhắm vào tâm ô khi gửi lệnh đi: đứng ở mép ô là chỗ dễ dính nửa ô cản
// hình tam giác nhất.
func (p *NativePath) CellPoint(x, y int) Point {
	origin := p.OriginCell()
	return CellCenter(Cell{X: origin.X + int32(x), Y: origin.Y + int32(y)})
}

// leReader đọc số nguyên little-endian và báo hết dữ liệu thay vì panic.
type leReader struct {
	data   []byte
	offset int
}

// int16 đọc một số nguyên có dấu 2 byte.
func (r *leReader) int16() (int16, bool) {
	if r.offset+2 > len(r.data) {
		return 0, false
	}
	value := int16(binary.LittleEndian.Uint16(r.data[r.offset:]))
	r.offset += 2
	return value, true
}

// int32 đọc một số nguyên có dấu 4 byte.
func (r *leReader) int32() (int32, bool) {
	if r.offset+4 > len(r.data) {
		return 0, false
	}
	value := int32(binary.LittleEndian.Uint32(r.data[r.offset:]))
	r.offset += 4
	return value, true
}
