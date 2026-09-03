# MEMORY.md — Tri thức engine đã kiểm chứng

> Luật làm việc: [CLAUDE.md](CLAUDE.md). Bản đồ thư mục: [CONTEXT.md](CONTEXT.md).
>
> **Quy ước cột "Nguồn":**
> `✔` = đã tự mở file đọc nguyên văn.
> `~` = lấy từ bản index tự động, **phải kiểm lại số dòng** trước khi trích dẫn
> trong code hoặc báo cáo.
>
> Gốc: `old_src/gameworld/coregroup/`. Đường dẫn dưới đây rút gọn từ đó.

---

## 1. AI tự đánh của client (Ctrl+F) — `framework/kautoai.cpp`

Đây là **khuôn mẫu chuẩn** cho mọi hành vi chiến đấu của bot.

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| Vòng AI của **chính người chơi** chạy mỗi **10 khung hình** (≈ 555 ms ở 18 FPS), không phải 10 ms | `framework/knpcai.cpp:338-341` (`m_nNextAITime = nCurTime + 10`, `nCurTime = SubWorld[].m_dwCurrentTime` = bộ đếm KHUNG) | ✔ |
| Vòng AI của người chơi KHÁC trên server: 20 khung | `knpcai.cpp:309` `PLAYER_AI_TIME 20` | ✔ |
| **Đang có mục tiêu thì GIỮ NGUYÊN**, chỉ gọi Lua `AutoAi.ChangeSkill` để đổi chiêu — KHÔNG quét lại mục tiêu | `kautoai.cpp:408-422` | ✔ |
| Buông mục tiêu khi `PlayerCanAttack` trả false | `kautoai.cpp:423-427` | ✔ |
| **Không có mục tiêu** → lấy `GetLastDamageNpcIdx()` làm mục tiêu, chỉ qua `PlayerCanAttack` | `kautoai.cpp:454-465` | ✔ |
| Không có gì → gọi Lua `AutoAi.AutoFight` | `kautoai.cpp:467-470` | ✔ |
| `PlayerCanAttack` = **ba điều kiện**: (1) không `do_death`/`do_revive` và `m_dwID > 0`; (2) `InEyeshot` (trong `m_nVisionRadius`); (3) `KNpcRelation::CheckRelationSet(self, tag, relation_enemy)`. **KHÔNG hỏi Kind, KHÔNG hỏi tuổi quan sát** | `kautoai.cpp:1045-1057` | ✔ |
| `InEyeshot` = `GetDistanceSquare < m_nVisionRadius²` | `kautoai.cpp:1082-1089` | ✔ |
| Sổ đen mục tiêu: `AI_TIME_BLACK_LAST = 1000*3` ms | `kautoai.cpp:42` | ✔ |
| Vào sổ đen sau `AI_TIMES_ADDBLACK = 15` nhịp AI liên tiếp **không tụt máu** | `kautoai.cpp:40`, `TargetCircle::IsDoIt` `kautoai.cpp:136-160` | ✔ |
| Sổ đen chỉ **2 ô** (`AI_BLACK_COUNT`) | `kautoai.cpp:39` | ~ |
| `m_nAttackRadius` mặc định 1000 MPS | `kautoai.cpp:305`, `kautoai.cpp:835` | ✔ |
| Lua đặt `g_cAutoAi.m_nAttackRadius` = **90 % tầm chiêu** — đây là **bán kính TIẾN VÀO**, KHÔNG phải cổng cho phép bắn | `api/libscriptfuns_ai.cpp:69-70` | ~ |
| `PlayerFindAim` quét theo region: gom `mpNpcFound` (quái) và `mpPlayerfound` (người), rồi **chỉ duyệt `mpNpcFound`** — vòng duyệt người chơi **bị comment** | `kautoai.cpp:863-1043` | ✔ |
| Mục tiêu phải `CheckIfCanDirectMove` (đi thẳng tới được) | `kautoai.cpp:1036` | ✔ |

> **Hệ quả quan trọng:** auto-AI gốc của client **không bao giờ tự tấn công người
> chơi**; nó chỉ đánh trả người đã đánh mình (đường `GetLastDamageNpcIdx`). Mọi
> hành vi "chủ động PK người" của bot là chính sách riêng và phải có cổng rõ ràng.

---

