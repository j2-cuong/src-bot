// Command equipgen dựng bảng ĐIỀU KIỆN MẶC của mọi trang bị trong game, đọc
// thẳng từ thư mục setting của GameServer đang chạy.
//
// Vì sao bot cần bảng này: server từ chối lệnh mặc đồ TRONG IM LẶNG về mặt lý
// do — s2c_switchitem chỉ trả về bSuccess = 0, không nói vì sao. Không có bảng
// thì bot chỉ còn cách thử từng món và đoán, mà mỗi lần thử là một gói tin gửi
// lên GameServer. Có bảng thì bot biết trước món nào mặc được ở cấp hiện tại,
// và quan trọng hơn: biết món nào là TỐT NHẤT trong số mặc được.
//
// Chạy lại sau mỗi lần server đổi setting item:
//
//	go run ./tools/equipgen
//	go run ./tools/equipgen -gs "D:\...\Gameserver" -output ...
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"flag"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Nơi tìm bảng trang bị bên trong setting/item/001/equip.
//
// Chuỗi rỗng là chính thư mục gốc: trang bị xanh và hoàng kim nằm thẳng ở đó
// (greenequip.txt, goldequip.txt) chứ không có thư mục riêng như general và
// purple. Thư mục gốc còn lẫn effect.txt, goldinfo.txt — readSettingFile bỏ qua
// chúng vì thiếu cột phân loại.
var equipFolders = []string{"", "general", "purple", "gold", "green"}

// KE_ITEM_REQUIREMENT — $OLDSRC\gameworld\coregroup\include\kitemdatadef.h:118.
const (
	reqRoute   = 1
	reqLevel   = 5
	reqFaction = 6
	reqSeries  = 7
	reqSex     = 8
)

// recordSize là kích thước một bản ghi đã đóng gói. Xem gsequip.decodeTable cho
// ý nghĩa từng byte; hai nơi phải khớp nhau.
const recordSize = 19

// sexAny đánh dấu món đồ không kén giới tính.
const sexAny = 0xFF

type record struct {
	key        uint64
	level      byte
	sex        byte
	faction    byte
	series     byte
	route      byte
	category   byte
	baseSeries byte
	itemValue  uint32
}

func main() {
	gameServer := flag.String("gs", filepath.FromSlash(`D:\Soucre\dev_kiemthe\Sever\Gameserver`),
		"thư mục GameServer chứa setting")
	output := flag.String("output", filepath.FromSlash("bot-runtime/gsequip/table_generated.go"),
		"file Go sinh ra")
	flag.Parse()

	root := filepath.Join(*gameServer, "setting", "item", "001", "equip")
	records, files, err := collect(root)
	if err != nil {
		fail("đọc setting trang bị", err)
	}
	if len(records) == 0 {
		fail("đọc setting trang bị", fmt.Errorf("không tìm thấy dòng nào trong %s", root))
	}

	source, err := render(records)
	if err != nil {
		fail("dựng source", err)
	}
	if err := writeAtomic(*output, source); err != nil {
		fail("ghi file", err)
	}
	fmt.Printf("EQUIPGEN_OK items=%d files=%d bytes=%d output=%q\n",
		len(records), files, len(records)*recordSize, *output)
}

// collect đọc mọi file setting trang bị và gom thành danh sách bản ghi đã sắp
// xếp theo khoá, sẵn sàng cho tìm kiếm nhị phân lúc chạy.
func collect(root string) ([]record, int, error) {
	unique := make(map[uint64]record)
	files := 0
	for _, folder := range equipFolders {
		matches, err := filepath.Glob(filepath.Join(root, folder, "*.txt"))
		if err != nil {
			return nil, 0, err
		}
		for _, path := range matches {
			parsed, err := readSettingFile(path, unique)
			if err != nil {
				return nil, 0, fmt.Errorf("%s: %w", path, err)
			}
			if parsed {
				files++
			}
		}
	}

	records := make([]record, 0, len(unique))
	for _, value := range unique {
		records = append(records, value)
	}
	sort.Slice(records, func(a, b int) bool { return records[a].key < records[b].key })
	return records, files, nil
}

