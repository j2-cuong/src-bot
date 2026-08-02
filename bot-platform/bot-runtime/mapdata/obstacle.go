package mapdata

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Bố cục file <X>_region_s.dat của server:
//
//	[0..3]    UINT số section
//	[4..]     mỗi section một cặp {UINT uOffset; UINT uLength}
//	          uOffset tính TỪ SAU vùng header
//
// Section 0 là obstacle: INT32 obstacle[16][32], chỉ số [cellX][cellY].
// (KRegion::LoadServerObstacle / REGION_OBSTACLE_FILE_INDEX = 0)
const (
	regionSectionCount  = 6
	obstacleSectionIdx  = 0
	obstacleSectionSize = RegionCellsX * RegionCellsY * 4
	obstacleCellCount   = RegionCellsX * RegionCellsY
)

// Ý nghĩa 4 bit thấp của một ô: loại vật cản (Obstacle_Kind).
const (
	KindNone    = 0 // không cản
	KindNormal  = 1 // cản thường
	KindFly     = 2 // cản nhưng bay qua được
	KindJump    = 3 // cản nhưng nhảy qua được
	KindJumpFly = 4 // nhảy hoặc bay đều qua được
)

// Ý nghĩa 4 bit kế tiếp: hình dạng vùng cản trong ô (Obstacle_Type).
//
// Ô tam giác KHÔNG tương đương ô cản cả ô: nửa còn lại vẫn đi được và nhiều lối
// đi hẹp trong game dựa hẳn vào điều đó.
const (
	ShapeEmpty = 0 // ô trống
	ShapeFull  = 1 // cản cả ô
	ShapeLT    = 2 // cản nửa trên-trái
	ShapeRT    = 3 // cản nửa trên-phải
	ShapeLB    = 4 // cản nửa dưới-trái
	ShapeRB    = 5 // cản nửa dưới-phải
)

// subCellUnits là tổng số đơn vị con trên mỗi cạnh ô khi kiểm tra nửa ô
// (32 * 1024, theo đúng cách server tính trong KRegion::GetBarrierMin).
const subCellUnits = CellSize * 1024

// Region là dữ liệu vật cản của một region.
//
// Chỉ giữ byte thấp của mỗi ô: server chỉ dùng bit 0..7 (kind ở 4 bit thấp,
// shape ở 4 bit kế). Giữ nguyên INT32 chỉ tốn gấp bốn bộ nhớ mà không thêm
// thông tin nào.
type Region struct {
	Index    RegionIndex
	obstacle [obstacleCellCount]uint8
}

// ParseRegion phân tích nội dung một file region_s.dat đã nạp sẵn vào bộ nhớ.
func ParseRegion(raw []byte, index RegionIndex) (*Region, error) {
	if len(raw) < 4 {
		return nil, fmt.Errorf("region quá ngắn: %d byte", len(raw))
	}
	count := binary.LittleEndian.Uint32(raw[0:4])
	if count == 0 || count > 100 {
		return nil, fmt.Errorf("số section không hợp lệ: %d", count)
	}
	headerSize := 4 + int(count)*8
	if len(raw) < headerSize {
		return nil, fmt.Errorf("region thiếu header: %d byte", len(raw))
	}
	offset := int(binary.LittleEndian.Uint32(raw[4+obstacleSectionIdx*8:]))
	length := int(binary.LittleEndian.Uint32(raw[8+obstacleSectionIdx*8:]))
	if length != obstacleSectionSize {
		return nil, fmt.Errorf("section vật cản dài %d, cần %d", length, obstacleSectionSize)
	}
	start := headerSize + offset
	if start < 0 || start+length > len(raw) {
		return nil, fmt.Errorf("section vật cản vượt quá file")
	}

	region := &Region{Index: index}
	data := raw[start : start+length]
	for cell := range obstacleCellCount {
		value := binary.LittleEndian.Uint32(data[cell*4:])
		if value>>8 != 0 {
			return nil, fmt.Errorf("ô vật cản dùng bit ngoài byte thấp: 0x%08x", value)
		}
		region.obstacle[cell] = uint8(value)
	}
	return region, nil
}

// LoadRegionFile đọc một file region_s.dat và trả về dữ liệu vật cản của nó.
func LoadRegionFile(path string, index RegionIndex) (*Region, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseRegion(raw, index)
}

// RegionFilePath dựng đường dẫn tới file dữ liệu của một region theo đúng quy
// ước của server: <gốc>/<tên map>/v_<Y:%03d>/<X:%03d>_region_s.dat.
func RegionFilePath(root, mapResource string, index RegionIndex) string {
	return filepath.Join(root, mapResource,
		fmt.Sprintf("v_%03d", index.Y),
		fmt.Sprintf("%03d_region_s.dat", index.X))
}