## 2. "Ai vừa đánh mình" — nguồn của phản kháng

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| Client ghi `SetLastDamageNpcIdx(nIdx)` **ngay từ gói chiêu thức** (khi `MapX == -1`, `MapY` là id mục tiêu, `nIdx` là kẻ bắn). Không hỏi Kind, không hỏi PKMode, không chờ đồng bộ | `protocol/kprotocolmgr.cpp:1046-1049` | ✔ |
| Ghi từ `CalcDamage` khi thật sự trúng đòn | `framework/knpc.cpp:3488` | ✔ |
| Ghi thêm ở nhánh ma pháp cho `kind_normal` khi quan hệ là địch | `knpc.cpp:3645-3649` | ✔ |
| Xoá khi mục tiêu không đánh được nữa | `kautoai.cpp:463` | ✔ |

---

## 3. Bảng quan hệ — `logic/knpcrelation.cpp::fnEnemy`

Các `return FALSE` theo đúng thứ tự (đọc nguyên văn, ✔):

1. `npcTag.m_nDefenseState > 0` — đang được bảo hộ
2. `npcThis.m_nHideAll > 0 || npcTag.m_nHideAll > 0`
3. `m_CurrentCamp == camp_event` (phe GM) ở một trong hai bên
4. `fnSelf(npcThis, npcTag)` — cùng một người
5. `npcThis.IsDead() || npcTag.IsDead()`
6. *(client)* `m_bClientOnly` ở một trong hai bên
7. **`(Kind == kind_player && (m_FightMode == 0 || m_bProtected))` ở BẤT KỲ bên nào** ← `knpcrelation.cpp:275`
8. `GetRangeDamageFlag()` hai bên khác nhau
9. `Kind == kind_peace` ở một trong hai bên

Sau đó chia ba nhánh (npc-npc / npc-người / người-người). Nhánh **người-người**
loại thêm: `IsFreshPlayer` (một trong hai), cùng **liên minh**, cùng **bang**
(`fnTong`), cùng **tộc** (`fnFamily`), cùng **tổ đội** (`fnTeam`). Cuối cùng mới
tra `ms_RelationTable[Kind][Kind][Camp][Camp] == relation_enemy`.

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| `IsFreshPlayer` = `(m_Level < FRESHMAN_LIMIT \|\| m_Camp == camp_begin) && m_Kind == kind_player` | `knpc.cpp:1167-1173` | ~ |
| `FRESHMAN_LIMIT = 50` | `include/knpcdef.h:36` | ~ |

> **Hệ quả:** nhân vật **cấp < 50 HOẶC chưa vào môn phái** không PK được — áp cho
> **cả hai chiều**.

---

## 4. `m_FightMode` — trạng thái chiến đấu

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| Là cổng cứng của `fnEnemy`: **cả hai bên** phải khác 0 | `knpcrelation.cpp:275` | ✔ |
| **KHÔNG có protocol C2S nào bật nó** | (đã rà `kprotocolmgr.cpp`) | ~ |
| Chỉ script server đặt được: `me.SetFightState(n)` → `Npc[...].SetFightMode(n)` | `api/kluaplayer.cpp:11526-11530` | ~ |
| Server tự bật cho toàn bộ người chơi khi Tống Kim bắt đầu | `mission.lua:OnTimer_SignupEnd` | ✔ |
| Server bật khi đi qua cổng Hậu Doanh → Đại Doanh | `battle_trap.lua:_BaseToOuter` | ✔ |
| Bot tự đọc `m_FightMode` **của chính mình** qua gói đồng bộ người chơi, cờ `0x08` của `bySomeFlag` | `knpc.cpp:5641-5642` (`if (m_FightMode) PlayerSync.bySomeFlag |= 0x08;`) | ✔ |
| Cùng byte đó: 3 bit thấp = chế độ PK, `0x20` = đang cưỡi ngựa | `knpc.cpp:5637-5648` | ✔ |

---

