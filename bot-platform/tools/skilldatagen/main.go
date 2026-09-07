// Command skilldatagen sinh bảng thông số chiêu thức cho bot TỪ CHÍNH DỮ LIỆU
// GAME, không qua bất kỳ bản chép tay nào.
//
// Bối cảnh: bảng cũ (gsfightplan/data_generated.go) sinh từ một bộ CSV mà người
// vận hành viết để MINH HOẠ cách cộng điểm và cách trộn delay. Bộ CSV đó bị
// .gitignore, không còn trên đĩa, nên bảng không tái sinh được — và nó đã lệch:
// 7 chiêu sai AttackRadius so với skill.txt, 5 trong số đó nằm trong vòng chiêu,
// 2 chiêu bắn ngoài tầm server cho phép nên mọi đòn ở dải đó bị RADIUSERR.
//
// Hai nguồn, đúng như engine dùng:
//
//	setting/fightskill/skill.txt        -> giá trị NỀN của mỗi chiêu
//	script/fightskill/faction/*.lua     -> GHI ĐÈ theo cấp, qua FightSkill:GetLevelData
//
// Tương ứng engine: KFightSkillLevelTemplate đọc skill.txt (kfightskilltemplate.cpp:208
// cho TimePerCast, :214 TimePerCastOnHorse, :221 AttackRadius) rồi áp magic lên trên
// (:255 ChangeSkillCastTime, :295 ChangeSkillCastOnHorse, :318 ChangeAttackRadius).
//
// Chạy:
//
//	go run ./tools/skilldatagen -gamedata ../gamedata -out bot-runtime/gsfightplan/skilltable_generated.go
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

const (
	// Trần cấp kỹ năng của engine: KD_FIGHTSKILL_MAXLEVEL (skilldef.h:16).
	maxSkillLevel = 64
	// Trần id chiêu của engine: KD_FIGHTSKILL_MAXSKILLCOUNT (skilldef.h:15).
	maxSkillCount = 2000

	magicAttackRadius = "skill_attackradius"
	magicCastTime     = "skill_mintimepercast_v"
	magicCastOnHorse  = "skill_mintimepercastonhorse_v"
	// [FIX_CAST_MANA_GATE 2026-09-07] Chi phí nội lực cũng là ĐƯỜNG CONG THEO
	// CẤP, y hệt thời gian hồi chiêu — không phải cột tĩnh của skill.txt.
	//
	// Cột CostValue của skill.txt bằng 0 ở CẢ 1.875 dòng, nên đọc mỗi cột đó
	// rồi kết luận "chiêu không tốn gì" là sai. Số thật nằm ở skill_cost_v
	// trong script môn phái: Phách Địa Thế {{1,100},{20,250}} — 250 nội lực
	// một đòn ở cấp chiêu 20. 12/13 môn phái có bảng này, 150 chiêu tất cả.
	magicCost = "skill_cost_v"
)

type levelValue struct {
	level int
	value int64
}

type skillRow struct {
	id             int32
	name           string
	className      string
	baseRadius     int64
	baseCast       int64
	baseHorse      int64
	baseCost       int64
	ignoreDistance bool
	maxLevel       int
	radius         []levelValue
	cast           []levelValue
	horse          []levelValue
	cost           []levelValue
}

func main() {
	gamedata := flag.String("gamedata", filepath.FromSlash("../gamedata"), "thu muc du lieu game da sao vao repo")
	out := flag.String("out", filepath.FromSlash("bot-runtime/gsfightplan/skilltable_generated.go"), "tep Go sinh ra")
	flag.Parse()
	if flag.NArg() != 0 {
		fail("tham so", fmt.Errorf("khong nhan tham so vi tri: %q", flag.Args()))
	}

	table, digest, err := build(*gamedata)
	if err != nil {
		fail("sinh", err)
	}
	source, err := render(table, digest)
	if err != nil {
		fail("render", err)
	}
	if err := writeAtomic(*out, source); err != nil {
		fail("ghi", err)
	}
	overrides := 0
	for _, row := range table {
		if len(row.radius)+len(row.cast)+len(row.horse) > 0 {
			overrides++
		}
	}
	fmt.Printf("SKILLDATAGEN_OK skills=%d co_ghi_de=%d sha256=%s out=%q\n",
		len(table), overrides, digest, *out)
}

