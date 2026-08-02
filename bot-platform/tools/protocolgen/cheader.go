package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Bộ đọc header C tối giản, chỉ đủ dùng cho các header protocol của Kiếm Thế.
// Mọi struct protocol đều nằm dưới #pragma pack(1) nên kích thước một kiểu
// bằng đúng tổng các thành viên; bitfield gói vào đơn vị lưu trữ của kiểu đã khai báo.
//
// LƯU Ý: đây là công cụ chạy LÚC BUILD. Nó chỉ đọc header từ old_src trên máy
// dev và sinh ra file .go. Không có file .h nào được đưa vào binary hay lên server.

// baseTypeSizes là bảng kích thước các kiểu cơ bản của C/Windows.
var baseTypeSizes = map[string]int{
	"BYTE": 1, "CHAR": 1, "char": 1, "UCHAR": 1, "BOOLEAN": 1, "int8": 1, "INT8": 1,
	"unsigned char": 1, "signed char": 1,
	"WORD": 2, "SHORT": 2, "short": 2, "USHORT": 2, "WCHAR": 2, "INT16": 2, "int16": 2,
	"unsigned short": 2,
	"DWORD":          4, "INT": 4, "int": 4, "UINT": 4, "LONG": 4, "ULONG": 4, "FLOAT": 4,
	"float": 4, "BOOL": 4, "INT32": 4, "int32": 4, "unsigned": 4, "time_t": 4,
	"unsigned int": 4, "unsigned long": 4, "long": 4,
	"INT64": 8, "__int64": 8, "DOUBLE": 8, "double": 8, "QWORD": 8, "int64": 8,
	"unsigned __int64": 8, "long long": 8, "unsigned long long": 8,
}

// field mô tả một thành viên trong struct C.
type field struct {
	typeName string
	arrayLen int // bằng 1 khi thành viên không phải mảng
	bitWidth int // bằng 0 khi thành viên không phải bitfield
	// inlineSize dùng cho union/struct lồng vô danh — loại không có tên để tra
	// kích thước. Union lấy thành viên rộng nhất, struct lấy tổng.
	inlineSize int
}

// structDef mô tả một struct C: tên, danh sách lớp cơ sở và các thành viên.
type structDef struct {
	name   string
	bases  []string
	fields []field
}

// header là toàn bộ tri thức gom được từ các file header: struct, alias kiểu và hằng số.
type header struct {
	structs   map[string]*structDef
	aliases   map[string]string
	constants map[string]int
}

// newHeader khởi tạo một bộ chứa header rỗng.
func newHeader() *header {
	return &header{
		structs:   make(map[string]*structDef),
		aliases:   make(map[string]string),
		constants: make(map[string]int),
	}
}

var (
	definePattern    = regexp.MustCompile(`(?m)^\s*#\s*define\s+([A-Za-z_]\w*)\s+(.+?)\s*$`)
	structPattern    = regexp.MustCompile(`(?m)^[ \t]*(?:typedef\s+)?(?:struct|class|union)\s+([A-Za-z_]\w*)\s*(?::([^{;]*))?\{`)
	fieldPattern     = regexp.MustCompile(`^([A-Za-z_][\w:]*)\s+\*?([A-Za-z_]\w*)\s*(\[[^\]]*\])?\s*(?::\s*([^;]+))?;`)
	enumEntryPattern = regexp.MustCompile(`(?m)^\s*([A-Za-z_]\w*)\s*(?:=\s*([^,\n]+?))?\s*,?\s*$`)
	typedefPattern   = regexp.MustCompile(`(?m)\btypedef\s+(?:struct\s+|class\s+)?([A-Za-z_]\w*)\s+([A-Za-z_][\w,\s]*?)\s*;`)
	aggregateHead    = regexp.MustCompile(`^(struct|union|class)\b\s*([A-Za-z_]\w*)?\s*(:[^{]*)?\{`)
)

