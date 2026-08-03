# Gia nhập môn phái và chọn hệ phái

Hai việc tách rời nhau, phải làm đủ cả hai:

| Việc | Đặt trường nào | Cơ chế |
|---|---|---|
| Nhập môn | `nFaction` (1–12) | Hội thoại → Lua `me.JoinFaction(nFaction)` |
| Chọn hệ phái | `nRouteId` (1 hoặc 2) | **Không có hội thoại nào cả** — tiêu điểm kỹ năng đầu tiên |

Hằng số: `KD_MAX_FACTION = 12`, `KD_FACTION_NONE = 0`, `KD_FACTION_ROUTE_NONE = 0` (`$OLDSRC\gameworld\include\api\gamedatadef.h:55-59`).

Bảng 12 phái × 2 hệ, kèm skill đầu tiên và cấp yêu cầu: [data/mon-phai-he-phai.csv](data/mon-phai-he-phai.csv) — sinh từ `$GS\setting\faction\faction.xml` + `$GS\setting\fightskill\skill.txt`.

---

## 1. Ba cửa vào cùng một hàm

Cả ba đều kết thúc ở `Npc.tbMenPaiNpc:DialogMaster(nFaction)` trong `$GS\script\npc\faction\menpainpc.lua:80`:

| Cửa | Nguồn | Bot dùng? |
|---|---|---|
| **Túi Tân Thủ** → "Gia nhập môn phái (12 phái)" | `$GS\script\event\minievent\newplayergift.lua:32` | ✅ **Đây** |
| NPC Chưởng môn (`menpaizhangmenren`) | `$GS\script\npc\faction\menpaizhangmenren.lua:11` | Dự phòng |
| NPC Đệ tử tiếp dẫn (`menpaijieyinren`) | `$GS\script\npc\faction\menpaijieyinren.lua:10` | Không — chỉ truyền tống, không cho nhập môn |

---

## 2. Đường nhanh qua Túi Tân Thủ (không cần NPC)

`$GS\script\event\minievent\newplayergift.lua:31-33`:

```lua
if me.nFaction == 0 then
table.insert(tbOpt, {"<color=cyan>Gia nhập môn phái (12 phái)<color>", "Npc.tbMenPaiNpc:FactionDialog", Npc.tbMenPaiNpc.DialogMaster});
end
```

Dạng callback chuỗi được `Lib:CallBack` hỗ trợ (`$GS\script\lib\lib.lua:489-499`): `KLib.GetValByStr("Npc.tbMenPaiNpc:FactionDialog")` trả về `(hàm, self)` nhờ dấu `:`, rồi gọi `hàm(self, Npc.tbMenPaiNpc.DialogMaster)`. Tức là `FactionDialog(fnCall = DialogMaster)` — **đúng hàm mà NPC Chưởng môn dùng**.

`FactionDialog` (`menpainpc.lua:71-78`):

```lua
for nFactionId, tbFaction in ipairs(Player.tbFactions) do
    tbOpt[#tbOpt + 1] = {tbFaction.szName, fnCall, self, nFactionId};
end
tbOpt[#tbOpt + 1] = "Kết thúc đối thoại";
Dialog:Say("Chọn môn phái muốn đối thoại?", tbOpt)
```

`Player.tbFactions` nạp từ `faction.xml` với chỉ số = `id` (`$GS\script\player\player_global.lua:23-70`). `ipairs` bắt đầu từ 1, dừng ở chỗ nil ⇒ **đúng 12 phái theo thứ tự id 1→12**, rồi dòng 13 đóng.

`him` lúc này là `nil` (đang dùng item, không đứng trước NPC). `Dialog:Say` ghi `tbGRoleArgs.npcId = 0`, khi chọn thì `him = KNpc.GetById(0)` = nil. **Không sao** — `DialogMaster` và `Join2` chỉ đọc `me`, không đụng `him`. (Ngược lại `DialogJieYinRen` có dùng `him.szName`, nên đường tiếp dẫn **không** gọi qua item được.)