## 5. Chế độ PK — `logic/kplayerpk.cpp::SetNormalPKState`

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| 5 chế độ: `PRACTISE(0) / CAMP / TONG / BUTCHER / UNION` | `include/kplayerpk.h` | ~ |
| Cờ cấm đổi của script bản đồ: `if ((!bForce) && m_bForbidClientChangePKFlag) nFlag = -1;` → **nuốt hẳn yêu cầu** | `kplayerpk.cpp:469-470` | ✔ |
| Về **Luyện Công** chỉ được chấp nhận khi `bForce \|\| (m_nNormalPKFlag && m_nNormalPKTime >= GetPKStateChangeLimitTime())` | `kplayerpk.cpp:476` | ✔ |
| `PKStateChangeLimitTime` mặc định **180 giây** (đọc từ ini, nhân `GAME_FPS`) | `kplayerpksetting.cpp:56-57` | ✔ |
| Bị từ chối → server gửi `s2c_msgshow` mã `enumMSG_ID_PK_ERROR_8` | `kplayerpk.cpp:483-490` | ✔ |
| **Bật** PK (CAMP/TONG/BUTCHER/UNION) thì gán thẳng, `bForce` không liên quan | `kplayerpk.cpp:496-503` | ✔ |
| Sau MỌI trường hợp (kể cả bị từ chối) server vẫn gửi `PK_NORMAL_FLAG_SYNC` qua `s2c_playerpk_extend` với cờ **hiện tại** | `kplayerpk.cpp:508-518` | ✔ |
| Handler c2s: `if (m_nIndex && !m_FightMode && !GetForbidClientChangePKFlag()) SetNormalPKState(byState, TRUE); else SetNormalPKState(byState, FALSE);` — đang chiến đấu **vẫn đổi được**, chỉ khác `bForce` | `kprotocolmgr.cpp:~4588` `c2sPKApplyChangeNormalFlag` | ~ |

> **Hệ quả thực hành:** yêu cầu về Luyện Công phải **thử lại có nhịp lùi cho tới
> khi server xác nhận** — cả hai lý do từ chối (mốc 180 giây, cờ cấm của map) đều
> **tự hết** theo thời gian hoặc khi rời map. Bỏ cuộc sau N lần là để nhân vật
> mang PK mở tới hết phiên.

---

## 6. Cổng thi triển chiêu — `framework/fightskill/knpcskill.cpp`

| Cổng | File:dòng | Nguồn |
|---|---|---|
| **Tầm đánh**: `nDistance <= spFightSkill->GetAttackRadius()`, sai thì `emFIGHTSKILL_USEFAILED_RADIUSERR` | `knpcskill.cpp:540` (`CanCastOutSkill`) | ~ |
| Cấp/quyền chiêu | `knpcskill.cpp:1584` `__CheckLimit` | ~ |
| Cờ cấm dùng chiêu | `knpcskill.cpp:1663` `__CheckForbit` | ~ |
| Hồi chiêu: `dwNextCastTime <= dwCurrTime` | `knpcskill.cpp:1677` `__CheckCDTime` | ~ |
| Loại vũ khí: `CheckWeaponLimit(GetWeaponLimited())` | `knpcskill.cpp:1610` | ~ |
| **Ngựa**: `GetHorseLimited()` — `0` = tuỳ, `1` = **phải xuống ngựa**, `2` = phải cưỡi | `knpcskill.cpp:1613-1621` | ~ |
| **Môn phái**: `GetFactionLimited() == rcPlayer.m_cPlayerFaction.GetFactionId()` | `knpcskill.cpp:1628` | ~ |
| Nộ khí | `knpcskill.cpp:1634` | ~ |

> **Suy ra được (bot đang dùng):** một chiêu có `FactionLimit != 0` chỉ **người
> chơi** thi triển được — quái không có môn phái. Đó là bằng chứng định danh
> **có sẵn trong gói chiêu**, không phải chờ gói toàn trạng.

Khoảng cách:

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| `GetDistanceBaseCellCenter` bỏ phần lẻ trong ô (chỉ dùng `MapX/MapY`) | `framework/knpcmgr.cpp:607` | ~ |
| `GetDistance` có cả `OffX/OffY` | `knpcmgr.cpp:517` | ~ |
| **Không cộng bán kính thân** ở bất kỳ nhánh nào | — | ~ |

Một ô = **32 MPS**.

---

## 7. Aura và trạng thái kỹ năng

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| Vòng đắp lại aura: `GAME_NORMALAURA_UPDATE_TIME = GAME_FPS * 2` (36 khung ≈ 2 giây) | `knpc.cpp:99` | ~ |
| Áp dụng theo `m_LoopFrames % GAME_NORMALAURA_UPDATE_TIME` → `CastAuraSkill(m_ActiveAuraID)` | `knpc.cpp:1348` | ~ |
| Aura có **thời lượng tối thiểu 45 khung** (2,5 giây) dù template khai ít hơn | `framework/fightskill/kfightskill.cpp:242-244` | ~ |
| Buff đắp lại khi bị đánh: `m_sAddedWithEnemy` cùng nhịp 2 giây | `knpc.cpp:1397` | ~ |

