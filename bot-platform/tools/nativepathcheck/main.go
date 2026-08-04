package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	regionWidth  = 16
	regionHeight = 32
	factorBase   = 32
)

type rect struct {
	Left   int32 `json:"left"`
	Top    int32 `json:"top"`
	Right  int32 `json:"right"`
	Bottom int32 `json:"bottom"`
}

type fileReport struct {
	Resource                    string    `json:"resource"`
	Path                        string    `json:"path"`
	Size                        int       `json:"size"`
	SHA256                      string    `json:"sha256"`
	Valid                       bool      `json:"valid"`
	Errors                      []string  `json:"errors,omitempty"`
	Rect                        rect      `json:"rect"`
	Width                       int       `json:"width"`
	Height                      int       `json:"height"`
	CellCount                   int       `json:"cell_count"`
	RLERecordCount              int       `json:"rle_record_count"`
	WalkableCellCount           int       `json:"walkable_cell_count"`
	BlockedCellCount            int       `json:"blocked_cell_count"`
	FactorMin                   int       `json:"factor_min,omitempty"`
	FactorMax                   int       `json:"factor_max,omitempty"`
	FactorHistogram             [16]int64 `json:"factor_histogram_32_to_47"`
	BusCount                    int       `json:"bus_count"`
	EdgeN                       int       `json:"edge_n"`
	CellBusIDInvalidCount       int       `json:"cell_bus_id_invalid_count"`
	CellBusIDMissingCount       int       `json:"cell_bus_id_missing_count"`
	BusCoordinateOutOfMapCount  int       `json:"bus_coordinate_out_of_map_count"`
	BusCoordinateDuplicateCount int       `json:"bus_coordinate_duplicate_count"`
	BusCoordinateCellMismatch   int       `json:"bus_coordinate_cell_mismatch_count"`
	NextHopEntryCount           int64     `json:"next_hop_entry_count"`
	NextHopUnreachableCount     int64     `json:"next_hop_unreachable_count"`
	NextHopRangeInvalidCount    int64     `json:"next_hop_range_invalid_count"`
	NextHopDiagonalInvalidCount int       `json:"next_hop_diagonal_invalid_count"`
	NextHopOffDiagonalSelfCount int64     `json:"next_hop_off_diagonal_self_count"`
	NextHopRouteInvalidCount    int64     `json:"next_hop_route_invalid_count"`
	ReachabilityAsymmetryPairs  int64     `json:"reachability_asymmetry_pair_count"`
	ExactEOF                    bool      `json:"exact_eof"`
	TrailingByteCount           int       `json:"trailing_byte_count"`
}

type summary struct {
	ExpectedResources              int      `json:"expected_resources"`
	ExtractedPathFiles             int      `json:"extracted_path_files"`
	MissingPathResources           []string `json:"missing_path_resources"`
	ValidFiles                     int      `json:"valid_files"`
	InvalidFiles                   int      `json:"invalid_files"`
	TotalBytes                     int64    `json:"total_bytes"`
	TotalCells                     int64    `json:"total_cells"`
	TotalWalkableCells             int64    `json:"total_walkable_cells"`
	TotalBusPoints                 int64    `json:"total_bus_points"`
	TotalNextHopEntries            int64    `json:"total_next_hop_entries"`
	FilesWithStructuralErrors      int      `json:"files_with_structural_errors"`
	FilesWithBusErrors             int      `json:"files_with_bus_errors"`
	FilesWithNextHopErrors         int      `json:"files_with_next_hop_errors"`
	FilesWithReachabilityAsymmetry int      `json:"files_with_reachability_asymmetry"`
	InvalidResources               []string `json:"invalid_resources"`
}

type report struct {
	Schema                string       `json:"schema"`
	GeneratedAtUTC        string       `json:"generated_at_utc"`
	Root                  string       `json:"root"`
	OldSourceReferences   []string     `json:"old_source_references"`
	ValidationAssumptions []string     `json:"validation_assumptions"`
	Summary               summary      `json:"summary"`
	Files                 []fileReport `json:"files"`
}

type reader struct {
	b   []byte
	off int
}

