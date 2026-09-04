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

## 11. Số đo nền — soak 03/09/2026 (20:33–21:02, 300 nhân vật, 2 file 118 MB)

| Chỉ số | Giá trị |
|---|---|
| `SOAK_RUNTIME_SUMMARY` mallocs | **137–202 triệu/phút ≈ 2,3–3,4 triệu malloc/s (~1,3–1,7 GB/s)** |
| GC cycles | **250–313/phút ≈ 4,2–5,2 chu kỳ/s** (live heap ~285–370 MB, GOGC mặc định 100) |
| `PACKET_CIRCUIT_BREAKER_OPEN` | protocol 77 (C2SNpcskill) lane=combat — cast bị ngân sách làn vứt |
| `TONG_KIM_REAR_CAMP_GATE_BLOCKED` | 3.845, 295 char, **100% team_size=0** (bão relocate đội trước giờ G) |
| Bão tổ đội khi vào trận | `TEAM_MEMBER_LEFT` 1.025 vs `TEAM_MEMBER_ADDED` 245; cuối phiên chỉ 195/726 `in_team=true` |
| `PK_IDLE_WITH_TARGET stage=fresh_fence` | 3.512 dòng — **1.826 `movement_in_progress` + 1.130 `movement_transaction:FUTURE_COMBAT_APPROACH`** ≈ 96% "thấy địch không đánh" chỉ vì CHÂN ĐANG ĐI |
| `MOVE_STUCK` | 50 (train) → 160 (sự kiện), 92,5% là `FUTURE_TK_MOVE`, 72,5% thuộc char có team |
| `PK_QIANKUN_DIALOG_IGNORED` | 1.065 (`pk_event_transport_restricted` — hộp thoại cũ/trễ + `cancelTeleport` mỗi nhịp) |
| Phù về thôn lặp | 1.126 `WORLD_MAP_CHANGED` / 297 char ≥2 lần/16 phút; `TELEPORT_TIMEOUT` ×20 (script niệm 10 s, huỷ nếu đang chiến đấu) |
| `SELF_DEFENSE_*` | chỉ 104 event/18 char khi train; 73 event trong sự kiện — đường ghi kẻ đánh bị giới hạn ở gói nhắm-id (`MpsX==-1`) |

## 12. Ngựa / FightMode / PK flag — byte `bySomeFlag` của PLAYER_SYNC

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| Encode: 3 bit thấp = `GetNormalPKState()`, `0x08` = FightMode, `0x20` = đang cưỡi ngựa | `framework/knpc.cpp:5637-5648` | ✔ |
| Decode (client): `m_nPKFlag`, `SetFightMode(0/1)`, `SetRideHorse(bit 0x20)` — cho MỌI người chơi trong vùng | `protocol/kprotocolmgr.cpp:2438-2457` | ✔ |
| `KPlayer::DoRideHorse` IM LẶNG khi: không mặc ngựa (`GetEquip(emEQUIPPOS_HORSE)<=0`) hoặc `GetRideHorse()==bRide` (trạng thái không đổi) — bot chờ ACK không bao giờ tới | `framework/kplayer.cpp:2987-3004` | ✔ |
| gói tối giản người chơi `s2c_syncnpcminplayer` (81, 9 B) CHỈ mang toạ độ — cờ PK/FightMode/riding chỉ có ở gói sync đầy đủ 74/75/76/77 | `include/protocol/kprotocol.h:212-218`, `knpc.cpp:5692-5710` | ✔ |
| Kích thước gói: `s2c_syncplayermin`(75)=7 B, `min2`(76)=11 B, `min3`(77)=22 B | `gsprotocol/sizes_generated.go` | ✔ |

## 13. Client AI — đuổi mục tiêu, nhịp bắn, PK matrix, những thứ client KHÔNG tự làm

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| Client TỰ ĐUỔI mục tiêu ngoài tầm: `FollowPeople` chạy **mỗi frame**, đủ tầm thì `SendCommand(do_skill)`, thiếu tầm thì `ClientGotoNpc` — vừa chạy vừa bắn | `framework/knpcai.cpp:3660-3676`, `knpc.cpp:11506-11511` | ✔ |
| Nhịp bắn thật = **CD của chiêu** (`GetDelayPerCast`), không có khoảng nghỉ nào khác; vòng 10 frame chỉ là nhịp re-target | `knpc.cpp:2772-2788`, `knpcskill.cpp:1677-1686`, `kfightskill.h:252` | ✔ |
| PVP matrix (client): PRACTISE → FALSE luôn (466-469); CAMP vs CAMP qua `fnCamp` so `m_CurrentCamp` (476-486); CAMP vs TONG/UNION/BUTCHER → TRUE (487-490); BUTCHER → TRUE tuyệt đối (514-517). Server tương tự 599-654 | `logic/knpcrelation.cpp` | ✔ |
| `ms_RelationTable` chỉ quyết nhánh npc-npc / player-vs-npc; **pvp do ma trận PK mode + camp quyết**, bảng không được dùng ở nhánh người-người | `knpcrelation.cpp:28, 841-876, 658` | ✔ |
| KHÔNG đường nào tự bật PK khi bị đánh; `c2sPKApplyChangeNormalFlag`: không FightMode và không cấm → `bForce=TRUE`, ngược lại FALSE (về Practice cần đủ 180 s) | `protocol/kprotocolmgr.cpp:4588-4617`, `kplayerpk.cpp:467-519` | ✔ |
| Client AI KHÔNG tự: nhảy (khinh công = skill 10 hoặc `c2s_npcjump`, `kprotocolmgr.cpp:4231-4238`), hồi sinh (`c2s_playerrevive` type REMOTE/LOCAL/ACCEPT_CURE), hay chọn người chơi làm mục tiêu (vòng `mpPlayerfound` bị comment) | `kautoai.cpp:999-1003`, `kplayer.cpp:3472-3534` | ✔ |
| Chấp nhận cast khi đang chạy: `CanCastOutSkill` không hỏi tư thế; bảng `KE_FIGHTSKILL_USEFAILED` không có mã "đang di chuyển" | `knpcskill.cpp:466-560`, `kfightskillsetting.h:38-58` | ✔ |

