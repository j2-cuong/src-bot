# Phase 5 - Khao sat che tao, giao dich va vong doi trang bi

Tai lieu nay la ket qua khao sat de trien khai trong `bot-platform`. Phase 5 chua bao gom thay doi ma nguon runtime.

## 1. Pham vi va nguon doi chieu

Thu tu uu tien khi co khac biet:

1. `old_src` dung de xac dinh opcode, kich thuoc va layout packet.
2. `D:\Soucre\dev_kiemthe\Sever` dung de xac dinh Lua/setting dang chay thuc te.
3. `bot-platform` dung de xac dinh trang thai hien tai, diem tich hop va khoang trong can bo sung.

Khong duoc hard-code hanh vi chi dua tren client cu. Dac biet, menu Da Luyen Dai Su tren server dang chay da bi tuy bien so voi `old_src`.

## 2. Ket luan kien truc

Phase 5 can mot bo dieu phoi thao tac vat pham dung chung, tam goi la `ItemOperationArbiter`. Tai mot thoi diem, moi nhan vat chi duoc co mot workflow thay doi tui/trang bi dang chay:

- che tao;
- mua nguyen lieu;
- giao dich;
- sua trang bi;
- ghep Huyen Tinh;
- tach Huyen Tinh;
- cuong hoa;
- rut/chuyen cuong hoa;
- tu dong mac trang bi.

Neu khong co arbiter, `Equipper` hien tai co the mac mon do moi trong khi workflow dang can giu ca do cu va do moi trong tui, hoac giao dich/craft co the lam thay doi toa do cua item dang duoc dung boi workflow khac.

Nguyen tac chung:

- Moi lenh tac dong item phai tra lai item theo `ID` ngay truoc luc gui, khong dung toa do da cache.
- Moi workflow chi thanh cong sau khi packet dong bo inventory/state xac nhan hau dieu kien.
- Retry phai reconcile state truoc, khong gia dinh timeout dong nghia voi server chua xu ly.
- Khong co API xin vat pham, bac, tinh luc, hoat luc hoac cap nghe tuy y.
- Moi yeu cau server phai typed, allowlist, idempotent va co receipt.
- Khong duoc xin du. Luon su dung tai nguyen dang co truoc, server chi cap dung phan thieu da tu xac minh.

## 3. Khoang trong cua `bot-platform`

### 3.1. Inventory

`bot-platform/bot-runtime/gsitem/inventory.go` hien chi giu:

- item ID;
- room, X, Y;
- template G/D/P/L;
- count.

Parser `KITEM_SYNC` hien dung o offset count `78..79`. Phase 5 can parse them:

| Truong | Offset | Cach doc |
| --- | ---: | --- |
| `GenInfo[12]` | `25..72` | 12 so nguyen 32-bit |
| Version | `73` | `u8` |
| Random magic | `80..85` | 6 byte |
| Enhance raw | `86` | `u8` |
| Packed flags | `87..90` | `u32` |
| `EnhanceTimes` | - | `EnhanceRaw & 0x3f` |
| `Strengthen` | - | `EnhanceRaw >> 6` |
| `Series` | - | `flags & 7` |
| `Bound` | - | `(flags >> 3) & 1` |
| `MaxDurability` | - | `(flags >> 4) & 0x3ff` |
| `CurDurability` | - | `(flags >> 14) & 0x3ff` |

Nguon layout:

- `old_src/gameworld/include/protocol/kprotocol.h`, `KITEM_SYNC`;
- `old_src/gameworld/coregroup/include/kitem.h`, packed item fields.

Can parse them `s2c_itemcountsync = 164`, 7 byte:

```text
[0]      protocol = 164
[1..4]   itemID u32 LE
[5..6]   count u16 LE
```

Neu bo qua packet 164, bot co the giu count cu sau khi craft, split, consume Kim Te, consume bua hoac ghep Huyen Tinh.

### 3.2. Trang thai nhan vat

`CURPLAYER_SYNC` da mang hai gia tri nhung `gschar.State` chua luu:

| Gia tri | Offset |
| --- | ---: |
| Hoat luc, `dwGatherPoint` | `25..28` |
| Tinh luc, `dwMakePoint` | `29..32` |

Can doc them cac packet dong bo rieng:

| Opcode | Noi dung | Kich thuoc |
| ---: | --- | ---: |
| `196` | hoat luc hien tai | 5 |
| `197` | tinh luc hien tai | 5 |
| `198` | hoat luc hien tai/toi da | 9 |
| `199` | tinh luc hien tai/toi da | 9 |

Bac khoa nam trong task `TASKVALUE_BINDMONEY = MAKELONG(1, 2033)`, tuong duong Lua `GetTask(2033, 1)`. Runtime task ID la `0x07F10001` / `133234689`, bytes LE `01 00 F1 07`. Bot can track:

| Opcode | Noi dung | Kich thuoc |
| ---: | --- | ---: |
| `163` | mot task value: task ID + value | 9 |
| `178` | toi da 80 cap task ID/value luc login | 641 |

Packet `163` co layout `[163][taskID:u32 LE][value:i32 LE]`, trong do value la so du tuyet doi moi. Packet `178` la `[178] + 80 * {taskID:i32, value:i32}` va client dung khi gap task ID `0`.

Khi task `(2033,1)` thay doi, client nhan sync task va phat event cap nhat bind money. API server active co `GetBindMoney`, `AddBindMoney`, `CostBindMoney`. `s2c_syncmoney = 100` khong mang bac khoa.

### 3.3. Cau hinh

Bot dang doc env qua `configuredInt`, `configuredBool` trong `bot-platform/tools/loginprobe/config.go`. Phase 5 dung cung pattern nay.

Moc nap cho chuyen cuong hoa phai nam ngoai source:

```env
BOT_ENHANCE_TRANSFER_RECHARGE_THRESHOLD=5000
```