func (r *reader) remaining() int { return len(r.b) - r.off }

func (r *reader) i16() (int16, error) {
	if r.remaining() < 2 {
		return 0, io.ErrUnexpectedEOF
	}
	v := int16(uint16(r.b[r.off]) | uint16(r.b[r.off+1])<<8)
	r.off += 2
	return v, nil
}

func (r *reader) i32() (int32, error) {
	if r.remaining() < 4 {
		return 0, io.ErrUnexpectedEOF
	}
	v := int32(uint32(r.b[r.off]) | uint32(r.b[r.off+1])<<8 | uint32(r.b[r.off+2])<<16 | uint32(r.b[r.off+3])<<24)
	r.off += 4
	return v, nil
}

func parseFile(path, root string) fileReport {
	result := fileReport{
		Resource: filepath.Base(filepath.Dir(path)),
		Path:     filepath.ToSlash(mustRel(root, path)),
		Valid:    false,
	}
	b, err := os.ReadFile(path)
	if err != nil {
		result.Errors = append(result.Errors, err.Error())
		return result
	}
	result.Size = len(b)
	sum := sha256.Sum256(b)
	result.SHA256 = hex.EncodeToString(sum[:])
	r := reader{b: b}

	left, err := r.i32()
	if err != nil {
		result.Errors = append(result.Errors, "RECT: "+err.Error())
		return result
	}
	top, _ := r.i32()
	right, _ := r.i32()
	bottom, err := r.i32()
	if err != nil {
		result.Errors = append(result.Errors, "RECT: "+err.Error())
		return result
	}
	result.Rect = rect{Left: left, Top: top, Right: right, Bottom: bottom}
	regionsWide := int64(right) - int64(left) + 1
	regionsHigh := int64(bottom) - int64(top) + 1
	if regionsWide <= 0 || regionsHigh <= 0 {
		result.Errors = append(result.Errors, "RECT has non-positive inclusive region dimensions")
		return result
	}
	width64 := regionsWide * regionWidth
	height64 := regionsHigh * regionHeight
	cellCount64 := width64 * height64
	if width64 > int64(^uint(0)>>1) || height64 > int64(^uint(0)>>1) || cellCount64 <= 0 || cellCount64 > 250_000_000 {
		result.Errors = append(result.Errors, "derived map dimensions are unsafe")
		return result
	}
	result.Width = int(width64)
	result.Height = int(height64)
	result.CellCount = int(cellCount64)
	busAtCell := make([]int16, result.CellCount)
	factorAtCell := make([]uint8, result.CellCount)
	for i := range busAtCell {
		busAtCell[i] = -1
		factorAtCell[i] = 255
	}

	cell := 0
	result.FactorMin = 255
	for cell < result.CellCount {
		value, readErr := r.i16()
		if readErr != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("map-cell RLE ended at %d/%d cells", cell, result.CellCount))
			return result
		}
		result.RLERecordCount++
		if value < 0 {
			skip := -int(value)
			if value == -32768 {
				result.Errors = append(result.Errors, "RLE contains -32768, which SaveMapPoint never emits")
			}
			if skip > result.CellCount-cell {
				result.Errors = append(result.Errors, fmt.Sprintf("RLE skip overruns cell grid at %d by %d cells", cell, skip-(result.CellCount-cell)))
				return result
			}
			cell += skip
			result.BlockedCellCount += skip
			continue
		}
		busAtCell[cell] = value >> 4
		factor := factorBase + int(value&0x0f)
		factorAtCell[cell] = uint8(factor)
		result.FactorHistogram[factor-factorBase]++
		if factor < result.FactorMin {
			result.FactorMin = factor
		}
		if factor > result.FactorMax {
			result.FactorMax = factor
		}
		result.WalkableCellCount++
		cell++
	}
	if result.WalkableCellCount == 0 {
		result.FactorMin = 0
	}

	busCountRaw, err := r.i16()
	if err != nil {
		result.Errors = append(result.Errors, "bus vector count: "+err.Error())
		return result
	}
	if busCountRaw <= 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("bus vector count is %d; old generator requires a positive count", busCountRaw))
		return result
	}
	result.BusCount = int(busCountRaw)
	if result.BusCount > 2047 {
		result.Errors = append(result.Errors, "bus vector count exceeds the 11-bit positive cell encoding capacity")
	}
	busX := make([]int16, result.BusCount)
	busY := make([]int16, result.BusCount)
	for i := range busX {
		busX[i], err = r.i16()
		if err != nil {
			result.Errors = append(result.Errors, "bus X vector: "+err.Error())
			return result
		}
	}
	for i := range busY {
		busY[i], err = r.i16()
		if err != nil {
			result.Errors = append(result.Errors, "bus Y vector: "+err.Error())
			return result
		}
	}
	edgeNRaw, err := r.i32()
	if err != nil {
		result.Errors = append(result.Errors, "edge vector count: "+err.Error())
		return result
	}
	if edgeNRaw <= 0 || int64(edgeNRaw) > 100_000 {
		result.Errors = append(result.Errors, fmt.Sprintf("edge vector count is invalid: %d", edgeNRaw))
		return result
	}
	result.EdgeN = int(edgeNRaw)
	if result.EdgeN != result.BusCount {
		result.Errors = append(result.Errors, fmt.Sprintf("edge vector count %d differs from bus count %d", result.EdgeN, result.BusCount))
	}
	matrixEntries := int64(result.EdgeN) * int64(result.EdgeN)
	result.NextHopEntryCount = matrixEntries
	matrixBytes := matrixEntries * 2
	if matrixBytes > int64(r.remaining()) {
		result.Errors = append(result.Errors, fmt.Sprintf("next-hop matrix needs %d bytes, only %d remain", matrixBytes, r.remaining()))
		return result
	}
	if matrixEntries > int64(^uint(0)>>1) {
		result.Errors = append(result.Errors, "next-hop matrix is too large for this process")
		return result
	}
	next := make([]int16, int(matrixEntries))
	for i := range next {
		next[i], _ = r.i16()
	}
	result.ExactEOF = r.off == len(r.b)
	result.TrailingByteCount = len(r.b) - r.off
	if !result.ExactEOF {
		result.Errors = append(result.Errors, fmt.Sprintf("%d trailing bytes after next-hop matrix", result.TrailingByteCount))
	}

	validateBusData(&result, busAtCell, factorAtCell, busX, busY)
	validateNextHop(&result, next)
	result.Valid = len(result.Errors) == 0
	return result
}