> Nhịp là **theo khung hình**, không theo đồng hồ tường. GS mất khung thì aura
> chậm theo — đây là nguồn của hiện tượng "aura nhấp nháy 1-2 giây".

---

## 8. Đồng bộ npc — **đọc kỹ, đây là chỗ hay suy luận sai nhất**

Có **hai loại gói hoàn toàn khác nhau**:

### 8.1 Gói SỰ KIỆN — tính bằng mili-giây

Đi **ngay lập tức** bằng `SendDataToNearRegion` khi sự việc xảy ra: đi/chạy, ra
chiêu, trúng đòn, chết, đổi cờ PK, lên/xuống ngựa. Địch đứng cạnh được nhận ra
**tức thì**. Không có chuyện "chờ mấy giây mới thấy nhau".

### 8.2 Gói TOÀN TRẠNG (`NPC_NORMAL_SYNC`) — vòng tròn theo region

```cpp
// framework/kregion.cpp:517-535  KRegion::Activate()  (mỗi khung hình một lần)
if ((nCounter << 1) == m_nNpcSyncCounter)
    Npc[nNpcIdx].NormalSync();
nCounter++;
...
m_nNpcSyncCounter++;
if (m_nNpcSyncCounter > m_NpcList.GetNodeCount() * 2)
    m_nNpcSyncCounter = 0;
```
✔ — mỗi khung hình **đúng một npc** được đồng bộ toàn trạng; một vòng mất
`2 × N` khung với region có `N` npc.

| N npc trong region | Một vòng |
|---|---|
| 20 | ≈ 2,2 s |
| 50 | ≈ 5,6 s |
| 100 | ≈ 11 s |

### 8.3 Trần tin cậy do CHÍNH client đặt

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| `MAX_SYNC_TIMES = 120` khung (≈ 6,67 s ở 18 FPS) | `include/kregion.h:23` | ✔ |
| Quá 120 khung không nhận gói nào của một npc → **client XOÁ HẲN npc đó** | `knpc.cpp:757-766` | ✔ |
| `m_SyncSignal` được làm mới bởi **rất nhiều** handler protocol (đi, chạy, chiêu, …), không chỉ gói toàn trạng | `kprotocolmgr.cpp:620, 783, 799, 832, 852, 864, 936, 961, 1065, 1111` | ✔ |
| Npc ra ngoài `MAX_SYNC_RANGE` (9 region × 32) cũng bị xoá | `knpc.cpp:748-756` | ✔ |

> **Kết luận đúng:** một npc còn nằm trong thế giới của client thì chắc chắn đã
> được nhắc tới trong vòng **≤ 6,67 giây**. Đó là trần tin cậy tự nhiên cho một
> **mục tiêu đã cam kết**. Đừng dùng con số nào lớn hơn, và cũng đừng nói "đồng
> bộ mất 13-15 giây" — ghi chú cũ nói vậy là **sai**; nó nhầm chu kỳ của gói
> toàn trạng với độ trễ nhận diện.

---

## 9. Tổ đội / bang / tộc / di chuyển — số hiệu gói

> Cột này lấy từ index tự động (`~`). **Luôn đối chiếu lại với
> `gsprotocol/sizes_generated.go`** — bảng đó sinh từ nguồn, còn đếm enum bằng
> mắt đã từng lệch 3.

| Việc | Hằng | Handler | Nguồn |
|---|---|---|---|
| Tổ đội c2s / s2c | `c2s_team` / `s2c_team` | `c2sTeamProtocol` `kprotocolmgr.cpp:4248`; `s2cTeamProtocol` `:1621` | ~ |
| Bang c2s / s2c | `c2s_tong` / `s2c_tong` | `c2sTong` / `s2cTong` | ~ |
| Tộc c2s / s2c | `c2s_kin` / `s2c_kin` | `c2sKin` / `s2cKin` | ~ |
| Đi bộ / chạy | `c2s_npcwalk` / `c2s_npcrun` | `NpcWalkCommand` `:4076`, `NpcRunCommand` `:4127` | ~ |
| Lên/xuống ngựa | `s2c_itemride` | `s2cItemRide` `:1425` | ~ |
| Đổi cờ PK | `s2c_playerpk_extend` + `emKPK_SUBPROTOCOL_S2C_NORMAL_FLAG` | `kplayerpk.cpp:508-518` | ✔ |
| Đồng bộ npc / người | `s2c_syncnpc`, `s2c_syncnpcmin`, `s2c_syncnpcmin2`, `s2c_syncnpcminplayer` | `kprotocolmgr.cpp:136-139` | ✔ |
| Hồi sinh về thành | `c2s_playerrevive` type 0 (gói 112) | — | ~ |