func build(gamedata string) ([]skillRow, string, error) {
	skills, digest, err := readSkillTxt(filepath.Join(gamedata, "setting", "fightskill", "skill.txt"))
	if err != nil {
		return nil, "", err
	}
	env, err := newScriptEnv(gamedata)
	if err != nil {
		return nil, "", err
	}
	defer env.close()
	if err := env.bootstrap("script/fightskill/faction"); err != nil {
		return nil, "", err
	}
	classes, err := env.skillClasses()
	if err != nil {
		return nil, "", err
	}

	result := make([]skillRow, 0, len(skills))
	for _, row := range skills {
		if row.className == "" || !classes[row.className] {
			// Chiêu không có bảng magic: giá trị nền của skill.txt là toàn bộ
			// sự thật. Đây là trường hợp thường gặp nhất.
			result = append(result, row)
			continue
		}
		levels := row.maxLevel
		if levels <= 0 || levels > maxSkillLevel {
			levels = maxSkillLevel
		}
		var lastRadius, lastCast, lastHorse, lastCost int64 = row.baseRadius, row.baseCast,
			row.baseHorse, row.baseCost
		for level := 1; level <= levels; level++ {
			data, err := env.levelData(row.className, level)
			if err != nil {
				return nil, "", err
			}
			if values, ok := data[magicAttackRadius]; ok && values[0] != lastRadius {
				row.radius = append(row.radius, levelValue{level: level, value: values[0]})
				lastRadius = values[0]
			}
			if values, ok := data[magicCastTime]; ok && values[0] != lastCast {
				row.cast = append(row.cast, levelValue{level: level, value: values[0]})
				lastCast = values[0]
			}
			if values, ok := data[magicCastOnHorse]; ok && values[0] != lastHorse {
				row.horse = append(row.horse, levelValue{level: level, value: values[0]})
				lastHorse = values[0]
			}
			if values, ok := data[magicCost]; ok && values[0] != lastCost {
				row.cost = append(row.cost, levelValue{level: level, value: values[0]})
				lastCost = values[0]
			}
		}
		result = append(result, row)
	}
	sort.Slice(result, func(left, right int) bool { return result[left].id < result[right].id })
	return result, digest, nil
}

// readSkillTxt đọc bảng nền. Cột lấy theo TÊN, không theo chỉ số: skill.txt có
// hơn 60 cột và đếm bằng mắt là cách chắc chắn nhất để lệch một ô.
func readSkillTxt(path string) ([]skillRow, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) == 0 {
		return nil, "", fmt.Errorf("skill.txt rong")
	}
	header := strings.Split(lines[0], "\t")
	index := make(map[string]int, len(header))
	for position, name := range header {
		index[strings.TrimSpace(name)] = position
	}
	for _, required := range []string{"SkillId", "SkillName", "ClassName", "AttackRadius",
		"TimePerCast", "TimePerCastOnHorse", "IgnoreDistance", "MaxLevel"} {
		if _, ok := index[required]; !ok {
			return nil, "", fmt.Errorf("skill.txt thieu cot %q", required)
		}
	}
	// ĐÚNG LUẬT NẠP CỦA ENGINE, kể cả chỗ xấu xí của nó.
	//
	// KFightSkillMgr (kfightskillmanager.cpp:313) ghi thẳng vào
	// m_arrFightSkillBaseInfo[nSkillId] mà KHÔNG kiểm trùng, nên khi hai dòng
	// cùng SkillId thì DÒNG SAU THẮNG. skill.txt hiện có 13 id như vậy — nội
	// dung mới đắp lên khe cũ (id 1970: "noob_Phục hồi sinh lực" bị "Thiên Long
	// Giáng Thế" đè). Chọn dòng đầu là bot cầm một bảng khác server.
	//
	// Hai phép loại của engine cũng phải giữ y nguyên: bỏ dòng có SkillId ngoài
	// (0, 2000] và dòng có MaxLevel ngoài [0, 64].
	position := make(map[int32]int)
	rows := make([]skillRow, 0, len(lines))
	for lineNumber, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		get := func(name string) string {
			position := index[name]
			if position >= len(fields) {
				return ""
			}
			return strings.TrimSpace(fields[position])
		}
		id, err := strconv.ParseInt(get("SkillId"), 10, 32)
		if err != nil || id <= 0 || id > maxSkillCount {
			continue
		}
		maxLevel := mustInt(get("MaxLevel"))
		if maxLevel < 0 || maxLevel > maxSkillLevel {
			continue
		}
		_ = lineNumber
		row := skillRow{
			id:             int32(id),
			name:           get("SkillName"),
			className:      get("ClassName"),
			baseRadius:     mustInt(get("AttackRadius")),
			baseCast:       mustInt(get("TimePerCast")),
			baseHorse:      mustInt(get("TimePerCastOnHorse")),
			baseCost:       mustInt(get("CostValue")),
			ignoreDistance: mustInt(get("IgnoreDistance")) != 0,
			maxLevel:       int(maxLevel),
		}
		if existing, duplicated := position[int32(id)]; duplicated {
			rows[existing] = row
			continue
		}
		position[int32(id)] = len(rows)
		rows = append(rows, row)
	}
	return rows, digest, nil
}

