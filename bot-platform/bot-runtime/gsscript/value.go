// Package gsscript mã hoá và giải mã giá trị Lua theo đúng dạng nhị phân mà
// engine của game dùng cho `SaveValue2Buffer` / `LoadBuffer2Value`.
//
// Đây là ngôn ngữ chung của hai protocol quan trọng nhất trong phase 3:
// `c2s_scriptcall` (169) để gọi hàm Lua trên server, và `s2c_scriptcall` (204)
// cùng `s2c_kin` message 2 để nhận callback về.
//
// MỨC ĐỘ CHẮC CHẮN CỦA BẢNG TAG. Bản cài đặt nằm trong engine đã biên dịch;
// $OLDSRC chỉ có phần khai báo (base/include/engine/kjxscript.h:305). Hai điều
// đã CHỨNG MINH được từ mã nguồn, tại $OLDSRC\gameworld\coregroup\protocol\
// kprotocolmgr.cpp:5285 — chỗ server tự đọc lại buffer nó vừa nhận:
//
//		CHAR* pBegin = (CHAR*)&pProtocol->arBuffer[1];   // arBuffer[0] là '{'
//		for (INT i = 0; *pBegin == 's' && i < 2; ++i) {
//		    pBegin++;
//		    WORD wLength = *((WORD*)pBegin);
//		    pBegin += sizeof(WORD);
//		    ...
//		    pBegin += wLength;                            // KHÔNG có NUL
//		}
//
//	  - giá trị ngoài cùng là một table, mở bằng '{';
//	  - chuỗi là 's' + uint16 độ dài + đúng số byte đó.
//
// Các tag còn lại dựng theo tài liệu khảo sát và CHƯA kiểm chứng được từ mã
// nguồn. Rủi ro được xử lý bằng log: bot giải mã mọi gói script server gửi tới
// và ghi cả dạng đã đọc lẫn hex thô, nên lần chạy thật đầu tiên là đủ để xác
// nhận toàn bộ bảng. Xem docs/phase3/01-kiem-chung.md §5.
package gsscript

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Tag là byte mở đầu của một giá trị đã mã hoá.
const (
	tagNil    = 'N'
	tagFalse  = 'F'
	tagTrue   = 'T'
	tagUint8  = 'b'
	tagUint16 = 'w'
	tagInt32  = 'd'
	tagFloat  = 'n'
	tagString = 's'
	tagOpen   = '{'
	tagSplit  = ';'
	tagClose  = '}'
)

// Giới hạn an toàn khi giải mã. Buffer của server là KSCRIPT_REMOTECALL::
// arBuffer[10240] ($OLDSRC kprotocol.h:2367) nên 10 KiB là trần thật, không
// phải con số tự đặt.
const (
	MaxBytes    = 10240
	maxDepth    = 16
	maxElements = 256
	maxString   = 4096
)

// Kind phân loại một giá trị Lua.
type Kind uint8

const (
	KindNil Kind = iota
	KindBool
	KindInt
	KindFloat
	KindString
	KindTable
)

// Value là một giá trị Lua đã giải mã, hoặc sắp được mã hoá.
//
// Table giữ hai phần riêng giống hệt bên Lua: Array là phần chỉ số 1..n, Map là
// phần khoá tuỳ ý. Bot chỉ bao giờ GỬI table dạng mảng, nhưng phải ĐỌC được cả
// hai vì callback của server có thể mang map.
type Value struct {
	Kind  Kind
	Bool  bool
	Int   int32
	Float float64
	Str   string
	Array []Value
	Map   []Pair
}

// Pair là một cặp khoá/giá trị trong phần map của table.
type Pair struct {
	Key   Value
	Value Value
}

// Nil, Bool, Int, Str, Table dựng các giá trị thường dùng.
func Nil() Value             { return Value{Kind: KindNil} }
func Bool(value bool) Value  { return Value{Kind: KindBool, Bool: value} }
func Int(value int32) Value  { return Value{Kind: KindInt, Int: value} }
func Str(value string) Value { return Value{Kind: KindString, Str: value} }