Gia tri la don vi **van dong**, khong phai so dong tho. Mac dinh la `5000`.

Khong duoc:

- hard-code `5000` trong Go;
- gui threshold trong packet client de server tin theo;
- cong hoac sua task nap de lam nhan vat du dieu kien.

Server active hien van hard-code `5000` trong `RutCuongHoa.lua`. Khi trien khai, phai cho Lua doc cung mot policy server-side duoc sinh/mirror tu env khi deploy. Neu chi doi env phia Go ma khong doi policy phia server, hai ben se bi lech moc.

## 4. Ma tran protocol Phase 5

| Chuc nang | Huong | Opcode | Layout/chuc nang chinh |
| --- | --- | ---: | --- |
| Mo NPC | C2S | `106` | 13 byte, NPC live ID |
| Chon menu script | C2S | `95` | 17 byte, select index/type/params |
| UI script | S2C | `103` | length-prefixed; dialog, item gift, enhance |
| Dung item | C2S | `89` | 4 byte `[89, room, x, y]` |
| Ket qua dung item | S2C | `140` | 6 byte, item ID + result |
| Nem item | C2S | `94` | 5 byte, item ID; chi tha item ra dat, khong phai destroy |
| Mua item | C2S | `93` | 4 byte `[93, buyIndex, count:u16]` |
| Sua item | C2S | `118` | 12 byte, equip ID + repair type + Kim Te ID |
| Cuong hoa/tach | C2S | `125` | length-prefixed `c2s_applyenhance` |
| Split stack | C2S | `129` | 9 byte, item ID + split count |
| Submit ItemGift | C2S | `133` | `5 + 8*N` byte |
| Do ben thay doi | S2C | `153` | 9 byte |
| Ket qua cuong hoa | S2C | `159` | `s2c_enhance_result` |
| Chuan bi sua | S2C | `162` | 5 byte |
| Count item thay doi | S2C | `164` | 7 byte |
| Mot task value | S2C | `163` | 9 byte; dung track bac khoa `(2033,1)` |
| Tat ca task value | S2C | `178` | 641 byte luc login |
| Lam recipe | C2S | `170` | 5 byte |
| Giao dich | C2S | `172` | family protocol, co sub-opcode |
| Hoat/tinh luc | S2C | `196..199` | current hoac current/max |
| Giao dich | S2C | `207` | family protocol, co sub-opcode |
| Life skill | S2C | `213` | length-prefixed, sub-opcode |

`UI_ITEMGIFT = 14`, `UI_ENHANCE = 15` trong client cu.

## 5. Che do qua giao dien F8

F8 chi la giao dien client. Bot khong can mo cua so F8; bot chon recipe va gui protocol dung nhu client.

### 5.1. Packet lam recipe

`c2s_dorecipe = 170`, tong 5 byte:

```text
[0]      170
[1..2]   recipeId u16 LE
[3..4]   0
```

`s2c_lifeskill_extend = 213` la family packet length-prefixed. Cac sub can xu ly:

| Sub | Y nghia | Kich thuoc toi thieu |
| ---: | --- | ---: |
| `0` | them life skill | 17 |
| `2` | set level life skill | 13 |
| `4` | them recipe | 9 |
| `6` | ket qua san xuat | 13 |

### 5.2. Chon recipe dung

Planner phai join ba nguon active:

1. `setting/lifeskill/recipe.txt` de lay recipe, skill level, chi phi tinh/hoat luc, nguyen lieu va san pham.
2. Template san pham de xac dinh mon trang bi tao ra.
3. Bang requirement trang bi ma `gsequip` dang dung de kiem tra cap, gioi tinh, phai, he phai va ngu hanh.

Thu tu chon:

1. Chi lay recipe tao trang bi hop le voi phai/he/ngu hanh cua nhan vat.
2. Cap yeu cau cua trang bi khong vuot cap nhan vat.
3. Uu tien cap trang bi cao nhat trong nhom hop le.
4. Neu co nhieu recipe cung cap, dung tie-break on dinh theo recipe ID.

Khong duoc craft mon co cap cao hon nhan vat de cat kho cho sau nay neu nghiep vu khong yeu cau.

### 5.3. Thieu cap che tao

Neu life skill hien tai chua dat `recipe.SkillLevel`, bot gui yeu cau typed `LIFESKILL_LEVEL` cho server. Request chi mang `recipeId`, khong mang cap muon xin.

Server phai:

- nap recipe active;
- suy ra dung life skill cua recipe;
- doc `recipe.SkillLevel`;
- chi tang neu cap hien tai thap hon muc do;
- tra receipt chua old/new skill level va recipe ID;
- khong cho phep nang vuot muc recipe;
- khong mo API nang max 120 hoac cap tuy y.

API Lua/C++ lien quan da co:

- `SaveAddLifeSkill` trong `old_src/gameworld/coregroup/api/kluaplayer.cpp`;
- `SaveLifeSkillLevel` trong cung file.

### 5.4. Mua nguyen lieu

`c2s_playerbuyitem = 93` chi co hieu luc sau khi bot mo dung shop va server da set `m_BuyInfo`. Khong duoc gui buy index doan truoc.

Can package `gsshop` de luu:

- NPC/shop dang mo;
- catalog buy index -> template/gia;
- so luong can mua theo recipe;
- inventory delta sau mua.

Khi thieu bac mua nguyen lieu, typed request `CRAFT_PURCHASE_CASH` chi mang recipe ID va snapshot nguyen lieu. Server tu tinh ngan sach con thieu tu recipe/shop active va chi nang bac toi dung target can thiet. Khong mo lai API `CASH` tuy y.

### 5.5. FSM de xuat

```text
SelectRecipe
  -> EnsureLifeSkill
  -> EnsureDailyResource
  -> EnsureMaterials
  -> EnsurePurchaseCash
  -> OpenShop/Buy
  -> SendDoRecipe
  -> WaitLifeSkillResult
  -> ReconcileInventoryAndResource
```