## 14. Chế độ PK do SCRIPT SERVER tự đặt — đã kiểm chứng nguyên văn (04/09/2026)

| Sự thật | File:dòng | Nguồn |
|---|---|---|
| Tống Kim: `JoinPlayer` đặt `pPlayer.nPkModel = CAMP(1)` + `nForbidChangePK = 1` → bot KHÔNG đổi được PK trong trận (và không cần — đã là CAMP); rời trận server tự trả PRACTISE | `mission/mission.lua:307-310, 527-530` + `mission/battle/mission.lua:103` | ✔ |
| BHD: `JoinGame` đặt `nForbidChangePK=1` (`_SetPKState`); khi trận bắt đầu `ProcessFightStart` đặt `nPkModel = UNION` (có liên minh, tầng >1) hoặc `TONG` cho TẤT CẢ người trên map tầng 1 + `SetFightState(1)`; các tầng trên không ghi đè | `pvp/baihutang_gs.lua:130-140, 252-255`; `pvp/baihutang_logic.lua:95` | ✔ |
| BHD map HALL (225/274/333) OnEnter = PRACTISE; chết trong BHD → KickPlayer ra ngoài (không báo danh lại được); lối ra = xa phu template 2659 | `pvp/baihutang_def.lua:233-290`; `baihutang_logic.lua:44-66`; `npc/chefu.lua:104` | ✔ |
| Báo danh BHD: 4 cổng template 2655-2658, MAX 50 người/cổng; 6 route bot = hall 225×3 cổng + hall 274×3 cổng = đúng 300 chỗ; cầu lua `BotBaiHuTangCmd` REGISTER_HALL/ENTER_GATE/ADVANCE/EXIT | `npc/baihutang_baoming.lua:4, 148-231`; `botai/bot_baihutang.lua:36-56` | ✔ |
| Map luyện giờ boss (0200-0220/0930-0955/1530-1600/1930-2000/2230-2300): bản script repo ép `nPkModel = TONG` cho người có môn phái, `nForbidChangePK` đã bị comment (không cấm đổi). Owner xác nhận bản live GS ép ĐỒ SÁT ⇒ bot phải tự gửi `StateTong` (gói native đi được khi không có cờ cấm) | `map/map.lua:782-824` | ✔ |
| Lua API duy nhất đặt PK mode = property `pPlayer.nPkModel`; KHÔNG tồn tại hàm SetNormalPKState/SetPKState trong script | `player/define.lua:118-122` | ✔ |
| Thể lực theo PK mode: ExerciseRunSub=1, FightRunSub=1, **KillRunSub=9** — chạy ở Đồ Sát tốn 9× thể lực | `$GS\setting\playerattrib_jx1.txt` + `KNpc::OnRun` | ✔ |
| Cầu lua bot: `BotSelfDefenseCmd` chỉ FIGHT_ON/OFF (rate 1 s/tên); `BotBaiHuTangCmd`/`BotTongKimCmd`/`BotWorldBossCmd` (QUERY-only); `bot_operations.lua` poll file 3 s | `botai/*.lua` | ✔ |

## 15. Số đo — độ trễ nhận diện mục tiêu (soak 03/09)

| Số đo | Giá trị |
|---|---|
| `in_range_latency_ms` (57.823 cast); lần bắn đầu vào mục tiêu mới (attempt_id=1, N=20.285) | **p50 = 1,82 s · p90 = 6,90 s · p99 = 47 s**; bucket ≥8 s chiếm 5.251 |
| `sync_window` (PK_IDLE_NO_TARGET, vùng train đông) | p50 ≈ 2,9–3,9 s · **p90 = 13 s** |
| `reject_stale*` trong PK_IDLE_NO_TARGET | 38–83% mẫu > 0; `reject_stale_position` = 829/897 (92,4%) tại map 108 |
| Vòng đồng bộ region = 2×N khung (18 FPS) | 41–49 bot đồng thời/map + quái ⇒ chu kỳ 6,7–13 s — LỚN HƠN hạn tuổi 5–6,67 s cũ ⇒ ứng viên nhấp nháy trong/ngoài hạng |
| `REQUEST_NPC_FAIL_RECEIVED` | 2.161 — tập trung map train (110: 619, 108: 498, 107: 401) |
| Phản kháng | 18 lượt `RETALIATION_STARTED`/18 char; chỉ 6/18 ra đòn ≤20 s — nguyên nhân: AoE không được ghi (đã fix), cast bị cổng di chuyển chặn (đã fix), kẻ tấn công chưa sync (client cũng vậy) |