// stripComments bỏ toàn bộ comment // và /* */ để bộ quét thành viên không phải
// xử lý chúng. Header Kiếm Thế có rất nhiều comment mã GBK, những byte đó tuyệt
// đối không được lọt vào parser.
func stripComments(source string) string {
	var out strings.Builder
	out.Grow(len(source))
	for index := 0; index < len(source); {
		switch {
		case strings.HasPrefix(source[index:], "//"):
			end := strings.IndexByte(source[index:], '\n')
			if end < 0 {
				return out.String()
			}
			index += end
		case strings.HasPrefix(source[index:], "/*"):
			end := strings.Index(source[index+2:], "*/")
			if end < 0 {
				return out.String()
			}
			index += end + 4
		default:
			out.WriteByte(source[index])
			index++
		}
	}
	return out.String()
}

// loadConstants ghi nhận giá trị #define và các thành viên enum để những biên
// mảng kiểu szName[KD_MAX_NPC_NAME_SIZE] tính ra được số cụ thể. Nếu #define
// trỏ tới một kiểu (ví dụ PROTOCOL_MSG_TYPE) thì ghi nhận như một alias kiểu.
func (h *header) loadConstants(source string) {
	source = stripComments(source)
	for _, match := range definePattern.FindAllStringSubmatch(source, -1) {
		if value, ok := h.evaluate(match[2]); ok {
			h.constants[match[1]] = value
			continue
		}
		candidate := strings.Join(strings.Fields(match[2]), " ")
		if _, known := baseTypeSizes[candidate]; known {
			h.aliases[match[1]] = candidate
		}
	}
	h.loadEnums(source)
}

// loadTypedefs ghi nhận các alias dạng "typedef KiểuCũ KiểuMới;". Dùng cho những
// header mà ta không muốn phân tích thân struct (file nặng về class C++).
func (h *header) loadTypedefs(source string) {
	source = stripComments(source)
	for _, match := range typedefPattern.FindAllStringSubmatch(source, -1) {
		target := match[1]
		for _, alias := range strings.Split(match[2], ",") {
			alias = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(alias), "*"))
			if alias == "" || alias == target || !isIdentifier(alias) || strings.ContainsAny(alias, " \t") {
				continue
			}
			if _, exists := h.aliases[alias]; !exists {
				h.aliases[alias] = target
			}
		}
	}
}

// loadEnums duyệt mọi khối enum và ghi nhận giá trị từng thành viên theo đúng
// thứ tự khai báo, vì nhiều biên mảng tham chiếu tới hằng số enum.
func (h *header) loadEnums(source string) {
	for index := 0; ; {
		start := strings.Index(source[index:], "enum")
		if start < 0 {
			return
		}
		start += index
		open := strings.IndexByte(source[start:], '{')
		closing := strings.IndexByte(source[start:], '}')
		if open < 0 || closing < 0 || closing < open {
			index = start + 4
			continue
		}
		body := source[start+open+1 : start+closing]
		next := 0
		for _, line := range strings.Split(body, "\n") {
			match := enumEntryPattern.FindStringSubmatch(strings.TrimSpace(line) + "\n")
			if match == nil {
				continue
			}
			if match[2] != "" {
				value, ok := h.evaluate(match[2])
				if !ok {
					continue
				}
				next = value
			}
			h.constants[match[1]] = next
			next++
		}
		index = start + closing + 1
	}
}

// evaluate tính giá trị của một biểu thức số học đơn giản: hằng số, định danh đã
// biết, bốn phép tính và dấu ngoặc. Đủ cho mọi biên mảng trong header protocol.
func (h *header) evaluate(expression string) (int, bool) {
	expression = strings.TrimSpace(expression)
	expression = strings.TrimSuffix(expression, ";")
	if expression == "" || strings.ContainsAny(expression, "\"'{}<>?") {
		return 0, false
	}
	tokens, ok := tokenize(expression)
	if !ok {
		return 0, false
	}
	resolved := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if isIdentifier(token) {
			value, found := h.constants[token]
			if !found {
				return 0, false
			}
			resolved = append(resolved, strconv.Itoa(value))
			continue
		}
		resolved = append(resolved, token)
	}
	parser := &exprParser{tokens: resolved}
	value, ok := parser.parseSum()
	if !ok || parser.position != len(parser.tokens) {
		return 0, false
	}
	return value, true
}