Moi lan craft phai xac nhan:

- tinh luc/hoat luc giam dung;
- nguyen lieu giam dung;
- output xuat hien hoac packet sub `6` bao ket qua;
- neu mat ket noi, reconcile ca ba truoc khi retry.

## 6. Che So

### 6.1. Template active

| Vat pham | G/D/P/L |
| --- | --- |
| Ngu Hanh Hon Thach | `18/1/205/1` |
| Vo so than bi | `22/1/61/1` |
| Vo so vang | `18/1/325/1` |
| Ruong vo so than bi | `18/1/337/1` |
| Ruong vo so vang | `18/1/338/1` |
| Ruong Vo So Vang Tinh Che | `18/1/1339/2` |

`18/1/244/1..2` la ruong Hon Thach, khong phai vien Ngu Hanh Hon Thach. `18/1/324/1` la Bach Bao Ruong thuong, khong thuoc whitelist so.

### 6.2. Recipe active

| Recipe ID | Dau vao | Tai nguyen | Dau ra |
| --- | --- | --- | --- |
| `1557..1561` | 1 NHHT khong khoa | 100 hoat luc | Vo so than bi |
| `1562..1566` | 2 vo so than bi khong khoa | 225 tinh luc | Vo so vang |
| `1577..1581` | 200 NHHT khong khoa | 20.000 hoat luc | Ruong so than bi |
| `1582..1586` | 1 ruong so than bi | 22.500 tinh luc | Ruong so vang |

Trong `lifeskill.lua`, `StuffBind = 2` nghia la nguyen lieu bat buoc khong khoa:

- `0`: chap nhan ca hai;
- `1`: khoa;
- `2`: khong khoa.

Bot phai kiem `Bound == false` truoc khi chon NHHT/vo so lam nguyen lieu. Khong duoc chi dem theo template.

## 7. Giao dich toan bo so cho doi truong

### 7.1. Whitelist

Thanh vien chi chuyen cac stack `Bound == false` thuoc whitelist:

- `22/1/61/1`;
- `18/1/325/1`;
- `18/1/337/1`;
- `18/1/338/1`;
- `18/1/1339/2`.

Khong chuyen NHHT va khong chuyen cac ruong thuong khac.

### 7.2. Family protocol

Header chung:

```text
[protocol:u8][length:u16 LE][sub:u8]
```

C2S `172`:

| Sub | Y nghia | Kich thuoc |
| ---: | --- | ---: |
| `1` | request | 9 |
| `2` | response | 9 |
| `3` | lock | `13 + 5*N` |
| `4` | confirm | 8 |
| `5` | end | 4 |

S2C `207` dung sub `1..6` cho request, response, trading, lock, confirm va end.

Trade room co kich thuoc `3x5`, toi da 15 stack moi batch. Hai ben phai lock va cho it nhat 5 giay truoc confirm.

Checksum khong duoc rut gon theo template. Phai port dung thuat toan trong `old_src/gameworld/coregroup/logic/kplayertrade.cpp`, bao gom:

- server checksum cua offer;
- item runtime ID cua phia doi tac;
- tien giao dich;
- hai NPC/live entity ID.

### 7.3. FSM thanh vien

```text
ResolveLeader
  -> BuildBatch(max 15)
  -> RequestTrade
  -> WaitAcceptAndTrading
  -> LockOffer(money=0, coin=0)
  -> ValidatePeerLock
  -> WaitAtLeast5Seconds
  -> ConfirmChecksum
  -> WaitEndSuccess
  -> ReconcileInventory
  -> NextBatch
```

Chi xoa batch khoi pending khi ca hai dieu kien dung:

- S2C end bao thanh cong;
- inventory xac nhan item da roi tui thanh vien.

### 7.4. FSM doi truong

Doi truong chi accept khi:

- requester nam trong roster PT cau hinh;
- requester dang o cung PT hien tai;
- requester resolve duoc sang live entity;
- offer chi co item dung whitelist, khong khoa;
- money va coin bang 0.

## 8. Mot lan tai nguyen moi ngay cho moi PT

Yeu cau nghiep vu: mot ngay, trong mot PT chi xin mot lan. Moi nhan vat trong PT nhan dung:

- 22.500 hoat luc;
- 22.500 tinh luc.

Chi doi truong gui typed request `PARTY_DAILY_RESOURCE` cho toan roster. Khong cho tung thanh vien gui request rieng.

Khoa ledger ben vung:

```text
serverID + localDate(Asia/Bangkok) + TeamNumber
```

Khong dung runtime TeamID lam khoa chinh vi no thay doi khi lap lai PT hoac restart.

Server phai xac minh:

- requester la doi truong;
- roster cau hinh day du;
- moi thanh vien dang online va thuc su trong cung team;
- chua co ledger thanh cong cho khoa ngay/PT;
- moi member khong da nhan qua PT khac trong cung ngay, hoac reject roster xoay vong theo policy.

Xu ly idempotent:

1. Snapshot baseline tinh/hoat luc cua tung thanh vien.
2. Luu target tuyet doi `baseline + 22500` cho tung loai.
3. Ap `max(0, target - current)`.
4. Commit receipt va ledger.
5. Retry tra receipt cu, khong top-up lai phan tai nguyen da tieu sau lan nhan dau.

Queue/in-memory cooldown khong du de dam bao quy tac mot lan/ngay; ledger phai nam server-side va dung chung giua cac GameServer process.

## 9. Da Luyen Dai Su tren server active

NPC template `3574`, class `yeliandashi`.

Bon option dau cua menu active, zero-based o client:

| Index | Option |
| ---: | --- |
| `0` | Chuyen cuong hoa trang bi |
| `1` | Cuong hoa trang bi |
| `2` | Ghep Huyen Tinh custom |
| `3` | Tach Huyen Tinh |

