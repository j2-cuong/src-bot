// Lệnh protocolgen sinh lại bảng kích thước protocol GameServer từ header game
// gốc trong old_src.
//
// Bảng cũ viết tay chỉ có 35 trong số 158 protocol mà client biết. Thiếu bất kỳ
// protocol nào là mất đồng bộ luồng packet, nên bảng này được SINH RA chứ không gõ tay.
//
// Chạy từ thư mục bot-platform:
//
//	go run ./tools/protocolgen -old-src ../old_src -out bot-runtime/gsprotocol/sizes_generated.go
//
// Đây là công cụ chạy LÚC BUILD trên máy dev: nó đọc file .h trong old_src rồi
// xuất ra file .go. Không file header nào được đóng gói vào binary hay đưa lên server.
//
// old_src là source game CŨ, chỉ là điểm khởi đầu chứ không phải chân lý: đối
// chiếu log protocol lạ với server thật trước khi tin một kích thước, và tra
// Ghidra (GS.gpr -> GS1.exe / Game.exe) khi hai bên lệch nhau.
package main

import (
	"flag"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	s2cBase = "s2c_clientbegin"
	c2sBase = "c2s_gameserverbegin"
)

// entry là một dòng trong bảng kích thước: id protocol, tên, kích thước và nguồn suy ra.
type entry struct {
	id     int
	name   string
	size   int // -1 means length-prefixed
	source string
}