// Uint32 keeps IDs above MaxInt32 positive when they cross the Lua boundary.
// Lua numbers represent every uint32 value exactly.
func Uint32(value uint32) Value {
	if value <= uint32(1<<31-1) {
		return Int(int32(value))
	}
	return Value{Kind: KindFloat, Float: float64(value)}
}

func Table(items ...Value) Value {
	return Value{Kind: KindTable, Array: items}
}

// ErrTruncated báo buffer hết giữa chừng một giá trị.
var ErrTruncated = errors.New("gsscript: dữ liệu bị cắt giữa chừng")

// Encode mã hoá một giá trị thành buffer đúng dạng của engine.
func Encode(value Value) ([]byte, error) {
	buffer := make([]byte, 0, 64)
	buffer, err := appendValue(buffer, value, 0)
	if err != nil {
		return nil, err
	}
	if len(buffer) > MaxBytes {
		return nil, fmt.Errorf("gsscript: giá trị dài %d byte, vượt giới hạn %d", len(buffer), MaxBytes)
	}
	return buffer, nil
}

func appendValue(buffer []byte, value Value, depth int) ([]byte, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("gsscript: table lồng quá %d tầng", maxDepth)
	}
	switch value.Kind {
	case KindNil:
		return append(buffer, tagNil), nil
	case KindBool:
		if value.Bool {
			return append(buffer, tagTrue), nil
		}
		return append(buffer, tagFalse), nil
	case KindInt:
		return appendInt(buffer, value.Int), nil
	case KindFloat:
		buffer = append(buffer, tagFloat)
		var scratch [8]byte
		binary.LittleEndian.PutUint64(scratch[:], math.Float64bits(value.Float))
		return append(buffer, scratch[:]...), nil
	case KindString:
		if len(value.Str) > maxString {
			return nil, fmt.Errorf("gsscript: chuỗi dài %d byte, vượt giới hạn %d", len(value.Str), maxString)
		}
		buffer = append(buffer, tagString)
		var scratch [2]byte
		binary.LittleEndian.PutUint16(scratch[:], uint16(len(value.Str)))
		buffer = append(buffer, scratch[:]...)
		return append(buffer, value.Str...), nil
	case KindTable:
		if len(value.Array)+len(value.Map) > maxElements {
			return nil, fmt.Errorf("gsscript: table có %d phần tử, vượt giới hạn %d",
				len(value.Array)+len(value.Map), maxElements)
		}
		buffer = append(buffer, tagOpen)
		var err error
		for _, item := range value.Array {
			if buffer, err = appendValue(buffer, item, depth+1); err != nil {
				return nil, err
			}
		}
		if len(value.Map) > 0 {
			buffer = append(buffer, tagSplit)
			for _, pair := range value.Map {
				if buffer, err = appendValue(buffer, pair.Key, depth+1); err != nil {
					return nil, err
				}
				if buffer, err = appendValue(buffer, pair.Value, depth+1); err != nil {
					return nil, err
				}
			}
		}
		return append(buffer, tagClose), nil
	}
	return nil, fmt.Errorf("gsscript: loại giá trị %d không hỗ trợ", value.Kind)
}

// appendInt chọn dạng NGẮN NHẤT cho một số nguyên, đúng như engine làm: 0..9 là
// một ký tự ASCII, 0..255 là 'b', 0..65535 là 'w', còn lại là 'd'. Số âm luôn
// dùng 'd'.
func appendInt(buffer []byte, value int32) []byte {
	switch {
	case value >= 0 && value <= 9:
		return append(buffer, byte('0'+value))
	case value >= 0 && value <= 0xFF:
		return append(buffer, tagUint8, byte(value))
	case value >= 0 && value <= 0xFFFF:
		var scratch [2]byte
		binary.LittleEndian.PutUint16(scratch[:], uint16(value))
		return append(append(buffer, tagUint16), scratch[:]...)
	default:
		var scratch [4]byte
		binary.LittleEndian.PutUint32(scratch[:], uint32(value))
		return append(append(buffer, tagInt32), scratch[:]...)
	}
}