### Menu gốc của Túi Tân Thủ — chỉ số **thay đổi theo trạng thái**

`newplayergift.lua:29-92` dựng danh sách theo điều kiện:

| # | Dòng | Điều kiện xuất hiện | Nguồn |
|---:|---|---|---|
| 1 | `Gia nhập môn phái (12 phái)` | `me.nFaction == 0` | :31 |
| 2 | `Hỗ Trợ Tân Thủ` | luôn có | :50 |
| 3 | `Tinh Hoạt Lực 50 Uy Danh` | luôn có | :58 |
| 4 | `Mua Lại Phần Thưởng Hoạt Động` | luôn có | :59 |
| 5 | `Nhận thưởng điểm danh hàng ngày` | luôn có | :60 |
| 6 | `Bỏ vật phẩm không sử dụng` | luôn có | :61 |
| 7 | `Nhận Máu` | luôn có | :63 |
| 8 | `Nhận Thẻ ADM+GM` | luôn có | :64 |
| 9 | `Nhập Mã Code Vip` | `GetTask(3020,1) < 1` | :70 |
| 10 | `Mã code Truyền Tin` | `GetTask(3138,1) < 1` | :74 |
| — | `Danh Mục Dành Cho GM` | tên ∈ {MỳHảoHảo, LHLong, Administrator} | :78 |
| — | `Danh Mục Dành Cho MOD` | tên ∈ {GameMaster, Administrator, BanhBao} | :82 |
| cuối | `Hiện tại ta chưa muốn` | luôn có | :91 |

