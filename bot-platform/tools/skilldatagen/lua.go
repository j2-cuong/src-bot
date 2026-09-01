package main

// Bộ nạp môi trường Lua của game.
//
// Vì sao chạy Lua thật thay vì viết lại phép nội suy: engine KHÔNG tự nội suy.
// KFightSkillMagic::__LoadMagicData (kfightskillmagic.cpp:92) gọi thẳng hàm Lua
// FightSkill:GetLevelData(className, level), và hàm đó nội suy bằng
// Lib.Calc:Link (script/lib/calc.lua). Link có bốn hành vi mà một bản viết lại
// rất dễ sai: NGOẠI SUY ở cả hai đầu thay vì kẹp, math.floor kết quả, và ba
// dạng đoạn Line / Conic / Extrac.
//
// Chạy đúng mã đó là cách duy nhất bảo đảm bot dùng cùng con số với server.
//
// An toàn về thời điểm: KFightSkillMgr::GetSkillMagic (kfightskillmanager.cpp:45)
// là bộ đệm lười khoá theo [skillId][skillLevel] — Lua chạy nhiều nhất MỘT lần
// cho mỗi cặp (chiêu, cấp) trong cả vòng đời tiến trình, và kết quả không phụ
// thuộc người chơi, trang bị hay thời điểm. Vì thế tính sẵn ngoại tuyến là
// tương đương chính xác, không phải xấp xỉ.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// scriptEnv giữ máy Lua và sổ tệp đã nạp.
type scriptEnv struct {
	state  *lua.LState
	root   string
	loaded map[string]bool
	order  []string
}

func newScriptEnv(root string) (*scriptEnv, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	env := &scriptEnv{
		state:  lua.NewState(),
		root:   absRoot,
		loaded: make(map[string]bool),
	}
	env.installRequire()
	env.installStubs()
	return env, nil
}

func (env *scriptEnv) close() { env.state.Close() }

// installRequire cài hàm Require của game: đường dẫn kiểu "\script\lib\lib.lua",
// nạp đúng một lần.
//
// Tệp không có trong gamedata/ thì BÁO LỖI, không bỏ qua im lặng. Một tệp thiếu
// nghĩa là bảng số sinh ra sẽ thiếu một phần ghi đè, và đó là đúng loại sai lệch
// âm thầm mà cả việc này sinh ra để diệt.
func (env *scriptEnv) installRequire() {
	env.state.SetGlobal("Require", env.state.NewFunction(func(state *lua.LState) int {
		raw := state.CheckString(1)
		rel := strings.TrimLeft(strings.ReplaceAll(raw, "\\", "/"), "/")
		if err := env.loadFile(rel); err != nil {
			state.RaiseError("Require(%q): %v", raw, err)
		}
		return 0
	}))
}

func (env *scriptEnv) loadFile(rel string) error {
	key := strings.ToLower(filepath.ToSlash(rel))
	if env.loaded[key] {
		return nil
	}
	full := filepath.Join(env.root, filepath.FromSlash(rel))
	source, err := os.ReadFile(full)
	if err != nil {
		return fmt.Errorf("doc %s: %w", rel, err)
	}
	// Đánh dấu ĐÃ nạp trước khi chạy: các tệp trong bộ này tham chiếu vòng
	// (faction -> fightskill -> define), và game cũng nạp một lần theo cách này.
	env.loaded[key] = true
	env.order = append(env.order, key)
	fn, err := env.state.LoadString(string(source))
	if err != nil {
		return fmt.Errorf("bien dich %s: %w", rel, err)
	}
	env.state.Push(fn)
	if err := env.state.PCall(0, 0, nil); err != nil {
		return fmt.Errorf("chay %s: %w", rel, err)
	}
	return nil
}

// installStubs dựng những global mà script CHẠM TỚI LÚC NẠP.
//
// Chỉ dựng đúng những thứ cần cho việc đọc bảng số. Các hàm mô tả giao diện
// (GetAutoDesc…) có gọi KFightSkill.GetSkillInfo, nhưng chúng chỉ được ĐỊNH
// NGHĨA lúc nạp chứ không chạy, nên một bảng rỗng là đủ.
func (env *scriptEnv) installStubs() {
	state := env.state

	// Bảng DỮ LIỆU: chỉ dựng bảng rỗng. Script tự đắp nội dung vào, và nếu nó
	// đọc một khoá chưa có thì phải NỔ — đó là dấu hiệu thiếu tệp nguồn.
	for _, name := range []string{"Lib", "FightSkill"} {
		if state.GetGlobal(name) == lua.LNil {
			state.SetGlobal(name, state.NewTable())
		}
	}

	// Bề mặt ĐĂNG KÝ LÚC CHẠY: cọc dễ dãi, mọi phương thức là no-op.
	//
	// fightskill.lua kết thúc bằng PlayerEvent:RegisterGlobal("OnLogin", ...) và
	// vài script môn phái đụng Timer / KFightSkill trong thân hàm mô tả. Những
	// thứ đó thuộc vòng đời game, không đóng góp một con số nào vào bảng chiêu
	// thức — nhưng thiếu chúng thì tệp không nạp nổi.
	//
	// Tách hai nhóm là có chủ ý: cọc dễ dãi cho TẤT CẢ sẽ nuốt luôn lỗi thiếu
	// dữ liệu thật và trả về một bảng đúng cú pháp nhưng sai số.
	for _, name := range []string{
		"PlayerEvent", "Timer", "KFightSkill", "Player", "Npc", "Ui", "KUiManager",
		"Env", "GameSetting", "Dbg", "KItem", "Item", "KGCPlayer", "KGCTask",
		"Sync", "Setting", "GeneralProcess", "KPlayer", "Task", "TaskManager",
	} {
		if state.GetGlobal(name) == lua.LNil {
			state.SetGlobal(name, newPermissiveStub(state))
		}
	}

	// Vài script gọi hàm ghi log lúc nạp; nuốt chúng đi thay vì để nổ.
	noop := state.NewFunction(func(*lua.LState) int { return 0 })
	for _, name := range []string{"DbgOut", "print_r", "Log", "WriteLog", "Include"} {
		if state.GetGlobal(name) == lua.LNil {
			state.SetGlobal(name, noop)
		}
	}
}