func mustInt(value string) int64 {
	if value == "" {
		return 0
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}

// parseMagicData cắt chuỗi "v1,v2,v3" đúng như engine cắt.
//
// KFightSkillMagic::__ParseString2MagicAttrib (kfightskillmagic.cpp:139) dùng
// KSG_StringGetInt: đọc số nguyên ở đầu mỗi đoạn và DỪNG ở ký tự đầu tiên không
// phải chữ số. Nên "45.5" ra 45, không phải 46. Làm tròn khác đi là bot lệch
// server đúng một khung hình ở những chiêu có giá trị lẻ.
func parseMagicData(value lua.LValue) ([3]int64, error) {
	var result [3]int64
	text := ""
	switch typed := value.(type) {
	case lua.LString:
		text = string(typed)
	case lua.LNumber:
		text = typed.String()
	case *lua.LNilType:
		return result, nil
	default:
		return result, fmt.Errorf("szData kieu %s khong doc duoc", value.Type())
	}
	text = strings.Trim(text, "\"")
	for position, part := range strings.SplitN(text, ",", 3) {
		if position > 2 {
			break
		}
		result[position] = leadingInt(part)
	}
	return result, nil
}

func leadingInt(text string) int64 {
	text = strings.TrimSpace(text)
	end := 0
	if end < len(text) && (text[end] == '-' || text[end] == '+') {
		end++
	}
	digits := end
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == digits {
		return 0
	}
	parsed, err := strconv.ParseInt(text[:end], 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}

func render(table []skillRow, digest string) ([]byte, error) {
	var buffer bytes.Buffer
	fmt.Fprintf(&buffer, `// Code generated by tools/skilldatagen. DO NOT EDIT.
//
// Nguon: gamedata/setting/fightskill/skill.txt (sha256 %s)
//        gamedata/script/fightskill/faction/*.lua qua FightSkill:GetLevelData
//
// Sinh lai: go run ./tools/skilldatagen
package gsfightplan

// SkillTable la bang thong so chieu thuc lay THANG tu du lieu game.
var SkillTable = []SkillLevels{
`, digest)
	for _, row := range table {
		fmt.Fprintf(&buffer, "\t{ID: %d, Name: %q, ClassName: %q, MaxLevel: %d,\n",
			row.id, row.name, row.className, clampLevel(row.maxLevel))
		fmt.Fprintf(&buffer, "\t\tBaseAttackRadiusMPS: %d, BaseCastFrames: %d, BaseCastFramesOnHorse: %d, BaseCost: %d, IgnoreDistance: %t,\n",
			row.baseRadius, row.baseCast, row.baseHorse, row.baseCost, row.ignoreDistance)
		writeLevels(&buffer, "AttackRadiusByLevel", row.radius)
		writeLevels(&buffer, "CastFramesByLevel", row.cast)
		writeLevels(&buffer, "CastFramesOnHorseByLevel", row.horse)
		writeLevels(&buffer, "CostByLevel", row.cost)
		buffer.WriteString("\t},\n")
	}
	buffer.WriteString("}\n")
	return format.Source(buffer.Bytes())
}

func writeLevels(buffer *bytes.Buffer, field string, values []levelValue) {
	if len(values) == 0 {
		return
	}
	fmt.Fprintf(buffer, "\t\t%s: []SkillLevelValue{", field)
	for position, entry := range values {
		if position > 0 {
			buffer.WriteString(", ")
		}
		fmt.Fprintf(buffer, "{Level: %d, Value: %d}", entry.level, entry.value)
	}
	buffer.WriteString("},\n")
}

func clampLevel(level int) int {
	if level <= 0 || level > maxSkillLevel {
		return maxSkillLevel
	}
	return level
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
	fmt.Fprintf(os.Stderr, "SKILLDATAGEN_FAIL stage=%s err=%v\n", stage, err)
	os.Exit(1)
}