> **Nhập môn xong thì dòng 1 biến mất và mọi dòng sau dịch lên một bậc.** Tuyệt đối không hard-code chỉ số. Đọc `s2c_playeruiscript`, bóc tag `<color=…>`, khớp **tiền tố** chuỗi (nhớ lựa chọn bị cắt còn 100 byte — [02 §2](02-payload-protocol.md#định-dạng-nội-dung--dấu-)).

---

## 3. `DialogMaster` → `Join2`

### `DialogMaster(nFaction)` — `menpainpc.lua:80`

Ba nhánh:

| Trạng thái | Kết quả | Số lựa chọn |
|---|---|---|
| `me.nFaction == 0` | Hộp thoại nhập môn | **2** |
| `me.nFaction == nFaction` | Menu Chưởng môn của phái mình (tu luyện châu, mật tịch, ngũ hành ấn, tẩy tuỷ…) | thay đổi |
| `me.nFaction ~= 0` và `~= nFaction` | `"Chưởng môn: Ngươi đã là đệ tử …, không thể gia nhập bổn phái."` | **1** (`Kết thúc đối thoại` do `dialog.lua:106` tự thêm) |

Nhánh nhập môn (`menpainpc.lua:127-132`):

```
"Chưởng môn: Ngươi có cốt cách dị thường, tư chất hơn người, mai đây ắt sẽ làm nên nghiệp lớn.
 Nếu muốn quay về Tân Thủ Thôn, hãy đến gặp người Truyền Tống Môn Phái."
  [1] Sư phụ, xin nhận của đệ tử một lạy.   -> Join2(nFaction)
  [2] Để ta suy nghĩ đã
```

⇒ gửi `c2s_playerselui` với `nSelectIndex = 0`.

### `Join2(nFaction)` — `menpainpc.lua:315`, bốn hàng rào

| # | Kiểm | Thông báo khi trượt | Dòng |
|---:|---|---|---:|
| 1 | `me.GetCamp() ~= 5` | "hãy liên hệ với GM để được trợ giúp." | 316 |
| 2 | `nSexLimit < 0` **hoặc** `nSexLimit == me.nSex` | "Bổn phái không nhận đệ tử …" | 322 |
| 3 | `me.nLevel >= 10` | "Cấp độ của ngươi không đủ, đạt đến cấp 10 hãy quay lại!" | 327 |
| 4 | `me.nFaction == 0` | "Ngươi đã là đệ tử …, không thể gia nhập bổn phái" | 333 |

`nSexLimit` lấy từ `faction.xml`: `-1` = không giới hạn; **Thiếu Lâm = 0 (chỉ nam)**, **Nga My = 1 (chỉ nữ)**, 10 phái còn lại `-1`.

### Việc `Join2` làm — có một tác dụng phụ nguy hiểm

`menpainpc.lua:338-360`:

```lua
me.LeaveTeam();              -- <<< RỜI TỔ ĐỘI
me.JoinFaction(nFaction);
self:AddAngerMagic(me);      -- xoá skill 281, thêm skill nộ khí theo ngũ hành mới
Player:ReAssignPotential();  -- cộng lại điểm tiềm năng
```

> ⚠️ **`me.LeaveTeam()` đá bot ra khỏi tổ đội.** Comment gốc trong source ghi rõ lý do: *"先离开队伍，防止白名颜色不变"*. Bot đang có chức năng tự nhận PT và bám đội trưởng ([../roadmap-team-movement.md](../roadmap-team-movement.md)) — nhập môn **phải làm trước khi vào đội**, hoặc phải xin vào lại sau đó. Đây là ràng buộc thứ tự cứng, không né được.

Hộp thoại kết thúc có **đúng 1 lựa chọn**: `"Đệ tử xin tuân lệnh"` (`menpainpc.lua:358`) ⇒ gửi `nSelectIndex = 0` để đóng.

Ngoài ra `me.Msg(...)` hai dòng (`:359`, `:360`) — chat riêng, không phải hộp thoại.

---

## 4. Chọn hệ phái (route)

**Không có NPC, không có menu.** `nRouteId` được chốt trong `KNpcSkill::AddSkillPoint` (`$OLDSRC\gameworld\coregroup\framework\fightskill\knpcskill.cpp:1187`), ở cuối hàm:

```c
// knpcskill.cpp:1261-1268
if (byFactionId != KD_FACTION_NONE && Player[nPlayerIdx].m_cPlayerFaction.GetRouteId() != byRouteId)
{
    if (!Player[nPlayerIdx].m_cPlayerFaction.GetRouteId())
        Player[nPlayerIdx].m_cPlayerFaction.SelectRoute(byRouteId);   // <<< lần đầu: chốt route
    else
        return FALSE;                                                  // đã có route khác: từ chối
}
```

Gói cần gửi: `c2s_fightskill_extend` = 182, sub `101` — [02 §5](02-payload-protocol.md#5-c2s_fightskill_extend--182--sub-101--cộng-điểm-kỹ-năng-và-chốt-hệ-phái).

### Tám hàng rào của `AddSkillPoint(nSkillId, byRouteId)`

| # | Kiểm | Dòng | Bot cần |
|---:|---|---:|---|
| 1 | `m_wRemainFightSkillPoint > 0` | 1196 | Đọc từ `s2c_synccurplayer` offset 7..8 |
| 2 | `byRouteId != KD_FACTION_ROUTE_NONE` (nếu 0 thì `byFactionId` bị ép về `NONE`) | 1203 | Luôn gửi 1 hoặc 2 |
| 3 | `g_Faction.IsHaveSkill(byFactionId, byRouteId, nSkillId)` | 1207 | `nSkillId` phải thuộc đúng phái+hệ trong `faction.xml` |
| 4 | Cấp skill hiện tại `< KD_FIGHTSKILL_MAXLEVEL` (=64) | 1211 | luôn đạt lúc đầu |
| 5 | Skill tồn tại trong `g_cFightSkillMgr` | 1216 | |
| 6 | Lua `FightSkill:CheckCanAddSkillPoint` trả 1 | 1220 | |
| 7 | Không phải "exp skill" (1234), và cấp skill `< MaxLevel` của bảng (1243) | 1234, 1243 | `MaxLevel = 20` cho skill đầu |
| 8 | `nSkillLevel <= m_rNpc.m_Level - spSkill->GetSkillReqLevel()` | 1252 | `ReqLevel = 10` ⇒ cấp 10 là đủ để cộng điểm đầu |

Hàng rào 6 (`$GS\script\fightskill\fightskill.lua:254-287`) **chỉ** chặn skill thứ 11 trong danh sách route (skill cấp 120) khi bit task `(1022, 215)` chưa bật. Skill đầu tiên không bị chặn.

Thành công thì server trừ 1 điểm (`knpcskill.cpp:1278`) và gửi `s2c_fightskill_extend` sub `emFIGHTSKILL_S2C_SKILLPOINT = 6` với số điểm còn lại (`knpcskill.cpp:1279`).

### Chọn `nSkillId` nào

Lấy **skill đầu tiên** của route trong `faction.xml`. Cả 24 route đều có `ReqLevel = 10`, `MaxLevel = 20` — đã kiểm toàn bộ từ `$GS\setting\fightskill\skill.txt`:

| Phái | id | Route 1 | skill | Route 2 | skill |
|---|---:|---|---:|---|---:|
| Thiếu Lâm | 1 | Đao Thiếu | 21 | Côn Thiếu | 29 |
| Thiên Vương | 2 | Thương Thiên | 38 | Chùy Thiên | 50 |
| Đường Môn | 3 | Hãm Tĩnh | 69 | Tụ Tiễn | 59 |
| Ngũ Độc | 4 | Đao Độc | 76 | Chưởng Độc | 86 |
| Nga My | 5 | Chưởng Nga | 96 | Phụ Trợ | 107 |
| Thúy Yên | 6 | Kiếm Thúy | 111 | Đao Thúy | 120 |
| Cái Bang | 7 | Chưởng Cái | 128 | Côn Cái | 137 |
| Thiên Nhẫn | 8 | Chiến Nhẫn | 143 | Ma Nhẫn | 151 |
| Võ Đang | 9 | Khí Võ | 159 | Kiếm Võ | 167 |
| Côn Lôn | 10 | Đao Côn | 175 | Kiếm Côn | 188 |
| Minh Giáo | 11 | Chùy Minh | 194 | Kiếm Minh | 205 |
| Đoàn Thị | 12 | Chỉ Đoàn | 213 | Khí Đoàn | 226 |

Đầy đủ (kể cả tên skill, ReqLevel, MaxLevel) ở [data/mon-phai-he-phai.csv](data/mon-phai-he-phai.csv).

> **Route chốt là chốt vĩnh viễn** tới cấp 60 — muốn đổi phải qua Tẩy Tuỷ Đảo (`menpainpc.lua:96-100`, `Xisuidao.OnEnterXisuidao_Xidian`). Chọn sai là hỏng nhân vật. Cho route vào file cấu hình bot, đừng chọn ngẫu nhiên.

---

## 5. Đường NPC (dự phòng, nếu đường nhanh hỏng)

Cần thêm `c2s_dialognpc` = 106 và phải đứng trong bán kính **248 MPS = 7,75 ô** ([02 §6](02-payload-protocol.md#6-c2s_dialognpc--106--nói-chuyện-npc-đường-dự-phòng)).

Vị trí đầy đủ của 100 NPC: [data/npc-mon-phai.csv](data/npc-mon-phai.csv) — sinh từ `$GS\setting\map\map_info\*\info.txt` + `$GS\setting\map\maplist.txt`. `XPos`/`YPos` trong `info.txt` là **MPS**; cột `cell_x`, `cell_y` là `MPS / 32`.

### 12 Chưởng môn — mỗi phái một người, nằm trên bản đồ phái

| Phái | id | Map | NPC (template) | MPS | Ô |
|---|---:|---|---|---|---|
| Thiếu Lâm | 1 | 9 `shaolinpai` | Huyền Từ (3512) | 55488, 97856 | 1734, 3058 |
| Thiên Vương | 2 | 22 `tianwangbang` | Dương Thiết Tâm (3506) | 54720, 95328 | 1710, 2979 |
| Đường Môn | 3 | 18 `tangmen` | Đường Hiểu (3518) | 53120, 101504 | 1660, 3172 |
| Ngũ Độc | 4 | 20 `wudujiao` | Cổ Yên Nhiên (3524) | 46432, 95232 | 1451, 2976 |
| Nga My | 5 | 16 `emeipai` | Vô Tưởng Sư Thái (3530) | 54912, 92800 | 1716, 2900 |
| Thúy Yên | 6 | 17 `cuiyanmen` | Doãn Tiêu Vũ (3536) | 43232, 93824 | 1351, 2932 |
| Cái Bang | 7 | 15 `gaibang` | Thạch Hiên Viên (3542) | 54816, 99776 | 1713, 3118 |
| Thiên Nhẫn | 8 | 10 `tianrenjiao` | Hoàn Nhan Tương (3548) | 57632, 105344 | 1801, 3292 |
| Võ Đang | 9 | 14 `wudangpai` | Vương Trùng Dương (3554) | 44832, 94368 | 1401, 2949 |
| Côn Lôn | 10 | 12 `kunlunpai` | Tống Thu Thạch (3560) | 52192, 96800 | 1631, 3025 |
| Minh Giáo | 11 | 224 `mingjiao` | Phương Hành Giác (3479) | 56096, 96544 | 1753, 3017 |
| Đoàn Thị | 12 | 19 `daliduanshi` | Đoàn Trí Hưng (3500) | 54336, 99616 | 1698, 3113 |

Toạ độ truyền tống mà Đệ tử tiếp dẫn dùng (`menpainpc.lua`, trường `tbTransPos = {map, x, y}`, đơn vị **ô**) rơi cách Chưởng môn vài ô — ví dụ Thiếu Lâm `{9, 1731, 3064}` so với Chưởng môn ở ô `(1734, 3058)`.

### Hai cái bẫy của đường NPC

1. **Không có Đệ tử tiếp dẫn của Thiên Vương.** Template `3501` (Bùi Viễn) khai báo trong `menpaijieyinren.lua:6` nhưng **không được đặt ở bất kỳ bản đồ nào** — quét toàn bộ `map_info/*/info.txt` ra 0 kết quả. 11 phái còn lại mỗi phái có 8 người ở 8 Tân Thủ Thôn.
2. **Nhân vật mới không sinh ra ở Tân Thủ Thôn.** `$GS\script\player\playerevent.lua:172` gọi `me.NewWorld(24, 1767, 3540)` — map 24 là **Phượng Tường Phủ**, `MapType = city`. Không có tiếp dẫn ở đó.

Hai điều này càng củng cố lựa chọn đường nhanh qua Túi Tân Thủ.

---

## 6. Bot đọc trạng thái ở đâu

| Cần biết | Nguồn | Ghi chú |
|---|---|---|
| `nFaction` | `s2c_synccurplayer` (68) byte 35 bit 0–3 | 0 = chưa nhập môn |
| `nRouteId` | `s2c_synccurplayer` (68) byte 35 bit 4–7 | 0 = chưa chọn hệ |
| `nSex` | `s2c_synccurplayer` (68) byte 34 bit 0–1 | 0 nam, 1 nữ |
| Điểm kỹ năng còn lại | `s2c_synccurplayer` (68) byte 7..8 | cần > 0 để chốt route |
| Cấp độ | `KNPC_SYNC` byte 11..12 bit 4–11 của entity mình | |

Bố cục: [02 §8, §9](02-payload-protocol.md#8-s2c_synccurplayer--68--đọc-trạng-thái-môn-phái-của-chính-mình).

**Chốt trạng thái bằng gói 68, đừng suy từ việc "đã bấm nút rồi".** Mọi hàng rào ở trên đều trượt trong im lặng — server chỉ trả một `Dialog:Say` báo lỗi, không có mã lỗi máy đọc được.