## 16. Hai cửa sổ giờ của `map/map.lua` — KHÁC NHAU (kiểm nguyên văn 04/09/2026)

Đây là chỗ cả hai bản thẩm định phase 12 đều suýt kết luận sai. `Map:OnEnter`
có **hai khối độc lập**, hai khung giờ **không trùng nhau**:

| Khối | Khung giờ | Làm gì | Điều kiện |
|---|---|---|---|
| `map.lua:707-731` (`CheckMapChoPhep`) | `0145-0230`, `0915-0950`, `1515-1550`, `1915-1950`, `2215-2250` | `me.SetFightState(1)` — **bật cờ chiến đấu**. Nhánh `else` chỉ gỡ `nForbidChangePK = 0` | chỉ cần map nằm trong `CheckMapChoPhep` |
| `map.lua:781-807` | `0200-0220`, `0930-0955`, `1530-1600`, `1930-2000`, `2230-2300` | `me.nPkModel = TONG` — **ép PK Bang** | map trong danh sách 26 id **VÀ** `me.nFaction > 0` **VÀ** có `KTong` hoặc `KKin` |

Ba hệ quả bắt buộc phải nhớ:

1. **Vào map lúc `0145-0159`: CÓ FightMode, KHÔNG có TONG.** Cửa sổ cờ chiến đấu
   rộng hơn cửa sổ ép PK ở cả hai đầu.
2. **`OnEnter` chạy cho MỌI lần vào map**, kể cả cú `NewWorld` do Càn Khôn Phù.
   Nên "chết → hồi sinh ở thành → phù lên theo đội trưởng" **trong khung giờ**
   thì server tự bật lại cờ hộ. Nhóm THẬT SỰ thiếu cờ hẹp hơn nhiều: bot **đã
   đứng sẵn trên map từ trước khung giờ** — `OnEnter` của nó chạy ngoài khung
   nên không bật, và nó không rời map nên `OnEnter` không chạy lại. Đó là nhóm
   duy nhất `ensureBossFightMode` phục vụ.
3. **Ép TONG còn đòi có bang hoặc tộc.** Nhân vật `nFaction > 0` mà không
   `KTong`/`KKin` nào thì rơi xuống nhánh dưới (vẫn `nPkModel = TONG`), nhưng
   `nFaction == 0` thì cả khối không chạm tới.

## 17. Tống Kim — cổng Hậu Doanh `_BaseToOuter` (kiểm nguyên văn 04/09/2026)

`mission/battle/battle_trap.lua`, `tbCampBase:_BaseToOuter` (dòng 68-107):

| Dòng | Chốt | Ghi chú |
|---|---|---|
| `:69-73` | `me.GetTeamMemberList()` khác `nil` | **Một đội MỘT NGƯỜI là hợp lệ** — khối đòi đội đông hơn ở `:87-93` đã bị comment out |
| `:76-85` | Không được có **2 thành viên cùng `nFaction` VÀ cùng `nRouteId`** | Chốt này CHƯA được ghi ở bản thẩm định nào. Đội tự lập 1 người không dính |
| `:94-99` | `Battle.TIME_DEATHWAIT` sau khi chết | |
| `:102` | `SetFightState(1)` | **Qua cổng là server tự bật cờ chiến đấu** — bot không cần gửi gì thêm |
| `:199` (`OnTrap_OuterToBase`) | `SetFightState(0)` | Vào lại Hậu Doanh là cờ tắt |

Đáy phía server nếu bot không tự ra được: watchdog `mission/battle/mission.lua:619-626`
đẩy người ở state 2 + `nFightState == 0` ra `OuterCamp1` sau `TIME_PLAYER_STAY = 180`
giây (`define.lua:18`).

## 18. Đính chính trích dẫn BHD (04/09/2026)

- `MAX_NUMBER = 50` nằm ở **`npc/baihutang_baoming.lua:4`**, KHÔNG phải
  `botai/bot_baihutang.lua:4` (dòng đó là `local tb = Item.tbBotBaiHuTang`).
- Cổng template `2655-2658` ở `botai/bot_baihutang.lua:32-37`; `nCoachTemplate = 2659`
  ở `:23`.
- `npc/chefu.lua:104` là `OnTrans` (không chứa 2659), và `OnTrans` của xa phu đặt
  `SetFightState(0)` tại `:110` — **chiều RA khỏi BHD về thành thì server tự tắt cờ**.
- BHD kết thúc: `ProcessFightStop` (`pvp/baihutang_gs.lua:89-98`) **KHÔNG** reset
  PK/fight-state; đường khôi phục thật là `OnLeave` của từng map trong
  `baihutang_def.lua`.