**Di chuyển:** mỗi gói mang **một chặng**; server sửa lại chặng trước bằng
`m_cMoveQueue.ReViseLastPos(nOrgX, nOrgY)` (`kprotocolmgr.cpp:4108`). `nOrg` là
đích của chặng **TRƯỚC**, không phải vị trí hiện tại — gửi ảnh chụp làm `nOrg`
thì nhân vật chạy ngược.

---

## 10. Kho sự thật vận hành đã đo (không phải engine)

| Sự thật | Đo ở đâu |
|---|---|
| `bot_id` là **lượt vào game**, không phải nhân vật (198 `bot_id` ↔ 144 `char_id`) | log bot |
| `char_id = md5("user\|role")[:12]` | `data_account.txt` |
| `bots.log` xoay mỗi ~18 giây khi tải cao | log bot |
| Cầu ops cũ: **8 lệnh / 3 giây** cho toàn hạm đội | `bot_ops.tsv` |
| Sổ TSV đa tiến trình bị rách (9 GS append không khoá) → không dùng làm nguồn idempotency | — |
| `KSkillCast nParam2` là bug copy-paste của engine, vô hại | `kautoskill.cpp` |
| Mức nền LostFPS đều nhau ở mọi GS bất kể số người → lập bảng theo GS trước khi đổ lỗi cho bot | log server |
| GS7 từng access violation trong `PlayerPray` — chỉ thấy trong **Windows Event Log** | Event Log |
| `Npc[hoadang] not found` × 84 lúc khởi động = thiếu dữ liệu NPC, không liên quan Lua | `script_*.log` |
| Bishop socket error **10054** cụm quanh lúc 300 bot cùng vào trận | `KG_Bishop_*.log` |

---

## 11. Số đo nền — soak 03/09/2026 (20:15–21:05, 300 nhân vật)

| Chỉ số | Giá trị |
|---|---|
| `SKILL_ALLOC_GUARD_SUMMARY` | **182.503** (sự kiện đông nhất — đã sửa tiết chế) |
| `COMBAT_CAST_SENT` / `_TERMINAL` | 104.229 / 104.140 |
| `COMBAT_CAST_TERMINAL` `opcode_93` (thành công) | 86.621 (82,6 %) |
| `COMBAT_CAST_TERMINAL` `target_invalid` | 17.077 (16,4 %) |
| `COMBAT_CAST_TERMINAL` `opcode_89` (sai tầm) | 156 |
| `PK_IDLE_NO_TARGET` | 11.583 — `rotation_target_unavailable` 4.791, `combat_mounted` 3.176, `safe_zone` 1.199, `onboarding_active` 779 |
| Dòng có `scan_examined>0` nhưng `scan_eligible=0` | 5.400 (46,6 %), chủ yếu `reject_identity` 3.903 |
| `PACKET_CIRCUIT_BREAKER_OPEN` | **4.871**, 4.869 ở `lane=combat`, protocol 77 |
| `TONG_KIM_REAR_CAMP_GATE_BLOCKED` | 4.806 — 100 % `rear_camp_gate_needs_team`, `team_size=0` |
| `ORG_CONFIG_TEAM_RELOCATED` `map_id=26` | 443 |
| `TEAM_CREATED` | 488, số hiệu tổ đội của **một** nhân vật chạy từ 3 → 251 |
| `in_team=true` ở dòng `BOT_STATS` cuối | **0 / 300** |
| `phase7_phase=EVENT_ADMISSION` đứng yên | từ 20:54 → 21:03 |
| Server `BattleJoin1` | 299 (20:50:22 → 20:54:02) |
| `SELF_DEFENSE_RETALIATION_STARTED` | 6 (cả hạm đội), trễ tới đòn đầu 0,003 – 4,3 giây |
| Số lượt trả PK về Luyện Công | **0** |
| Nhân vật chưa từng bắn một chiêu nào | 19 / 300 |