func validateBusData(result *fileReport, busAtCell []int16, factorAtCell []uint8, busX, busY []int16) {
	references := make([]int, result.BusCount)
	for _, bus := range busAtCell {
		if bus < 0 {
			continue
		}
		if bus < 1 || int(bus) > result.BusCount {
			result.CellBusIDInvalidCount++
			continue
		}
		references[int(bus)-1]++
	}
	for _, count := range references {
		if count == 0 {
			result.CellBusIDMissingCount++
		}
	}
	seen := make(map[uint64]struct{}, result.BusCount)
	for i := 0; i < result.BusCount; i++ {
		x, y := int(busX[i]), int(busY[i])
		if x < 0 || x >= result.Width || y < 0 || y >= result.Height {
			result.BusCoordinateOutOfMapCount++
			continue
		}
		key := uint64(uint32(x))<<32 | uint64(uint32(y))
		if _, ok := seen[key]; ok {
			result.BusCoordinateDuplicateCount++
		} else {
			seen[key] = struct{}{}
		}
		cell := x*result.Height + y
		if busAtCell[cell] != int16(i+1) || factorAtCell[cell] == 255 {
			result.BusCoordinateCellMismatch++
		}
	}
	if result.CellBusIDInvalidCount > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d walkable cells have bus IDs outside 1..%d", result.CellBusIDInvalidCount, result.BusCount))
	}
	if result.CellBusIDMissingCount > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d bus IDs are not referenced by any walkable cell", result.CellBusIDMissingCount))
	}
	if result.BusCoordinateOutOfMapCount > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d bus coordinates are outside the local cell grid", result.BusCoordinateOutOfMapCount))
	}
	if result.BusCoordinateDuplicateCount > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d bus coordinates are duplicates", result.BusCoordinateDuplicateCount))
	}
	if result.BusCoordinateCellMismatch > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d bus coordinates do not point to a walkable cell carrying their 1-based bus ID", result.BusCoordinateCellMismatch))
	}
}