// Blocked cho biết một điểm MPS có bị địa hình chặn hay không.
//
// Sao đúng theo KRegion::GetBarrierMin với nPc = 0: ô giá trị 0 là trống; ô cản
// cả ô luôn chặn; ô tam giác so vị trí trong ô với đường chéo.
//
// Thân người và NPC KHÔNG cản đường trên bản build này: nhánh kiểm tra NPC trong
// GetBarrierMin bị chặn trước bởi KG_PROCESS_ERROR(FALSE), nên chỉ cần xét địa
// hình tĩnh.
func (r *Region) Blocked(p Point) bool {
	cell := PointToCell(p)
	cellX, cellY := CellInRegion(cell)
	if cellX < 0 || cellX >= RegionCellsX || cellY < 0 || cellY >= RegionCellsY {
		return true
	}
	value := r.obstacle[cellX*RegionCellsY+cellY]
	if value == 0 {
		return false
	}
	offsetX := int32(floorMod(p.X, CellSize)) * 1024
	offsetY := int32(floorMod(p.Y, CellSize)) * 1024
	switch (value >> 4) & 0xf {
	case ShapeFull:
		return true
	case ShapeLT:
		return offsetX+offsetY <= subCellUnits
	case ShapeRT:
		return offsetX >= offsetY
	case ShapeLB:
		return offsetX <= offsetY
	case ShapeRB:
		return offsetX+offsetY >= subCellUnits
	}
	// ShapeEmpty với kind khác 0, hoặc hình dạng lạ: server rơi vào nhánh
	// KGLOG_PROCESS_ERROR và coi là cản, bot làm y hệt.
	return true
}

// HasAnyObstacle cho biết region có ít nhất một ô cản hay không.
func (r *Region) HasAnyObstacle() bool {
	for _, value := range r.obstacle {
		if value != 0 {
			return true
		}
	}
	return false
}

// Bố cục khối vật cản đóng gói cho một map:
//
//	[0..3]  "KOB1"
//	[4..7]  uint32 số region
//	rồi mỗi region: int16 regionX, int16 regionY, 512 byte vật cản
//
// Đóng gói theo map thay vì để rời 70 nghìn file nhỏ: runtime chỉ mở một file
// duy nhất nằm cạnh executable, và nén lại thì phần lớn dữ liệu là số 0.
const obstacleBlobMagic = "KOB1"

const obstacleBlobEntrySize = 2 + 2 + obstacleCellCount

// PackObstacles đóng gói dữ liệu vật cản của nhiều region thành một khối.
// Dùng lúc build, không dùng lúc chạy.
func PackObstacles(regions []*Region) []byte {
	sorted := make([]*Region, len(regions))
	copy(sorted, regions)
	sort.Slice(sorted, func(a, b int) bool {
		if sorted[a].Index.Y != sorted[b].Index.Y {
			return sorted[a].Index.Y < sorted[b].Index.Y
		}
		return sorted[a].Index.X < sorted[b].Index.X
	})

	blob := make([]byte, 8, 8+len(sorted)*obstacleBlobEntrySize)
	copy(blob, obstacleBlobMagic)
	binary.LittleEndian.PutUint32(blob[4:], uint32(len(sorted)))
	for _, region := range sorted {
		blob = binary.LittleEndian.AppendUint16(blob, uint16(int16(region.Index.X)))
		blob = binary.LittleEndian.AppendUint16(blob, uint16(int16(region.Index.Y)))
		blob = append(blob, region.obstacle[:]...)
	}
	return blob
}

// ObstacleSet là dữ liệu vật cản của cả một map, đã giải nén sẵn trong bộ nhớ.
type ObstacleSet struct {
	regions map[RegionIndex]*Region
}

// UnpackObstacles đọc lại khối do PackObstacles sinh ra.
func UnpackObstacles(blob []byte) (*ObstacleSet, error) {
	if len(blob) < 8 || string(blob[:4]) != obstacleBlobMagic {
		return nil, fmt.Errorf("khối vật cản sai định dạng")
	}
	count := int(binary.LittleEndian.Uint32(blob[4:]))
	if 8+count*obstacleBlobEntrySize != len(blob) {
		return nil, fmt.Errorf("khối vật cản dài %d byte, không khớp %d region", len(blob), count)
	}
	set := &ObstacleSet{regions: make(map[RegionIndex]*Region, count)}
	offset := 8
	for range count {
		index := RegionIndex{
			X: int32(int16(binary.LittleEndian.Uint16(blob[offset:]))),
			Y: int32(int16(binary.LittleEndian.Uint16(blob[offset+2:]))),
		}
		region := &Region{Index: index}
		copy(region.obstacle[:], blob[offset+4:offset+4+obstacleCellCount])
		set.regions[index] = region
		offset += obstacleBlobEntrySize
	}
	return set, nil
}

// Blocked cho biết một điểm MPS có bị nửa ô cản chặn hay không.
//
// Region KHÔNG có dữ liệu thì trả về false. Đây là lớp kiểm tra bổ sung nằm trên
// lưới path.txt: thiếu dữ liệu thì để lưới quyết định, chứ chặn oan sẽ khiến bot
// từ chối những đường thực ra đi được.
func (s *ObstacleSet) Blocked(p Point) bool {
	if s == nil {
		return false
	}
	region, ok := s.regions[PointToRegion(p)]
	if !ok {
		return false
	}
	return region.Blocked(p)
}

// RegionCount trả về số region có dữ liệu, dùng cho log lúc nạp.
func (s *ObstacleSet) RegionCount() int {
	if s == nil {
		return 0
	}
	return len(s.regions)
}