// Decode đọc đúng MỘT giá trị từ đầu buffer và đòi hỏi không còn byte thừa.
//
// Byte thừa là dấu hiệu bảng tag đã lệch so với server, nên nuốt im lặng là
// cách chắc chắn nhất để không bao giờ phát hiện ra.
func Decode(data []byte) (Value, error) {
	if len(data) > MaxBytes {
		return Value{}, fmt.Errorf("gsscript: buffer dài %d byte, vượt giới hạn %d", len(data), MaxBytes)
	}
	value, used, err := decodeValue(data, 0)
	if err != nil {
		return Value{}, err
	}
	if used != len(data) {
		return Value{}, fmt.Errorf("gsscript: còn %d byte thừa sau giá trị", len(data)-used)
	}
	return value, nil
}

func decodeValue(data []byte, depth int) (Value, int, error) {
	if depth > maxDepth {
		return Value{}, 0, fmt.Errorf("gsscript: table lồng quá %d tầng", maxDepth)
	}
	if len(data) == 0 {
		return Value{}, 0, ErrTruncated
	}
	switch data[0] {
	case tagNil:
		return Nil(), 1, nil
	case tagFalse:
		return Bool(false), 1, nil
	case tagTrue:
		return Bool(true), 1, nil
	case tagUint8:
		if len(data) < 2 {
			return Value{}, 0, ErrTruncated
		}
		return Int(int32(data[1])), 2, nil
	case tagUint16:
		if len(data) < 3 {
			return Value{}, 0, ErrTruncated
		}
		return Int(int32(binary.LittleEndian.Uint16(data[1:3]))), 3, nil
	case tagInt32:
		if len(data) < 5 {
			return Value{}, 0, ErrTruncated
		}
		return Int(int32(binary.LittleEndian.Uint32(data[1:5]))), 5, nil
	case tagFloat:
		if len(data) < 9 {
			return Value{}, 0, ErrTruncated
		}
		bits := binary.LittleEndian.Uint64(data[1:9])
		return Value{Kind: KindFloat, Float: math.Float64frombits(bits)}, 9, nil
	case tagString:
		if len(data) < 3 {
			return Value{}, 0, ErrTruncated
		}
		length := int(binary.LittleEndian.Uint16(data[1:3]))
		if length > maxString {
			return Value{}, 0, fmt.Errorf("gsscript: chuỗi dài %d byte, vượt giới hạn %d", length, maxString)
		}
		if len(data) < 3+length {
			return Value{}, 0, ErrTruncated
		}
		return Str(string(data[3 : 3+length])), 3 + length, nil
	case tagOpen:
		return decodeTable(data, depth)
	}
	if data[0] >= '0' && data[0] <= '9' {
		return Int(int32(data[0] - '0')), 1, nil
	}
	return Value{}, 0, fmt.Errorf("gsscript: tag lạ 0x%02x (%q)", data[0], string(data[0]))
}

func decodeTable(data []byte, depth int) (Value, int, error) {
	table := Value{Kind: KindTable}
	offset := 1
	inMap := false
	for {
		if offset >= len(data) {
			return Value{}, 0, ErrTruncated
		}
		switch data[offset] {
		case tagClose:
			return table, offset + 1, nil
		case tagSplit:
			if inMap {
				return Value{}, 0, errors.New("gsscript: table có hai dấu ';'")
			}
			inMap = true
			offset++
			continue
		}
		if len(table.Array)+len(table.Map) >= maxElements {
			return Value{}, 0, fmt.Errorf("gsscript: table vượt %d phần tử", maxElements)
		}
		first, used, err := decodeValue(data[offset:], depth+1)
		if err != nil {
			return Value{}, 0, err
		}
		offset += used
		if !inMap {
			table.Array = append(table.Array, first)
			continue
		}
		second, used, err := decodeValue(data[offset:], depth+1)
		if err != nil {
			return Value{}, 0, err
		}
		offset += used
		table.Map = append(table.Map, Pair{Key: first, Value: second})
	}
}