func validateNextHop(result *fileReport, next []int16) {
	n := result.EdgeN
	if n <= 0 {
		return
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			v := int(next[i*n+j])
			if v == -1 {
				result.NextHopUnreachableCount++
			} else if v < 0 || v >= n {
				result.NextHopRangeInvalidCount++
			}
			if i == j && v != i {
				result.NextHopDiagonalInvalidCount++
			}
			if i != j && v == i {
				result.NextHopOffDiagonalSelfCount++
			}
		}
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			forward := next[i*n+j] >= 0
			reverse := next[j*n+i] >= 0
			if forward != reverse {
				result.ReachabilityAsymmetryPairs++
			}
		}
	}

	class := make([]uint8, n) // 0 unknown, 1 reaches target, 2 unreachable, 3 invalid.
	visitGeneration := make([]int, n)
	path := make([]int, 0, n)
	generation := 0
	for target := 0; target < n; target++ {
		for i := range class {
			class[i] = 0
		}
		class[target] = 1
		for source := 0; source < n; source++ {
			if class[source] != 0 {
				continue
			}
			generation++
			path = path[:0]
			cur := source
			terminal := uint8(3)
			for {
				if cur == target {
					terminal = 1
					break
				}
				if cur < 0 || cur >= n {
					terminal = 3
					break
				}
				if class[cur] != 0 {
					terminal = class[cur]
					break
				}
				if visitGeneration[cur] == generation {
					terminal = 3
					break
				}
				visitGeneration[cur] = generation
				path = append(path, cur)
				hop := int(next[cur*n+target])
				if hop == -1 {
					terminal = 2
					break
				}
				if hop < 0 || hop >= n || hop == cur {
					terminal = 3
					break
				}
				cur = hop
			}
			for _, node := range path {
				class[node] = terminal
			}
		}
		for source := 0; source < n; source++ {
			if source != target && next[source*n+target] >= 0 && class[source] != 1 {
				result.NextHopRouteInvalidCount++
			}
		}
	}
	if result.NextHopRangeInvalidCount > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d next-hop values are outside -1 or 0..N-1", result.NextHopRangeInvalidCount))
	}
	if result.NextHopDiagonalInvalidCount > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d next-hop diagonal entries are not their own zero-based index", result.NextHopDiagonalInvalidCount))
	}
	if result.NextHopOffDiagonalSelfCount > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d reachable off-diagonal entries point to themselves", result.NextHopOffDiagonalSelfCount))
	}
	if result.NextHopRouteInvalidCount > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d reachable next-hop chains do not converge to their destination", result.NextHopRouteInvalidCount))
	}
	if result.ReachabilityAsymmetryPairs > 0 {
		result.Errors = append(result.Errors, fmt.Sprintf("%d bus pairs disagree on forward/reverse reachability", result.ReachabilityAsymmetryPairs))
	}
}

func mustRel(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return rel
}