Nguon: `D:\Soucre\dev_kiemthe\Sever\Gameserver\script\npc\yeliandashi.lua`.

Khong dung menu archive `0/1/2 = enhance/peel/compose`. Khi trien khai nen match text da bo color tag, sau do moi fallback sang index da capture.

## 10. Cuong hoa trang bi duoi +12

Quy trinh mo UI:

1. Den NPC Da Luyen Dai Su.
2. Chon option `Cuong hoa trang bi`.
3. Chon loai bac.
4. Cho `UI_ENHANCE = 15`.
5. Lap packet `c2s_applyenhance = 125` mode enhance.

Payload:

```text
Tong do dai: 11 + 4*N

[0]       125
[1..2]    protocol length
[3]       mode = 1
[4..7]    equipID u32
[8]       moneyType
[9]       crystalCount
[10]      param = 100
[11..]    N crystal item IDs u32
```

Toi da 16 Huyen Tinh trong mot lan.

Server active chi chan khi ti le qua thap; nghiep vu bot bat buoc **100%**. Planner phai co hard guard:

- dung chinh xac multiset cap/count trong ma tran canonical o muc 10.1;
- khong chen them Huyen Tinh ngoai row;
- khong qua 16 runtime ID;
- khong trung ID;
- dung inventory sync moi nhat.

### 10.1. Ma tran 100% do nghiep vu cung cap

Hang `+N` la nguyen lieu de nang tu `+(N-1)` len `+N`.

#### Vu khi - detail `1,2`

| Moc dich | Huyen Tinh bat buoc |
| ---: | --- |
| `+1` | 1 vien cap 5 |
| `+2` | 1 vien cap 5 |
| `+3` | 1 vien cap 5 |
| `+4` | 3 vien cap 5 |
| `+5` | 1 vien cap 6 |
| `+6` | 1 vien cap 6 + 2 vien cap 5 |
| `+7` | 3 vien cap 6 |
| `+8` | 1 vien cap 8 |
| `+9` | 1 vien cap 8 + 1 vien cap 7 |
| `+10` | 2 vien cap 8 |
| `+11` | 1 vien cap 9 + 1 vien cap 6 |
| `+12` | 1 vien cap 10 + 1 vien cap 8 + 3 vien cap 7 |

#### Mu, ao, lung, tay, giay - detail `3,7,8,9,10`

| Moc dich | Huyen Tinh bat buoc |
| ---: | --- |
| `+1..+5` | moi cap 1 vien cap 5 |
| `+6` | 1 vien cap 5 + 2 vien cap 4 |
| `+7` | 3 vien cap 5 |
| `+8` | 1 vien cap 7 |
| `+9` | 1 vien cap 7 + 1 vien cap 5 + 1 vien cap 4 |
| `+10` | 1 vien cap 7 + 3 vien cap 6 |
| `+11` | 1 vien cap 8 |
| `+12` | 1 vien cap 9 + 1 vien cap 6 |

#### Lien, nhan, boi, phu - detail `4,5,6,11`

| Moc dich | Huyen Tinh bat buoc |
| ---: | --- |
| `+1..+4` | moi cap 1 vien cap 5 |
| `+5` | 1 vien cap 5 + 1 vien cap 4 |
| `+6` | 2 vien cap 5 + 1 vien cap 4 |
| `+7` | 1 vien cap 6 + 1 vien cap 5 |
| `+8` | 1 vien cap 5 + 1 vien cap 6 + 1 vien cap 7 |
| `+9` | 1 vien cap 7 + 2 vien cap 6 + 1 vien cap 5 + 1 vien cap 4 |
| `+10` | 2 vien cap 7 + 2 vien cap 6 |
| `+11` | 1 vien cap 8 + 1 vien cap 7 + 2 vien cap 6 |
| `+12` | 1 vien cap 9 + 2 vien cap 8 |

Planner khong can tim subset xap xi neu ma tran da co row. No phai tao dung multiset cap/count trong row, sau do hard-guard packet van ra 100%. So vien lon nhat trong mot row la 6, nam trong gioi han 16 item ID.

Neu Huyen Tinh nam trong stack, split dung so vien truoc khi dua item ID vao packet.

### 10.2. Doi Huyen Tinh truc tiep qua server

Luong doi nay **khong qua Da Luyen Dai Su**. Bot goi thang server bridge cung kieu voi luong xin Can Khon Phu.

Quy tac mot cap lien ke:

```text
3 vien cap L     -> 1 vien cap L+1
1 vien cap L+1   -> 3 vien cap L
```

Vi du:

- xoa 3 vien cap 4, nhan 1 vien cap 5;
- xoa 3 vien cap 5, nhan 1 vien cap 6;
- xoa 1 vien cap 6, nhan 3 vien cap 5.

Voi `L >= 4`, co the quy ve don vi cap 4:

```text
value(level L) = 3^(L-4)
```

Planner chi doi khi can dap ung row cuong hoa ke tiep. Uu tien:

1. Dung dung cap Huyen Tinh dang co.
2. Doi tu cap gan nhat de it thao tac va it so du.
3. Neu phai ha cap, giu phan du trong inventory, khong xin them de bu cho phan du.
4. Neu tong gia tri hien co van thieu, moi xin admin dung deficit.

Khong dung `c2s_playerthrowawayitem = 94` de "xoa": packet nay tha item thanh object tren mat dat va co the nhat lai. Cach an toan la bot tao typed request `CRYSTAL_EXCHANGE` voi cap/so luong dau vao va dau ra lien ke; Lua bridge atomic:

1. Kiem inventory Huyen Tinh khoa dung template `18/1/114/level`.
2. Consume dung 3 hoac 1 vien dau vao theo yeu cau bot.
3. Add dung 1 hoac 3 vien dau ra.
4. Ghi receipt before/after.
5. Bot doi item count/remove/sync xac nhan.