// String in một giá trị ra dạng đọc được, dùng cho log. Chuỗi được cắt ngắn để
// một callback dài không nuốt cả dòng log.
func (v Value) String() string {
	var builder strings.Builder
	v.appendString(&builder, 0)
	return builder.String()
}

func (v Value) appendString(builder *strings.Builder, depth int) {
	if depth > maxDepth {
		builder.WriteString("...")
		return
	}
	switch v.Kind {
	case KindNil:
		builder.WriteString("nil")
	case KindBool:
		if v.Bool {
			builder.WriteString("true")
		} else {
			builder.WriteString("false")
		}
	case KindInt:
		fmt.Fprintf(builder, "%d", v.Int)
	case KindFloat:
		fmt.Fprintf(builder, "%g", v.Float)
	case KindString:
		text := v.Str
		if len(text) > 96 {
			text = text[:96] + "..."
		}
		fmt.Fprintf(builder, "%q", text)
	case KindTable:
		builder.WriteByte('{')
		for index, item := range v.Array {
			if index > 0 {
				builder.WriteByte(',')
			}
			item.appendString(builder, depth+1)
		}
		for index, pair := range v.Map {
			if index > 0 || len(v.Array) > 0 {
				builder.WriteByte(',')
			}
			pair.Key.appendString(builder, depth+1)
			builder.WriteByte('=')
			pair.Value.appendString(builder, depth+1)
		}
		builder.WriteByte('}')
	}
}

// Field trả về phần tử thứ index (đếm từ 0) của phần mảng.
func (v Value) Field(index int) (Value, bool) {
	if v.Kind != KindTable || index < 0 || index >= len(v.Array) {
		return Value{}, false
	}
	return v.Array[index], true
}

// StringField đọc phần tử thứ index dưới dạng chuỗi.
func (v Value) StringField(index int) (string, bool) {
	item, ok := v.Field(index)
	if !ok || item.Kind != KindString {
		return "", false
	}
	return item.Str, true
}

// IntField đọc phần tử thứ index dưới dạng số nguyên.
func (v Value) IntField(index int) (int32, bool) {
	item, ok := v.Field(index)
	if !ok {
		return 0, false
	}
	return valueAsInt32(item)
}

// Uint32Field reads an unsigned ID without truncating Lua numbers above MaxInt32.
func (v Value) Uint32Field(index int) (uint32, bool) {
	item, ok := v.Field(index)
	if !ok {
		return 0, false
	}
	return valueAsUint32(item)
}

func valueAsInt32(item Value) (int32, bool) {
	switch item.Kind {
	case KindInt:
		return item.Int, true
	case KindFloat:
		if math.IsNaN(item.Float) || math.IsInf(item.Float, 0) ||
			item.Float < float64(-1<<31) || item.Float > float64(1<<31-1) ||
			math.Trunc(item.Float) != item.Float {
			return 0, false
		}
		return int32(item.Float), true
	}
	return 0, false
}

func valueAsUint32(item Value) (uint32, bool) {
	switch item.Kind {
	case KindInt:
		if item.Int < 0 {
			return 0, false
		}
		return uint32(item.Int), true
	case KindFloat:
		if math.IsNaN(item.Float) || math.IsInf(item.Float, 0) ||
			item.Float < 0 || item.Float > float64(uint64(1<<32-1)) ||
			math.Trunc(item.Float) != item.Float {
			return 0, false
		}
		return uint32(item.Float), true
	}
	return 0, false
}