func manifestCoverage(path string) (int, []string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, nil, err
	}
	b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
	r := csv.NewReader(bytes.NewReader(b))
	rows, err := r.ReadAll()
	if err != nil {
		return 0, nil, err
	}
	if len(rows) == 0 {
		return 0, nil, errors.New("empty manifest")
	}
	headers := make(map[string]int)
	for i, h := range rows[0] {
		headers[h] = i
	}
	resourceCol, resourceOK := headers["resource"]
	foundCol, foundOK := headers["path_found"]
	if !resourceOK || !foundOK {
		return 0, nil, errors.New("manifest lacks resource/path_found columns")
	}
	missing := make([]string, 0)
	for _, row := range rows[1:] {
		if len(row) <= resourceCol || len(row) <= foundCol {
			continue
		}
		found, parseErr := strconv.ParseBool(row[foundCol])
		if parseErr != nil || !found {
			missing = append(missing, row[resourceCol])
		}
	}
	sort.Strings(missing)
	return len(rows) - 1, missing, nil
}

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintf(os.Stderr, "usage: go run validate-native-paths.go <path-root> <manifest.csv> <report.json>\n")
		os.Exit(2)
	}
	root, err := filepath.Abs(os.Args[1])
	if err != nil {
		panic(err)
	}
	manifest, err := filepath.Abs(os.Args[2])
	if err != nil {
		panic(err)
	}
	output, err := filepath.Abs(os.Args[3])
	if err != nil {
		panic(err)
	}
	paths := make([]string, 0)
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() && strings.EqualFold(entry.Name(), "path.txt") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		panic(err)
	}
	sort.Strings(paths)
	expected, missing, err := manifestCoverage(manifest)
	if err != nil {
		panic(err)
	}
	result := report{
		Schema:         "jx-native-path-validation-v1",
		GeneratedAtUTC: time.Now().UTC().Format(time.RFC3339),
		Root:           filepath.ToSlash(root),
		OldSourceReferences: []string{
			"old_src/gameworld/coregroup/include/pathfinder/kpathfinder.h: KBusPointList::LoadFromBuf, KEdgeList, KPathFinder",
			"old_src/gameworld/coregroup/extension/pathfinder/kpathfinder.cpp: KPathFinder::Init, LoadMapPoint, LoadFromBuf, KEdgeList::LoadFromBuf/CreateMinMap",
		},
		ValidationAssumptions: []string{
			"RECT is four little-endian signed int32 values with inclusive region bounds.",
			"Map dimensions are (right-left+1)*16 by (bottom-top+1)*32 cells.",
			"Map-cell RLE is x-major; negative int16 values skip blocked cells, non-negative values encode a 1-based bus ID in the high bits and factor 32..47 in the low nibble.",
			"Bus coordinates are local cell coordinates, stored as all int16 X values followed by all int16 Y values.",
			"The edge count must equal the bus count; its N*N int16 matrix stores -1 or a zero-based next bus index and must end exactly at EOF.",
		},
	}
	result.Summary.ExpectedResources = expected
	result.Summary.ExtractedPathFiles = len(paths)
	result.Summary.MissingPathResources = missing
	for _, path := range paths {
		file := parseFile(path, root)
		result.Files = append(result.Files, file)
		result.Summary.TotalBytes += int64(file.Size)
		result.Summary.TotalCells += int64(file.CellCount)
		result.Summary.TotalWalkableCells += int64(file.WalkableCellCount)
		result.Summary.TotalBusPoints += int64(file.BusCount)
		result.Summary.TotalNextHopEntries += file.NextHopEntryCount
		if file.Valid {
			result.Summary.ValidFiles++
		} else {
			result.Summary.InvalidFiles++
			result.Summary.InvalidResources = append(result.Summary.InvalidResources, file.Resource)
		}
		structural := !file.ExactEOF || file.EdgeN != file.BusCount || strings.Contains(strings.Join(file.Errors, "\n"), "RLE") || strings.Contains(strings.Join(file.Errors, "\n"), "RECT") || strings.Contains(strings.Join(file.Errors, "\n"), "matrix needs")
		if structural {
			result.Summary.FilesWithStructuralErrors++
		}
		if file.CellBusIDInvalidCount+file.CellBusIDMissingCount+file.BusCoordinateOutOfMapCount+file.BusCoordinateDuplicateCount+file.BusCoordinateCellMismatch > 0 {
			result.Summary.FilesWithBusErrors++
		}
		if file.NextHopRangeInvalidCount+int64(file.NextHopDiagonalInvalidCount)+file.NextHopOffDiagonalSelfCount+file.NextHopRouteInvalidCount > 0 {
			result.Summary.FilesWithNextHopErrors++
		}
		if file.ReachabilityAsymmetryPairs > 0 {
			result.Summary.FilesWithReachabilityAsymmetry++
		}
	}
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		panic(err)
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(output, encoded, 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("validated=%d valid=%d invalid=%d missing=%d report=%s\n", len(paths), result.Summary.ValidFiles, result.Summary.InvalidFiles, len(missing), output)
}