Nhu vay bot la ben tu quyet dinh va khoi tao viec xoa/doi, nhung server thuc hien consume atomic; khong can NPC va khong co cua so Da Luyen.

Request chi cho phep doi **mot cap lien ke** moi operation. Khong cho request "cap bat ky -> cap bat ky" hoac count tuy y.

### 10.3. Bac khoa tu server

Bot tu xin dung phan bac khoa thieu cho operation forge dang chay. Them typed request `FORGE_BOUND_CASH`.

Request khong mang so bac muon cong. No mang context:

- role;
- operation: enhance hoac compose;
- equip ID + target enhance, hoac target crystal level + output count;
- inventory/material snapshot hash.

Server tu tinh phi active, doc `GetBindMoney()`, va chi `AddBindMoney(max(0, required-current))`. Truoc khi add phai kiem `current + delta <= GetMaxCarryMoney()`.

Lua `AddBindMoney` khong tra ket qua tin cay cho caller. Bridge phai snapshot `before`, goi add, doc lai `after`, va chi ghi success khi `after-before == delta`. Bot cho packet `163` task ID `0x07F10001` dat target tuyet doi; sau reconnect doc lai packet batch `178`.

Receipt luu required/current/delta/new balance.

Khong mo generic `BIND_MONEY` grant va khong nang balance len mot moc tron tuy y.

Client khong the tu set task bac khoa: task `(2033,1)` co `CLIENT_FLAG=0`, nen generic `c2s_setplayertaskvalue` bi server tu choi cho task nay. Grant bat buoc di qua bridge noi bo server.

Neu inventory hien co khong dat 100%, typed request `ENHANCE_CRYSTAL_DEFICIT` chi xin Huyen Tinh khoa `18/1/114/level` dung phan thieu. Server phai tu tinh deficit dua tren equip, muc cuong hoa ke tiep va Huyen Tinh bot dang co. Khong chap nhan request mang count tuy y.

## 11. Ghep Huyen Tinh

Day la chuc nang ghep trong game theo yeu cau khao sat ban dau, tach biet voi `CRYSTAL_EXCHANGE` truc tiep o muc 10.2.

Server active khong dung generic enhance mode 3. Option menu `Ghep Huyen Tinh` mo `UI_ITEMGIFT = 14` va xu ly bang script:

`D:\Soucre\dev_kiemthe\Sever\Gameserver\script\iDoctor\npc\DaLuyenDaiSu\GhepHTBacKhoa.lua`.

Submit qua `c2s_submitgift = 133`:

```text
Tong do dai: 5 + 8*N

[0]       133
[1..2]    protocol length
[3]       option = 1
[4]       count
Moi item: [itemID:u32][giftX:u16][giftY:u16]
```

Neu stack lon hon so vien can dung, split truoc:

```text
c2s_splititem = 129
[129][itemID:u32][splitCount:u32]
```

Ty le active:

- cap 1 -> 2: 4 vien;
- cap 2 -> 3: 4 vien;
- cap 3 -> 4: 4 vien;
- cap 4 tro len: 3 vien.

Output luon la Huyen Tinh khoa `18/1/114/targetLevel`.

Phi bac khoa cho moi output:

| Cap dich | Bac khoa |
| ---: | ---: |
| 2 | 30 |
| 3 | 108 |
| 4 | 389 |
| 5 | 1.400 |
| 6 | 5.039 |
| 7 | 18.140 |
| 8 | 65.304 |
| 9 | 235.093 |
| 10 | 846.333 |
| 11 | 3.046.799 |
| 12 | 10.969.729 |

Bot hien chua track bac khoa. Can parse task `(2033,1)` va dung `FORGE_BOUND_CASH` xin dung deficit truoc khi bat tu dong ghep.

## 12. Tach Huyen Tinh

Tach dung `c2s_applyenhance = 125`, mode peel `2`.

Hau qua nghiep vu:

- trang bi ve `+0`;
- nhan Huyen Tinh khoa;
- gia tri thu hoi xap xi 80% gia tri da cuong hoa.

Quy tac Phase 5: chi tach khi do cu **duoi +12**.

Client cu gui packet peel 10 byte trong khi server co duong doc `byParam` o offset 10. Can capture mot phien client that truoc khi dong builder; khong nen tu suy byte thieu.

## 13. Doi trang bi cap cao hon

Chi xu ly khi item moi den tu mot trong hai nguon:

- bot vua che tao thanh cong;
- server phat san.

Khong co typed request xin trang bi. Neu khong craft ra va server khong phat, bot khong duoc xin.

Truoc khi thay do, `GearUpgradeFSM` phai reserve ca slot, item cu va item moi trong `ItemOperationArbiter`, ngan `Equipper` tu dong doi do.

### 13.1. Do cu duoi +12

```text
ReserveSlot
  -> MoveOldEquipToBag
  -> PeelOldEquip
  -> WaitOldEnhance=0AndCrystalsArrive
  -> EquipNewItem
  -> Plan100PercentEnhance
  -> RequestExactCrystalDeficitIfNeeded
  -> EnhanceOneLevelAtATimeAt100Percent
  -> StopWhenNewEnhanceEqualsOldEnhance
  -> ReleaseSlot
```

Bat buoc:

- moi nhip cuong hoa dung 100%;
- dung Huyen Tinh hien co truoc;
- chi xin dung deficit con thieu;
- khong cuong hoa vuot muc cu cua do cu;
- khong xin du de cat kho.

### 13.2. Do cu tu +12 tro len: rut/chuyen cuong hoa

Server active goi menu la "Chuyen cuong hoa", nhung implementation thuc te la hai giai do:

1. Rut muc cuong hoa cua do cu thanh bua, sau do xoa do cu.
2. Dung bua va submit do moi de regenerate do moi dung muc cuong hoa; do moi bi khoa.