// tokenize tách một biểu thức thành danh sách token: số, định danh và toán tử.
func tokenize(expression string) ([]string, bool) {
	tokens := make([]string, 0, 8)
	for index := 0; index < len(expression); {
		char := expression[index]
		switch {
		case char == ' ' || char == '\t' || char == 'L':
			index++
		case strings.ContainsRune("+-*/()", rune(char)):
			tokens = append(tokens, string(char))
			index++
		case char >= '0' && char <= '9':
			end := index
			for end < len(expression) && (isHexDigit(expression[end]) || expression[end] == 'x' || expression[end] == 'X') {
				end++
			}
			literal := strings.TrimRight(expression[index:end], "uUlL")
			tokens = append(tokens, literal)
			index = end
		case isIdentifierByte(char):
			end := index
			for end < len(expression) && isIdentifierByte(expression[end]) {
				end++
			}
			tokens = append(tokens, expression[index:end])
			index = end
		default:
			return nil, false
		}
	}
	return tokens, len(tokens) > 0
}

// isHexDigit cho biết ký tự có phải chữ số hệ 16 hay không.
func isHexDigit(char byte) bool {
	return (char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')
}

// isIdentifierByte cho biết ký tự có hợp lệ bên trong một định danh C hay không.
func isIdentifierByte(char byte) bool {
	return char == '_' || (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9')
}

// isIdentifier cho biết một token có phải định danh (bắt đầu bằng chữ hoặc _).
func isIdentifier(token string) bool {
	return len(token) > 0 && (token[0] == '_' || (token[0] >= 'a' && token[0] <= 'z') || (token[0] >= 'A' && token[0] <= 'Z'))
}

// exprParser là bộ phân tích biểu thức số học đệ quy xuống trên danh sách token.
type exprParser struct {
	tokens   []string
	position int
}

// parseSum đọc chuỗi cộng/trừ, mức ưu tiên thấp nhất trong biểu thức.
func (p *exprParser) parseSum() (int, bool) {
	value, ok := p.parseProduct()
	if !ok {
		return 0, false
	}
	for p.position < len(p.tokens) && (p.tokens[p.position] == "+" || p.tokens[p.position] == "-") {
		operator := p.tokens[p.position]
		p.position++
		right, ok := p.parseProduct()
		if !ok {
			return 0, false
		}
		if operator == "+" {
			value += right
		} else {
			value -= right
		}
	}
	return value, true
}

// parseProduct đọc chuỗi nhân/chia, mức ưu tiên cao hơn cộng/trừ.
func (p *exprParser) parseProduct() (int, bool) {
	value, ok := p.parseAtom()
	if !ok {
		return 0, false
	}
	for p.position < len(p.tokens) && (p.tokens[p.position] == "*" || p.tokens[p.position] == "/") {
		operator := p.tokens[p.position]
		p.position++
		right, ok := p.parseAtom()
		if !ok {
			return 0, false
		}
		if operator == "*" {
			value *= right
			continue
		}
		if right == 0 {
			return 0, false
		}
		value /= right
	}
	return value, true
}

// parseAtom đọc một hạng tử: số, biểu thức trong ngoặc hoặc dấu âm.
func (p *exprParser) parseAtom() (int, bool) {
	if p.position >= len(p.tokens) {
		return 0, false
	}
	token := p.tokens[p.position]
	if token == "(" {
		p.position++
		value, ok := p.parseSum()
		if !ok || p.position >= len(p.tokens) || p.tokens[p.position] != ")" {
			return 0, false
		}
		p.position++
		return value, true
	}
	if token == "-" {
		p.position++
		value, ok := p.parseAtom()
		return -value, ok
	}
	p.position++
	value, err := strconv.ParseInt(token, 0, 64)
	if err != nil {
		return 0, false
	}
	return int(value), true
}

// loadStructs ghi nhận mọi thân struct kèm danh sách lớp cơ sở và bố cục thành
// viên, đồng thời đăng ký các alias dạng "typedef struct tagX { ... } A, B;".
func (h *header) loadStructs(source string) {
	source = stripComments(source)
	for _, location := range structPattern.FindAllStringSubmatchIndex(source, -1) {
		name := source[location[2]:location[3]]
		definition := &structDef{name: name}
		if location[4] >= 0 {
			for _, base := range strings.Split(source[location[4]:location[5]], ",") {
				base = strings.TrimSpace(base)
				for _, keyword := range []string{"public ", "private ", "protected "} {
					base = strings.TrimPrefix(base, keyword)
				}
				if base = strings.TrimSpace(base); base != "" {
					definition.bases = append(definition.bases, base)
				}
			}
		}
		body, ok := extractBody(source, location[1]-1)
		if !ok {
			continue
		}
		definition.fields = h.parseFields(body)
		h.structs[name] = definition

		tail := location[1] - 1 + len(body) + 2
		if tail >= len(source) {
			continue
		}
		end := strings.IndexByte(source[tail:], ';')
		if end <= 0 {
			continue
		}
		for _, alias := range strings.Split(source[tail:tail+end], ",") {
			alias = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(alias), "*"))
			if alias == "" || alias == name || !isIdentifier(alias) || strings.ContainsAny(alias, " \t\n") {
				continue
			}
			if _, exists := h.aliases[alias]; !exists {
				h.aliases[alias] = name
			}
		}
	}
}