// newPermissiveStub trả về một bảng mà mọi khoá chưa đặt đều là hàm no-op, và
// mọi phép gán đều nuốt. Đủ để `X:Method(...)` và `X.field.sub` chạy qua.
func newPermissiveStub(state *lua.LState) *lua.LTable {
	table := state.NewTable()
	meta := state.NewTable()
	state.SetField(meta, "__index", state.NewFunction(func(inner *lua.LState) int {
		inner.Push(inner.NewFunction(func(deepest *lua.LState) int { return 0 }))
		return 1
	}))
	state.SetField(meta, "__newindex", state.NewFunction(func(*lua.LState) int { return 0 }))
	state.SetField(meta, "__call", state.NewFunction(func(*lua.LState) int { return 0 }))
	state.SetMetatable(table, meta)
	return table
}

// bootstrap nạp khung tính toán rồi toàn bộ script môn phái.
func (env *scriptEnv) bootstrap(factionDir string) error {
	for _, file := range []string{
		"script/lib/lib.lua",
		"script/lib/calc.lua",
		"script/fightskill/define.lua",
		"script/fightskill/fightskill.lua",
	} {
		if err := env.loadFile(file); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(filepath.Join(env.root, filepath.FromSlash(factionDir)))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".lua") {
			continue
		}
		if err := env.loadFile(factionDir + "/" + entry.Name()); err != nil {
			return err
		}
	}
	return nil
}

// skillClasses liệt kê mọi ClassName đã đăng ký kèm cờ có bảng magic hay không.
func (env *scriptEnv) skillClasses() (map[string]bool, error) {
	fightSkill, ok := env.state.GetGlobal("FightSkill").(*lua.LTable)
	if !ok {
		return nil, fmt.Errorf("FightSkill khong phai bang")
	}
	classes, ok := fightSkill.RawGetString("tbClass").(*lua.LTable)
	if !ok {
		return nil, fmt.Errorf("FightSkill.tbClass khong phai bang")
	}
	result := make(map[string]bool)
	classes.ForEach(func(key, value lua.LValue) {
		name, isString := key.(lua.LString)
		if !isString || string(name) == "" {
			return
		}
		table, isTable := value.(*lua.LTable)
		if !isTable {
			return
		}
		magics, hasMagics := table.RawGetString("tbMagics").(*lua.LTable)
		result[string(name)] = hasMagics && magics.Len() >= 0 && rawTableNotEmpty(magics)
	})
	return result, nil
}

func rawTableNotEmpty(table *lua.LTable) bool {
	empty := true
	table.ForEach(func(lua.LValue, lua.LValue) { empty = false })
	return !empty
}

// levelData gọi FightSkill:GetLevelData(className, level) và trả về
// magicName -> ba giá trị đã giải, đúng như engine nhận được.
func (env *scriptEnv) levelData(className string, level int) (map[string][3]int64, error) {
	state := env.state
	fightSkill, ok := state.GetGlobal("FightSkill").(*lua.LTable)
	if !ok {
		return nil, fmt.Errorf("FightSkill khong phai bang")
	}
	method, ok := fightSkill.RawGetString("GetLevelData").(*lua.LFunction)
	if !ok {
		return nil, fmt.Errorf("FightSkill:GetLevelData khong ton tai")
	}
	if err := state.CallByParam(lua.P{Fn: method, NRet: 1, Protect: true},
		fightSkill, lua.LString(className), lua.LNumber(level)); err != nil {
		return nil, fmt.Errorf("GetLevelData(%s, %d): %w", className, level, err)
	}
	returned := state.Get(-1)
	state.Pop(1)
	list, ok := returned.(*lua.LTable)
	if !ok {
		return nil, fmt.Errorf("GetLevelData(%s, %d) khong tra ve bang", className, level)
	}
	result := make(map[string][3]int64)
	var walkErr error
	list.ForEach(func(_, entry lua.LValue) {
		if walkErr != nil {
			return
		}
		row, isTable := entry.(*lua.LTable)
		if !isTable {
			return
		}
		name, isString := row.RawGetString("szName").(lua.LString)
		if !isString {
			return
		}
		// szData là chuỗi "v1,v2,v3" — engine cắt nó bằng KSG_StringGetInt
		// (kfightskillmagic.cpp:139). Giữ nguyên dạng số thực ở đây và cắt về
		// số nguyên đúng chỗ engine cắt, để không làm tròn hai lần.
		values, err := parseMagicData(row.RawGetString("szData"))
		if err != nil {
			walkErr = fmt.Errorf("%s.%s: %w", className, string(name), err)
			return
		}
		result[string(name)] = values
	})
	return result, walkErr
}