Khong phai mot packet chuyen truc tiep tu item A sang item B.

#### Dieu kien server active

Nguon: `D:\Soucre\dev_kiemthe\Sever\Gameserver\script\iDoctor\BuaCuongHoa\RutCuongHoa.lua`.

- Can it nhat 3 o tui trong trong workflow con; NPC Da Luyen con kiem 6 o trong truoc do.
- Ruong/tai khoan phai duoc mo khoa.
- Gia tri tich luy nap/rut nam o task `(3028, 1)`.
- Menu chan neu task nho hon `5000`.
- Thong bao server xac nhan don vi la `5000 van dong`.
- Moi lan chi nhan mot item.
- Item phai la equip genre `1`, `2` hoac `4`.
- Bot phai pre-validate muc cuong hoa numeric trong khoang bua active `12..16`.
- Luot rut duoc dem rieng theo nhom/slot bang task `3121..3130`.

Tai moc `5000..7999`, server tinh 2 luot rut cho moi nhom slot. Day la quota cua script active, khong phai quota do bot tu dat.

Khong tim thay logic reset task `3121..3130` trong source active, vi vay phai coi quota nay la persistent/lifetime cho den khi server bo sung reset ro rang. Khong duoc tu reset theo ngay.

#### Bua duoc tao

| Nhom do | Detail | Template bua |
| --- | --- | --- |
| Vu khi | `1,2` | `18/1/20400/enhanceLevel` |
| Phong cu | `3,7,8,9,10` | `18/1/20401/enhanceLevel` |
| Trang suc | `4,5,6,11` | `18/1/20402/enhanceLevel` |

Setting active chi dinh nghia bua cap `12..16` trong `setting/item/001/other/scriptitem.txt`.

GameServer nap de quy toan bo `script` sau `preload.lua`, nen `RutCuongHoa.lua` va 15 file class bua duoc load du khong co `DoScript` truc tiep. Mapping class nam trong cac dong `1760..1774` cua `scriptitem.txt`.

Dieu kien ap bua active khong dong nhat giua cac nhom:

| Bua | Vu khi | Phong cu | Trang suc |
| --- | --- | --- | --- |
| `+12` | level `>=7`, genre `2/4` | level `>=7`, genre `1/2/4` | level `>=7`, genre `1/2/4` |
| `+13` | level `>=9`, genre `2/4` | thuc te level `>=10` | dieu kien Lua long bat thuong; tam block automation |
| `+14` | level `>=9`, genre `2/4` | thuc te level `>=10` | level `>=10` |
| `+15/+16` | level `>=10`, genre `2/4` | level `>=10` va refine `>=1` | level `>=10` va refine `>=1` |

Co mismatch nghiem trong: rut chap nhan genre `1/2/4` cho detail vu khi `1/2`, nhung script ap bua vu khi chi chap nhan genre `2/4`. Bot phai block genre `1` detail `1/2` cho den khi Lua duoc sua.

Khi dung bua:

1. Gui `c2s_playeruseitem = 89` theo vi tri bua.
2. Cho `s2c_useitem_result = 140` success; ACK nay chi xac nhan `OnUse` da duoc goi, chua xac nhan bua da ap.
3. Cho `UI_ITEMGIFT = 14`.
4. Submit duy nhat item moi qua opcode `133`, option `1`, tong 13 byte.
5. Lua kiem nhom item va dieu kien level/refine theo bang tren.
6. Lua goi `Regenerate(..., nEnhanceMax, ...)`.
7. Lua consume mot bua va bind item moi.

`Regenerate` giu nguyen runtime item ID va vi tri cua do moi. ACK ap bua can cho `s2c_syncitem = 98` cua **cung item ID** voi enhance moi, dong thoi bua giam count hoac bi remove. Khong cho `removeitem` cua do moi vi server regenerate in-place.

Nguon script ap bua:

- `script/iDoctor/BuaCuongHoa/vukhi12.lua` va cac cap `13..16`;
- `script/iDoctor/BuaCuongHoa/phongcu12.lua` va cac cap `13..16`;
- `script/iDoctor/BuaCuongHoa/trangsuc12.lua` va cac cap `13..16`.

#### FSM de xuat

```text
ReserveSlotAndItems
  -> QueryTransferStatus
  -> CheckRechargeAgainstEnvThreshold
  -> CheckCategoryQuotaAndBagSpace
  -> MoveOldEquipToBag
  -> OpenDaLuyenAndSelectTransferByText
  -> SelectRutCuongHoa
  -> WaitItemGift
  -> SubmitOldItem
  -> WaitOldRemovedAndExactScrollAppears
  -> UseScroll
  -> WaitUseResultAndItemGift
  -> SubmitNewItem
  -> WaitSameTargetIDSyncedAndScrollConsumed
  -> EquipNewItem
  -> ReleaseSlot
```

Hau dieu kien thanh cong:

- old item khong con;
- bua khong con;
- new item giu cung runtime ID va co `EnhanceTimes` dung bang muc cu;
- new item dung slot/requirement va da `Bound = true` theo script active;
- sau do moi cho `Equipper` tiep tuc.

Khong du moc nap:

- giu do cu;
- khong mac do moi;
- khong tach do cu;
- log trang thai blocked kem current/threshold;
- khong xin server sua task nap.

Can them typed server query `ENHANCE_TRANSFER_STATUS`, khong phai grant. Receipt can co:

- task nap hien tai `(3028,1)`;
- threshold policy server dang dung;
- nhom slot cua item cu;
- quota tong va quota da dung cua nhom;
- ket qua eligible/blocked.

Threshold phia bot lay tu `BOT_ENHANCE_TRANSFER_RECHARGE_THRESHOLD`. Server van la ben quyet dinh cuoi cung.

#### Recovery bat buoc

Workflow nay xoa do cu truoc khi ap bua, nen can journal ben vung theo role + slot:

- `OLD_PRESENT`: chua rut;
- `SCROLL_PRESENT`: do cu da mat, bua dang trong tui;
- `TARGET_ENHANCED`: bua da dung, do moi da nhan muc;
- `TARGET_EQUIPPED`: hoan tat.

Sau restart/mat ket noi, bot scan inventory va tiep tuc tu state thuc te. Khong bao gio rut lan hai neu bua cu van con.

#### Rui ro trong Lua active can sua truoc production

`RutCuongHoa.lua` hien co cac diem khong an toan:

- so sanh `nEnhTimes` sau khi doi thanh string, co nguy co so sanh tu dien thay vi so;
- khoang nap `25000..39999` roi vao 0 luot;
- ham rut va ham kiem tra luot khong dong nhat moc `120000/150000`;
- quota task `3121..3130` khong co logic reset trong source active;
- detail ngoai `1..11` chi hien message nhung van roi xuong `DelItem`, co the xoa do ma khong cap bua;
- rut co the nhan genre vu khi ma script ap bua khong nhan lai;
- cap bua va tang counter truoc khi `DelItem`, co nguy co trang thai nua chung neu xoa that bai;
- khong kiem tra ket qua `AddItem` truoc khi xoa do cu;
- dieu kien level/refine giua 15 file bua khong dong nhat, rieng bua trang suc `+13` co bieu thuc logic long bat thuong;
- script ap bua bo qua ket qua tra ve cua `Regenerate` roi van consume bua;
- setting chi co bua `12..16`; neu game co item tren `+16` thi duong active chua an toan.

Khong nen bat bot tu dong dung workflow nay cho den khi cac diem tren duoc sua hoac co capture/test server xac nhan hanh vi mong muon.

## 14. Sua toan bo trang bi bang Kim Te

Template Kim Te active: `18/1/2/level`, level `1..5`.

FSM:

```text
ScanAllEquip
  -> PickDamagedItem
  -> EnsureKimTe
  -> UseKimTe
  -> WaitPrepareRepair
  -> SendRepair
  -> WaitDurabilityChange
  -> ReconcileKimTePointsAndEquip
  -> NextDamagedItem
```

Mot item can sua khi:

- `CurDurability < MaxDurability`; hoac
- `MaxDurability < Item.DUR_MAX`.

Packet:

1. Dung Kim Te: `[89, room, x, y]`.
2. Nhan `s2c_prepare_itemrepair = 162`, 5 byte.
3. Gui `c2s_repairitem = 118`, 12 byte:

```text
[0]       118
[1..2]    protocol length = 11
[3..6]    equipID u32
[7]       repair type = 3
[8..11]   KimTe itemID u32
```

4. Nhan `s2c_itemdurabilitychange = 153`, 9 byte.

Can giu `GenInfo[0]` cua Kim Te de biet diem sua con lai. Typed request `REPAIR_KIMTE` chi xin mot vien nho nhat co the tiep tuc/sua du phan thieu. Dung het diem cua vien dang co truoc khi xin vien tiep theo.

## 15. Mo rong server bridge/grant queue

`grantqueue` hien chi co:

- `ITEM`, count `1..5`;
- `CASH`, target `500000` hoac `3000000`.

Phase 5 khong nen mo rong `ITEM/CASH` thanh gia tri tuy y. Them operation nghiep vu rieng:

| Operation | Request toi thieu | Server tu xac minh |
| --- | --- | --- |
| `LIFESKILL_LEVEL` | role, recipe ID | skill va level bat buoc cua recipe |
| `PARTY_DAILY_RESOURCE` | leader, server ID, TeamNumber, local date, roster hash | leader, roster, team, ledger va 22.500/22.500 |
| `CRAFT_PURCHASE_CASH` | role, recipe ID | shop/material active va ngan sach thieu |
| `REPAIR_KIMTE` | role, durability snapshot/request ID | item hong va vien Kim Te nho nhat can thiet |
| `ENHANCE_CRYSTAL_DEFICIT` | role, equip ID, target enhance | inventory HT, gia tri 100% va deficit thuc |
| `CRYSTAL_EXCHANGE` | role, from level/count, to level/count, inventory hash | chi phep `3 L -> 1 L+1` hoac `1 L+1 -> 3 L`, consume/add atomic |
| `FORGE_BOUND_CASH` | role, forge operation context | phi active va bind-money deficit thuc |

Them query co receipt, khong cap tai nguyen:

| Query | Muc dich |
| --- | --- |
| `ENHANCE_TRANSFER_STATUS` | doc task nap, threshold server va quota rut theo nhom slot |

Moi operation can:

- version schema;
- request ID duy nhat;
- roster/session heartbeat;
- max age;
- allowlist;
- receipt append ben vung;
- idempotency qua restart va nhieu GameServer;
- ket qua `accepted`, `applied`, `rejected` hoac `already_done`;
- snapshot before/after du de audit.

## 16. Packages va behaviors de xuat

Packages runtime:

- mo rong `gsitem`;
- `gstask` de track task sync, dac biet bac khoa `(2033,1)`;
- `gslifeskill`;
- `gsshop`;
- `gstrade`;
- `gsenhance`;
- `gsgift`;
- `gsrepair`.

Behaviors/FSM:

- `CrafterFSM`;
- `ShellTransferFSM`;
- `RepairFSM`;
- `CrystalComposeFSM`;
- `CrystalExchangeFSM`;
- `GearUpgradeFSM`;
- `ItemOperationArbiter`.

`GearUpgradeFSM` la owner duy nhat cua quyet dinh doi trang bi cap cao:

```text
old.EnhanceTimes < 12  -> peel + enhance lai 100%
old.EnhanceTimes >= 12 -> rut/chuyen cuong hoa bang bua
```

`Equipper` chi duoc tu mac khi slot khong bi reserve va khong co item moi dang cho `GearUpgradeFSM` xu ly.