// main đọc header từ old_src, tính kích thước từng protocol rồi ghi ra file Go.
func main() {
	oldSrc := flag.String("old-src", "../old_src", "path to the old_src directory")
	out := flag.String("out", "bot-runtime/gsprotocol/sizes_generated.go", "generated file path")
	flag.Parse()

	protocolDir := filepath.Join(*oldSrc, "gameworld", "include", "protocol")
	apiDir := filepath.Join(*oldSrc, "gameworld", "include", "api")
	coreDir := filepath.Join(*oldSrc, "gameworld", "coregroup", "include")

	baseDir := filepath.Join(*oldSrc, "base", "include")

	head := newHeader()
	// Constants and type aliases first: array bounds and member types resolve
	// against them while struct bodies are parsed.
	for _, file := range []string{
		filepath.Join(baseDir, "protocolbasic.h"),
		filepath.Join(apiDir, "gamedatadef.h"),
		filepath.Join(coreDir, "kzhensetting.h"),
		filepath.Join(protocolDir, "kprotocoldef.h"),
		filepath.Join(protocolDir, "kprotocol.h"),
		filepath.Join(protocolDir, "kplayerrelationprotocol.h"),
		filepath.Join(protocolDir, "kgmmsgboardprotocol.h"),
	} {
		source, err := readHeader(file)
		if err != nil {
			warn("skip constants from %s: %v", file, err)
			continue
		}
		head.loadConstants(source)
	}
	for _, file := range []string{
		filepath.Join(baseDir, "protocolbasic.h"),
		filepath.Join(baseDir, "protocol", "bishopgameserverprotocol.h"),
		filepath.Join(protocolDir, "kprotocol.h"),
		filepath.Join(protocolDir, "kplayerrelationprotocol.h"),
		filepath.Join(protocolDir, "kgmmsgboardprotocol.h"),
	} {
		source, err := readHeader(file)
		if err != nil {
			warn("skip structs from %s: %v", file, err)
			continue
		}
		head.loadStructs(source)
		head.loadTypedefs(source)
	}
	// kplayer.h is a class-heavy header; only its typedefs are of interest.
	if source, err := readHeader(filepath.Join(coreDir, "kplayer.h")); err == nil {
		head.loadTypedefs(source)
	} else {
		warn("skip typedefs from kplayer.h: %v", err)
	}

	defSource, err := readHeader(filepath.Join(protocolDir, "kprotocoldef.h"))
	if err != nil {
		fail("read kprotocoldef.h: %v", err)
	}
	s2cIDs := parseProtocolEnum(defSource, "s2c_PROTOCOL", s2cBase)
	c2sIDs := parseProtocolEnum(defSource, "c2s_PROTOCOL", c2sBase)
	if len(s2cIDs) == 0 || len(c2sIDs) == 0 {
		fail("protocol enums did not parse")
	}

	sizeSource, err := readHeader(filepath.Join(protocolDir, "kprotocolsizeinit.h"))
	if err != nil {
		fail("read kprotocolsizeinit.h: %v", err)
	}

	entries, unresolved := collect(head, sizeSource, s2cIDs)
	for _, name := range unresolved {
		warn("unresolved size for %s", name)
	}
	if len(entries) == 0 {
		fail("no protocol sizes resolved")
	}

	code := render(entries, s2cIDs, c2sIDs)
	formatted, err := format.Source([]byte(code))
	if err != nil {
		fail("format generated source: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fail("create output directory: %v", err)
	}
	if err := os.WriteFile(*out, formatted, 0o644); err != nil {
		fail("write %s: %v", *out, err)
	}

	fixed, dynamic := 0, 0
	for _, item := range entries {
		if item.size < 0 {
			dynamic++
		} else {
			fixed++
		}
	}
	fmt.Printf("PROTOCOLGEN_OK out=%q entries=%d fixed=%d dynamic=%d unresolved=%d\n",
		*out, len(entries), fixed, dynamic, len(unresolved))
}

// readHeader nạp một file header theo latin-1 để comment mã GBK không làm hỏng
// xử lý UTF-8. Dù sao comment cũng bị loại trước khi phân tích.
func readHeader(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	runes := make([]rune, len(raw))
	for index, value := range raw {
		runes[index] = rune(value)
	}
	return string(runes), nil
}

var sizeInitPattern = regexp.MustCompile(`_S2C_Size_Init\(\s*(\w+)\s*,\s*(.+?)\s*\)\s*;`)

// collect duyệt hàm gInitClientProtocolSize trong header và quy mỗi lời gọi
// _S2C_Size_Init thành một dòng bảng. Trả về danh sách entry và danh sách
// protocol không tính được kích thước.
func collect(head *header, sizeSource string, ids map[string]int) ([]entry, []string) {
	block := sizeSource
	if start := strings.Index(block, "gInitClientProtocolSize"); start >= 0 {
		block = block[start:]
	}
	if end := strings.Index(block, "gInitServerProtocolSize"); end >= 0 {
		block = block[:end]
	}
	block = stripComments(block)

	entries := make([]entry, 0, 160)
	unresolved := make([]string, 0)
	seen := make(map[int]bool)
	for _, match := range sizeInitPattern.FindAllStringSubmatch(block, -1) {
		name, expression := match[1], strings.TrimSpace(match[2])
		id, ok := ids[name]
		if !ok {
			warn("protocol %s has a size but no enum id", name)
			continue
		}
		if seen[id] {
			continue
		}
		if expression == "-1" {
			entries = append(entries, entry{id: id, name: name, size: -1, source: "length-prefixed"})
			seen[id] = true
			continue
		}
		if literal, ok := head.evaluate(expression); ok {
			entries = append(entries, entry{id: id, name: name, size: literal, source: expression})
			seen[id] = true
			continue
		}
		typeName, ok := sizeofArgument(expression)
		if !ok {
			unresolved = append(unresolved, name+" ("+expression+")")
			continue
		}
		size, err := head.sizeOf(typeName)
		if err != nil {
			unresolved = append(unresolved, fmt.Sprintf("%s (%s): %v", name, typeName, err))
			continue
		}
		entries = append(entries, entry{id: id, name: name, size: size, source: typeName})
		seen[id] = true
	}
	sort.Slice(entries, func(a, b int) bool { return entries[a].id < entries[b].id })
	return entries, unresolved
}

var sizeofPattern = regexp.MustCompile(`^sizeof\(\s*([A-Za-z_]\w*)\s*\)$`)

// sizeofArgument bóc tên kiểu ra khỏi biểu thức dạng sizeof(TÊN_KIỂU).
func sizeofArgument(expression string) (string, bool) {
	match := sizeofPattern.FindStringSubmatch(expression)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// parseProtocolEnum quy THỨ TỰ KHAI BÁO trong enum thành id protocol. Các
// comment nội dòng kiểu "// = 80" trong header đã cũ và sai, tuyệt đối không tin.
func parseProtocolEnum(source, enumName, baseName string) map[string]int {
	source = stripComments(source)
	start := strings.Index(source, "enum "+enumName)
	if start < 0 {
		return nil
	}
	open := strings.IndexByte(source[start:], '{')
	if open < 0 {
		return nil
	}
	body, ok := extractBody(source, start+open)
	if !ok {
		return nil
	}
	ids := make(map[string]int, 256)
	next := 0
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ","))
		if line == "" {
			continue
		}
		name := line
		if index := strings.IndexByte(line, '='); index >= 0 {
			name = strings.TrimSpace(line[:index])
			value := strings.TrimSpace(line[index+1:])
			if parsed, err := parseInt(value); err == nil {
				next = parsed
			} else if known, ok := ids[value]; ok {
				next = known
			} else {
				continue
			}
		}
		if !isIdentifier(name) || strings.ContainsAny(name, " \t") {
			continue
		}
		ids[name] = next
		next++
	}
	if _, ok := ids[baseName]; !ok {
		return nil
	}
	return ids
}