// readSettingFile đọc một bảng TSV của game. Dòng đầu là tên cột.
//
// File nào thiếu cột phân loại thì bỏ qua chứ không báo lỗi: thư mục setting có
// lẫn cả bảng phụ (goldinfo, effect) không phải danh sách trang bị.
func readSettingFile(path string, into map[uint64]record) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return false, nil
	}
	columns := make(map[string]int)
	for index, name := range strings.Split(lines[0], "\t") {
		columns[strings.TrimSpace(name)] = index
	}
	for _, name := range []string{"Genre", "DetailType", "ParticularType", "Level"} {
		if _, ok := columns[name]; !ok {
			return false, nil
		}
	}

	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cells := strings.Split(line, "\t")
		genre, ok1 := cellInt(cells, columns, "Genre")
		detail, ok2 := cellInt(cells, columns, "DetailType")
		particular, ok3 := cellInt(cells, columns, "ParticularType")
		level, ok4 := cellInt(cells, columns, "Level")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			continue
		}
		entry := record{
			key: packKey(genre, detail, particular, level),
			sex: sexAny,
		}
		if series, ok := cellInt(cells, columns, "Series"); ok {
			entry.baseSeries = clampByte(series)
		}
		itemValue, hasItemValue := cellUint32(cells, columns, "ItemValue")
		if detail == 12 && !hasItemValue {
			return false, fmt.Errorf("horse %d/%d/%d/%d has invalid ItemValue",
				genre, detail, particular, level)
		}
		if hasItemValue {
			entry.itemValue = itemValue
		}
		if detail == 1 || detail == 2 {
			if category, ok := cellInt(cells, columns, "Category"); ok {
				entry.category = clampByte(category)
			}
		}
		for slot := 1; slot <= 6; slot++ {
			kind, ok := cellInt(cells, columns, fmt.Sprintf("ReqProp%dType", slot))
			if !ok || kind == 0 {
				continue
			}
			value, ok := cellInt(cells, columns, fmt.Sprintf("ReqProp%dValue", slot))
			if !ok {
				continue
			}
			switch kind {
			case reqLevel:
				entry.level = clampByte(value)
			case reqSex:
				entry.sex = clampByte(value)
			case reqFaction:
				entry.faction = clampByte(value)
			case reqSeries:
				entry.series = clampByte(value)
			case reqRoute:
				entry.route = clampByte(value)
			}
		}
		into[entry.key] = entry
	}
	return true, nil
}

func cellInt(cells []string, columns map[string]int, name string) (int, bool) {
	index, ok := columns[name]
	if !ok || index >= len(cells) {
		return 0, false
	}
	value, err := strconv.Atoi(strings.TrimSpace(cells[index]))
	if err != nil {
		return 0, false
	}
	return value, true
}

func cellUint32(cells []string, columns map[string]int, name string) (uint32, bool) {
	index, ok := columns[name]
	if !ok || index >= len(cells) {
		return 0, false
	}
	value, err := strconv.ParseUint(strings.TrimSpace(cells[index]), 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(value), true
}

func clampByte(value int) byte {
	if value < 0 {
		return 0
	}
	if value > 254 {
		return 254
	}
	return byte(value)
}

// packKey ghép bốn trường phân loại thành một khoá so sánh được bằng phép <.
func packKey(genre, detail, particular, level int) uint64 {
	return uint64(uint8(genre))<<48 | uint64(uint16(detail))<<32 |
		uint64(uint16(particular))<<16 | uint64(uint16(level))
}

// render đóng gói bảng thành base64 rồi bọc vào một file Go.
//
// Base64 chứ không phải mảng byte viết tay: 8700 món × 15 byte thành một literal
// []byte{...} là hơn nửa megabyte source, đọc diff không nổi mà build cũng chậm.
func render(records []record) ([]byte, error) {
	blob := make([]byte, 0, len(records)*recordSize)
	buffer := make([]byte, recordSize)
	for _, entry := range records {
		binary.BigEndian.PutUint64(buffer[0:8], entry.key)
		buffer[8] = entry.level
		buffer[9] = entry.sex
		buffer[10] = entry.faction
		buffer[11] = entry.series
		buffer[12] = entry.route
		buffer[13] = entry.category
		buffer[14] = entry.baseSeries
		binary.BigEndian.PutUint32(buffer[15:19], entry.itemValue)
		blob = append(blob, buffer...)
	}
	encoded := base64.StdEncoding.EncodeToString(blob)

	var source bytes.Buffer
	fmt.Fprintln(&source, "// Code generated by tools/equipgen; DO NOT EDIT.")
	fmt.Fprintln(&source, "//")
	fmt.Fprintf(&source, "// Nguồn: setting/item/001/equip của GameServer. %d món trang bị.\n", len(records))
	fmt.Fprintln(&source)
	fmt.Fprintln(&source, "package gsequip")
	fmt.Fprintln(&source)
	fmt.Fprintf(&source, "// EncodedCount là số món trong bảng, dùng để kiểm tra lúc giải mã.\n")
	fmt.Fprintf(&source, "const EncodedCount = %d\n\n", len(records))
	fmt.Fprintln(&source, "const encodedTable = \"\" +")
	const chunk = 96
	for start := 0; start < len(encoded); start += chunk {
		end := min(start+chunk, len(encoded))
		suffix := " +"
		if end == len(encoded) {
			suffix = ""
		}
		fmt.Fprintf(&source, "\t%q%s\n", encoded[start:end], suffix)
	}
	return format.Source(source.Bytes())
}

func writeAtomic(path string, content []byte) error {
	if directory := filepath.Dir(path); directory != "" {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return err
		}
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, content, 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func fail(stage string, err error) {
	fmt.Fprintf(os.Stderr, "EQUIPGEN_FAIL stage=%s error=%q\n", stage, err)
	os.Exit(1)
}