## 17. Ke hoach trien khai

### P5.1 - Nen state va packet

- Mo rong `gsitem.Item` va parser `KITEM_SYNC`.
- Parse item count sync, resource sync, durability sync.
- Them golden tests byte-level cho opcode 89, 93, 118, 125, 129, 133, 170, 172/207.

### P5.2 - Arbiter va journal

- Slot/item reservation.
- Global inventory-operation lock theo role.
- Durable journal cho trade, repair, craft va gear upgrade.
- Reconcile sau reconnect/restart.

### P5.3 - Craft va daily resource

- Loader recipe/shop/equipment requirement.
- Recipe planner dung phai/he/ngu hanh/cap.
- Typed life-skill/cash/daily-resource bridge.
- Che do va che so.

### P5.4 - Trade

- Port family protocol va checksum.
- FSM member/leader.
- Batch 15 stack, wait 5 giay, inventory confirmation.

### P5.5 - Da Luyen va repair

- Enhance planner 100%.
- Ma tran cuong hoa canonical theo ba nhom trang bi.
- Doi Huyen Tinh truc tiep qua typed bridge, khong qua NPC.
- Track va xin dung deficit bac khoa.
- Ghep Huyen Tinh custom qua ItemGift.
- Peel duoi +12 sau khi capture payload.
- Sua toan bo do bang Kim Te.
- Rut/chuyen cuong hoa tu +12 sau khi sua cac rui ro Lua active.

### P5.6 - Tich hop

- Noi vao bot loop.
- Pause travel/combat neu can tuong tac NPC.
- Metric, audit log va timeout/retry policy.
- Chay thu mot PT co lap truoc khi mo rong.

## 18. Kich ban kiem thu bat buoc

### Parser/builder

- KITEM sync day du, item count sync, bound, enhance, durability.
- Moi packet co golden hex va test length field.
- Fuzz/truncated packet khong panic.

### Craft

- Khong chon sai ngu hanh/phai/he.
- Khong craft item vuot cap nhan vat.
- Xin dung cap nghe cua recipe, retry khong tang them.
- Mua dung buy index sau khi mo shop.
- Mat ket noi sau khi server da consume nguyen lieu khong craft lan hai mu.

### So va trade

- Item khoa khong bao gio vao recipe/offer.
- 16 stack duoc chia thanh batch 15 + 1.
- Request tu outsider bi leader tu choi.
- Timeout sau confirm reconcile inventory truoc retry.

### Daily resource

- PT nhan dung mot lan/ngay.
- Retry tra receipt cu sau khi tai nguyen da bi tieu.
- Doi TeamID runtime khong nhan lan hai.
- Hai GameServer cung doc request khong cap trung.

### Cuong hoa

- Planner khong bao gio gui ti le duoi 100%.
- Moi moc dung dung multiset Huyen Tinh trong ma tran canonical.
- Doi len/xuong chi theo ti le 3:1/1:3 mot cap lien ke.
- Khong dung packet nem item de gia lap xoa Huyen Tinh.
- `CRYSTAL_EXCHANGE` retry khong consume/cap output lan hai.
- Bac khoa chi duoc top-up dung deficit do server tu tinh.
- Xin HT dung deficit, khong xin khi inventory da du.
- Khong vuot muc do cu.
- Do cu +11 dung peel; do cu +12 khong duoc peel.

### Chuyen cuong hoa

- Threshold env mac dinh 5000 va parse fail-fast neu sai.
- Current nap duoi threshold: giu nguyen do cu.
- Current nap du threshold nhung het quota: giu nguyen do cu.
- Restart sau khi rut: nhan ra bua dang co va tiep tuc ap vao do moi.
- New item sau ap bua dung muc cuong hoa va bi khoa.
- Khong co typed request nao sua task `(3028,1)`.

### Repair

- Sua lan luot moi item hong.
- Dung het diem Kim Te dang co.
- Chi xin mot vien moi khi that su thieu.
- Khong lap vo han neu server khong thay doi durability.

## 19. Capture/xac minh con thieu

Truoc khi code production can capture hoac test server cho:

1. Payload peel mode 2 de chot byte `byParam`.
2. Chuoi UI/ACK cua hai lan ItemGift trong workflow rut/chuyen cuong hoa, bao gom kha nang server gui protocol mo Gift truoc packet UI `103`.
3. Xac nhan cac class bua `12..16` da duoc nap tren ban deploy; source C++ cho thay script duoc load de quy.
4. Han muc cuong hoa toi da thuc te; active setting bua moi dung o `+16`.
5. Policy reload de Lua va env cung dung mot threshold.
6. Dong bo bac khoa phuc vu ghep Huyen Tinh.
7. Shop/material catalog active cho tung recipe che trang bi.
8. Ledger dung chung giua nhieu GameServer cho daily resource.

## 20. Dieu kien hoan thanh Phase 5

Phase 5 chi duoc coi la dat khi:

- bot craft dung do theo cap/phai/he/ngu hanh;
- che so chi dung nguyen lieu khong khoa bat buoc;
- moi item so/ruong so khong khoa duoc chuyen het cho doi truong;
- daily resource cap dung mot lan/PT/ngay;
- moi lan cuong hoa thu cong dat 100%;
- moi moc cuong hoa dung dung ma tran Huyen Tinh da cung cap;
- doi Huyen Tinh 3:1/1:3 goi thang server bridge, khong qua Da Luyen;
- bac khoa chi duoc xin dung deficit forge;
- do duoi +12 duoc tach va dap lai dung muc cu;
- do tu +12 duoc rut/chuyen qua bua, threshold lay tu env;
- sua het trang bi ma khong xin thua Kim Te;
- khong co duong xin trang bi hoac tai nguyen tuy y;
- moi workflow song sot qua reconnect/restart nho reconcile va receipt.