// extractBody trả về phần thân cân bằng ngoặc nhọn bắt đầu từ dấu { tại vị trí open.
func extractBody(source string, open int) (string, bool) {
	depth := 0
	for index := open; index < len(source); index++ {
		switch source[index] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return source[open+1 : index], true
			}
		}
	}
	return "", false
}

// parseFields duyệt thân một struct và trả về danh sách thành viên. Aggregate
// lồng vô danh được tính thẳng vào bố cục; aggregate có tên được đăng ký thành
// kiểu dùng lại và chỉ tính qua khai báo thành viên đứng sau nó.
func (h *header) parseFields(body string) []field {
	fields := make([]field, 0, 16)
	for index := 0; index < len(body); {
		if body[index] == ' ' || body[index] == '\t' || body[index] == '\n' || body[index] == '\r' {
			index++
			continue
		}

		if match := aggregateHead.FindStringSubmatchIndex(body[index:]); match != nil && match[0] == 0 {
			nested, ok := extractBody(body, index+match[1]-1)
			if !ok {
				break
			}
			kind := body[index+match[2] : index+match[3]]
			nestedFields := h.parseFields(nested)
			after := index + match[1] - 1 + len(nested) + 2
			if after >= len(body) {
				break
			}
			end := strings.IndexByte(body[after:], ';')
			if end < 0 {
				break
			}
			if strings.TrimSpace(body[after:after+end]) == "" {
				fields = append(fields, field{arrayLen: 1, inlineSize: h.aggregateSize(kind, nestedFields)})
			}
			if match[4] >= 0 {
				nestedName := body[index+match[4] : index+match[5]]
				h.structs[nestedName] = &structDef{name: nestedName, fields: nestedFields}
			}
			index = after + end + 1
			continue
		}

		end := strings.IndexByte(body[index:], ';')
		if end < 0 {
			break
		}
		statement := strings.Join(strings.Fields(body[index:index+end+1]), " ")
		index += end + 1
		if parsed, ok := h.parseField(statement); ok {
			fields = append(fields, parsed...)
		}
	}
	return fields
}

// aggregateSize tính kích thước một aggregate lồng vô danh: union rộng bằng
// thành viên lớn nhất, struct bằng tổng các thành viên.
func (h *header) aggregateSize(kind string, fields []field) int {
	total, widest := 0, 0
	for _, member := range fields {
		size := member.inlineSize
		if size == 0 {
			resolved, err := h.sizeOfDepth(member.typeName, 1)
			if err != nil {
				continue
			}
			size = resolved * member.arrayLen
		}
		total += size
		if size > widest {
			widest = size
		}
	}
	if kind == "union" {
		return widest
	}
	return total
}