// parseInt đọc một số nguyên thập phân từ chuỗi.
func parseInt(value string) (int, error) {
	var parsed int
	_, err := fmt.Sscanf(value, "%d", &parsed)
	return parsed, err
}

// render dựng toàn bộ nội dung file Go sẽ được sinh ra: bảng kích thước, bảng
// tên để ghi log, và hằng số id cho cả hai chiều giao thức.
func render(entries []entry, s2cIDs, c2sIDs map[string]int) string {
	var out strings.Builder
	out.WriteString("// Code generated by tools/protocolgen. DO NOT EDIT.\n")
	out.WriteString("//\n")
	out.WriteString("// Source: old_src/gameworld/include/protocol/{kprotocoldef.h,kprotocol.h,kprotocolsizeinit.h}\n")
	out.WriteString("// Protocol ids come from enum declaration order, sizes from sizeof() under\n")
	out.WriteString("// #pragma pack(1). old_src is the OLD game source: treat every entry as a\n")
	out.WriteString("// hypothesis until the running server confirms it.\n\n")
	out.WriteString("package gsprotocol\n\n")

	out.WriteString("// generatedSizes maps a server-to-client protocol id to its packet size.\n")
	out.WriteString("// A value of DynamicSize means the packet carries a uint16 length at byte 1.\n")
	out.WriteString("var generatedSizes = map[uint8]int{\n")
	for _, item := range entries {
		if item.size < 0 {
			fmt.Fprintf(&out, "\t%d: DynamicSize, // %s (%s)\n", item.id, item.name, item.source)
			continue
		}
		fmt.Fprintf(&out, "\t%d: %d, // %s (%s)\n", item.id, item.size, item.name, item.source)
	}
	out.WriteString("}\n\n")

	out.WriteString("// generatedNames labels protocol ids in logs.\n")
	out.WriteString("var generatedNames = map[uint8]string{\n")
	for _, item := range entries {
		fmt.Fprintf(&out, "\t%d: %q,\n", item.id, item.name)
	}
	out.WriteString("}\n\n")

	writeIDBlock(&out, "S2C", s2cIDs, s2cBase)
	writeIDBlock(&out, "C2S", c2sIDs, c2sBase)
	return out.String()
}

// writeIDBlock xuất mọi id protocol thành hằng số để nơi gọi dùng tên thay vì
// số ma thuật.
func writeIDBlock(out *strings.Builder, prefix string, ids map[string]int, baseName string) {
	names := make([]string, 0, len(ids))
	for name := range ids {
		names = append(names, name)
	}
	sort.Slice(names, func(a, b int) bool {
		if ids[names[a]] != ids[names[b]] {
			return ids[names[a]] < ids[names[b]]
		}
		return names[a] < names[b]
	})
	fmt.Fprintf(out, "// %s protocol ids, derived from enum declaration order (base %s).\nconst (\n", prefix, baseName)
	emitted := make(map[string]bool)
	for _, name := range names {
		value := ids[name]
		if value < 0 || value > 255 {
			continue
		}
		identifier := goIdentifier(prefix, name)
		if emitted[identifier] {
			continue
		}
		emitted[identifier] = true
		fmt.Fprintf(out, "\t%s uint8 = %d\n", identifier, value)
	}
	out.WriteString(")\n\n")
}

// goIdentifier đổi tên protocol kiểu C (s2c_npcwalk) thành tên hằng số Go (S2CNpcwalk).
func goIdentifier(prefix, name string) string {
	trimmed := name
	for _, drop := range []string{"s2c_", "c2s_", "ac2s_", "as2c_", "_s2c_", "_c2s_"} {
		trimmed = strings.TrimPrefix(trimmed, drop)
	}
	trimmed = strings.TrimLeft(trimmed, "_")
	parts := strings.Split(trimmed, "_")
	var builder strings.Builder
	builder.WriteString(prefix)
	for _, part := range parts {
		if part == "" {
			continue
		}
		builder.WriteString(strings.ToUpper(part[:1]))
		builder.WriteString(part[1:])
	}
	return builder.String()
}

// warn in một cảnh báo ra stderr, không dừng chương trình.
func warn(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "PROTOCOLGEN_WARN "+format+"\n", args...)
}

// fail in lỗi ra stderr rồi thoát với mã lỗi 1.
func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "PROTOCOLGEN_ERROR "+format+"\n", args...)
	os.Exit(1)
}