// parseField phân tích một câu lệnh khai báo thành viên thành cấu trúc field.
// Trả về false cho những câu lệnh không phải khai báo dữ liệu (hàm, typedef...).
func (h *header) parseField(statement string) ([]field, bool) {
	for _, skip := range []string{"typedef ", "static ", "enum ", "union", "struct ", "class ", "return ", "#"} {
		if strings.HasPrefix(statement, skip) {
			return nil, false
		}
	}
	if strings.ContainsAny(statement, "()=") {
		return nil, false
	}
	match := fieldPattern.FindStringSubmatch(statement)
	if match == nil {
		return nil, false
	}
	typeName := match[1]
	if !h.knownType(typeName) {
		return nil, false
	}
	item := field{typeName: typeName, arrayLen: 1}
	if match[3] != "" {
		value, ok := h.evaluate(strings.Trim(match[3], "[]"))
		if !ok {
			return nil, false
		}
		item.arrayLen = value
	}
	if match[4] != "" {
		width, ok := h.evaluate(match[4])
		if !ok {
			return nil, false
		}
		item.bitWidth = width
	}
	return []field{item}, true
}

// knownType cho biết một kiểu thành viên rốt cuộc có tính được kích thước không,
// đi theo chuỗi alias nếu cần.
func (h *header) knownType(name string) bool {
	for depth := 0; depth < 16; depth++ {
		if _, ok := baseTypeSizes[name]; ok {
			return true
		}
		if _, ok := h.structs[name]; ok {
			return true
		}
		next, ok := h.aliases[name]
		if !ok {
			return false
		}
		name = next
	}
	return false
}

// sizeOf tính sizeof(name) theo quy ước #pragma pack(1).
func (h *header) sizeOf(name string) (int, error) {
	return h.sizeOfDepth(name, 0)
}

// sizeOfDepth là phần đệ quy của sizeOf, có giới hạn độ sâu để tránh vòng lặp
// vô hạn khi header khai báo lòng vòng.
func (h *header) sizeOfDepth(name string, depth int) (int, error) {
	if depth > 24 {
		return 0, fmt.Errorf("kiểu %s lồng quá sâu", name)
	}
	if size, ok := baseTypeSizes[name]; ok {
		return size, nil
	}
	definition, ok := h.structs[name]
	if !ok {
		if target, aliased := h.aliases[name]; aliased {
			return h.sizeOfDepth(target, depth+1)
		}
		return 0, fmt.Errorf("không biết kiểu %s", name)
	}

	total := 0
	for _, base := range definition.bases {
		size, err := h.sizeOfDepth(base, depth+1)
		if err != nil {
			return 0, fmt.Errorf("lớp cơ sở của %s: %w", name, err)
		}
		total += size
	}

	// Trạng thái chuỗi bitfield: các bitfield liên tiếp cùng kiểu lưu trữ dùng
	// chung một đơn vị cho tới khi tràn.
	runType := ""
	runBitsUsed := 0
	flushRun := func() {
		if runType == "" {
			return
		}
		unit := baseTypeSizes[runType]
		total += ((runBitsUsed + unit*8 - 1) / (unit * 8)) * unit
		runType, runBitsUsed = "", 0
	}

	for _, member := range definition.fields {
		if member.bitWidth > 0 {
			storage := h.resolveScalar(member.typeName)
			unit, ok := baseTypeSizes[storage]
			if !ok {
				return 0, fmt.Errorf("%s: bitfield trên kiểu không vô hướng %s", name, member.typeName)
			}
			if storage != runType || runBitsUsed+member.bitWidth > unit*8 {
				flushRun()
				runType = storage
			}
			runBitsUsed += member.bitWidth
			continue
		}
		flushRun()
		if member.inlineSize > 0 {
			total += member.inlineSize
			continue
		}
		size, err := h.sizeOfDepth(member.typeName, depth+1)
		if err != nil {
			return 0, fmt.Errorf("%s.%s: %w", name, member.typeName, err)
		}
		total += size * member.arrayLen
	}
	flushRun()
	return total, nil
}

// resolveScalar lần theo chuỗi alias để tìm kiểu vô hướng gốc của một tên kiểu,
// phục vụ việc xác định đơn vị lưu trữ của bitfield.
func (h *header) resolveScalar(name string) string {
	for depth := 0; depth < 8; depth++ {
		if _, ok := baseTypeSizes[name]; ok {
			return name
		}
		next, ok := h.aliases[name]
		if !ok {
			return name
		}
		name = next
	}
	return name
}
