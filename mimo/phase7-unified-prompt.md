# Phase 7 — Hướng dẫn Triển khai Hoạt động Dài, PK Sinh tồn, và Quản lý State

> **Tài liệu tổng hợp từ phân tích của Claude và GPT, đã đối chiếu với source code cũ (`old_src`) và script server (`Sever`). Đây là nguồn duy nhất để GPT học tập và tự tiến hóa.**

---

## MỤC LỤC

1. [Tổng quan và Nguyên tắc Cốt lõi](#1-tổng-quan-và-nguyên-tắc-cốt-lõi)
2. [Kiến trúc State — Ba Thiếu sót](#2-kiến-trúc-state—ba-thiếu-sót)
3. [Đồng hồ Server và Lịch hoạt động](#3-đồng-hồ-server-và-lịch-hoạt-động)
4. [ActivityDirector — Trung tâm Điều phối](#4-activitydirector—trung-tiều-phối)
5. [Quản lý Lease và Preemption](#5-quản-lý-lease-và-preemption)
6. [PK Sinh tồn — Ba ngưỡng, Thuốc, Flee, Chết/Hồi sinh](#6-pk-sinh-tồn—ba-ngưỡng-thuốc-flee-chếthồi-sinh)
7. [Phi Phong và Consumables](#7-phi-phong-và-consumables)
8. [Săn Boss Thế giới](#8-săn-boss-thế-giới)
9. [Tống Kim — Ba cánh tự tính](#9-tống-kim—ba-cánh-tự-tính)
10. [Tần Thủy Hoàng — 5 tầng](#10-tần-thủy-hoàng—5-tầng)
11. [Bạch Hổ Đường — Chết là mất lượt](#11-bạch-hổ-đường—chết-là-mất-lượt)
12. [Công Thành và Lãnh Thổ — Hoãn Phase 8](#12-công-thành-và-lãnh-thổ—hoãn-phase-8)
13. [Chết và Phục hồi — Luật Server (Phase 6 + Phase 7)](#13-chết-và-phục-hồi—luật-server-phase-6--phase-7)
14. [Dữ liệu tham chiếu](#14-dữ-liệu-tham-chiếu)
15. [Thứ tự Triển khai](#15-thứ-tự-triển-khai)
16. [Kiểm thử và Vận hành](#16-kiểm-thử-và-vận-hành)
17. [Cấm và Lưu ý Triển khai](#17-cấm-và-lưu-ý-triển-khai)

---

## 1. Tổng quan và Nguyên tắc Cốt lõi

### 1.1 Phase 7 khác gì Phase 2–6

| Thuộc tính | Task hiện có (Phase 2–6) | Hoạt động Phase 7 |
|---|---|---|
| Thời lượng | 1 bước, dưới 1 giây | 30–55 phút, hàng nghìn bước |
| Bỏ dở giữa chừng | Vô hại, lần Tick sau làm lại | **Mất cả lượt** (BHD: 1 lượt/ngày) |
| Vị trí | Không quan trọng | Là toàn bộ giá trị |
| Nhân vật chết | Không xảy ra | Liên tục |
| Cửa sổ thời gian | Không có | Cứng, bỏ lỡ là hết |

### 1.2 Năm nguyên tắc bất biến

1. **GameServer là nút cổ chai.** Ưu tiên tính sẵn lúc build > tính lúc chạy phía bot > hỏi GS.
2. **Không bao giờ coi timeout là thành công.** Mọi thao tác đều có kết cục rõ ràng.
3. **Một chặng một lệnh.** Không gửi lặp theo chu kỳ.
4. **Kênh cấp tài nguyên là một chiều, danh sách trắng, có nhịp tim.** Phase 7 mở rộng danh sách trắng chứ không mở rộng quyền.
5. **Director không gửi gói tin.** Nó chỉ đặt state; adapter mới gửi. Giữ đúng nguyên tắc `organization.Coordinator`.

### 1.3 Phạm vi Phase 7

**Có trong Phase 7:**
- Đồng hồ server + provider cửa sổ sự kiện
- Activity Director + lease hoạt động + activity epoch
- Tài Phú → mua Phi Phong (reset 3 giờ, mốc 00:10)
- Xin & dùng: Ngũ Hành Hồn Thạch, Vạn Vật Quy Nguyên Đơn ("lắc 10"), Ngọc Trúc Mai Hoa tháng, thuốc máu
- Sinh tồn khi PK: uống thuốc theo ngưỡng, khinh công bỏ chạy, chết → hồi sinh → quay lại
- Bốn hoạt động: săn boss, Tống Kim, Tần Thủy Hoàng, Bạch Hổ Đường

**Hoãn sang Phase 8:**
- Công Thành Chiến, Tranh Đoạt Lãnh Thổ (chỉ đặt chỗ state)
- Bạch Hổ Đường cao cấp (233) và Hoàng Kim (821)
- Tống Kim cấp 2 (Phượng Tường) và cấp 3 (Tương Dương)

---

## 2. Kiến trúc State — Ba Thiếu sót

### 2.1 Thiếu sót 1: `SnapshotServerTime` và `SnapshotEvent` là stub

**Vấn đề:** `ServerSnapshotBuilder.Capture` (`server_snapshot.go:417`) đang hard-code:
```go
snapshot.Event = EventSnapshot{WindowKnown: true}
snapshot.Event.Meta = builder.observe("event", false, generation, ...)
```

**Hệ quả:**
- `Known(SnapshotEvent)` = `false` vĩnh viễn → 22 `futureEventTask` đứng ở `WAITING_DATA`
- `Known(SnapshotServerTime)` = `false` vĩnh viễn
- `EventWindowState()` trả `(false, true)` → "biết chắc không có sự kiện"

**Giải pháp:** Dựng `EventClock` + provider `SnapshotServerTime`/`SnapshotEvent` (chi tiết ở Mục 3).

### 2.2 Thiếu sót 2: Không có phạm vi độc chiếm sống qua nhiều bước

**Vấn đề:** Bốn lease hiện có là **per-step** (hết bước là nhả). Hoạt động cần *"trong 55 phút tới, bot này thuộc về Tống Kim"* — đó là **chế độ**, không phải tài nguyên tranh chấp per-step.

**Giải pháp:** Định nghĩa lại `Event.Active`:

```text
EventWindowState().active  ==  "BOT NÀY đang tham gia một hoạt động"
                               (ActivityDirector.State().ID != ActivityNone)
           KHÔNG PHẢI  "trên server đang có một cửa sổ sự kiện nào đó mở"
```

**Bảng treo/không treo trong thời gian hoạt động:**

| Nhóm | Task | Trong hoạt động | Cơ chế |
|---|---|---|---|
| `MAINTENANCE` | `CRAFT_*`, `ENHANCE_*`, `CONVERT_CRYSTALS`, `CLAIM_*`, `TRANSFER_ENHANCEMENT`, `EQUIP_NEW_EQUIPMENT`, `REPAIR_EQUIPMENT` | **TREO** | `EventConflictParkWhenActive` đã có sẵn |
| `NORMAL` | `TRADE_SHELL` | **TREO** | `EventConflictParkWhenActive` đã có sẵn |
| `NORMAL` | `MOVE`, `FORMATION`, `FOLLOW_LEADER`, `AUTO_ACCEPT_NORMAL_TEAM`, `USE_QIANKUN_TALISMAN`, `FRIENDSHIP` | **TREO** | **Đổi** `EventConflictAllow → ParkWhenActive` |
| `CLAN` / `GUILD` | Toàn bộ chuỗi nghi thức | **TREO** | **Đổi** `Allow → ParkWhenActive` |
| `ONBOARDING` | `ONBOARD_*`, `AUTO_EQUIP` | **TREO** | **Đổi** `Allow → ParkWhenActive` |
| `ONBOARDING` | `ENSURE_MOUNTED` | **KHÔNG treo** | Giữ `EventConflictAllow` |
| `SNAPSHOT` | `REFRESH_TEAM_SNAPSHOT` | **KHÔNG treo** | Giữ `EventConflictAllow` |
| `SNAPSHOT` | `REFRESH_NPC_SNAPSHOT` | **KHÔNG treo**, hạ ngân sách | Giữ `EventConflictAllow` |
| *(Phase 7)* | `<ACT>_*`, `SURVIVE_POTION`, `SURVIVE_FLEE` | **CHẠY** | `EventConflictRequireActive` + `RequiresActivity` |

**Lưu ý quan trọng:**
- `PARKED` giữ nguyên `PeriodKey`, `LastSuccessAt`, `RetryCount`. Hết hoạt động là quay lại đúng chỗ đang dở.
- `Active` là **cục bộ theo bot**. Bot không tham gia thì `Active = false` và mọi task bảo trì chạy bình thường.

### 2.3 Thiếu sót 3: Không ai sở hữu câu hỏi "bot đang ở đâu trong hoạt động"

**Giải pháp: `ActivityDirector`**

```go
type ActivityID string

const (
    ActivityNone    ActivityID = ""
    ActivityBoss    ActivityID = "BOSS"
    ActivityTongKim ActivityID = "TONG_KIM"
    ActivityTanLang ActivityID = "TAN_THUY_HOANG"
    ActivityBachHo  ActivityID = "BACH_HO_DUONG"
)

type ActivityPhase string

const (
    PhaseIdle     ActivityPhase = "IDLE"
    PhaseArm      ActivityPhase = "ARM"
    PhaseTravel   ActivityPhase = "TRAVEL"
    PhaseRegister ActivityPhase = "REGISTER"
    PhaseEngaged  ActivityPhase = "ENGAGED"
    PhaseRecover  ActivityPhase = "RECOVER"
    PhaseSettle   ActivityPhase = "SETTLE"
    PhaseCooldown ActivityPhase = "COOLDOWN"
)

type ActivityState struct {
    ID            ActivityID
    Phase         ActivityPhase
    PeriodKey     string
    EnteredAt     time.Time
    PhaseDeadline time.Time
    Camp          uint8       // Tống=1 / Kim=2, hoặc cổng BHD
    Lane          LaneID      // TRÁI / GIỮA / PHẢI
    HomeMapID     int32
    Reason        string
}
```

**Bốn bất biến:**
1. Nhiều nhất MỘT `ActivityID` khác `None`. Husband lịch bằng bảng ưu tiên tĩnh.
2. Mọi `Phase` đều có `PhaseDeadline`. Hết hạn thì bắt buộc chuyển tiếp.
3. Director không gửi gói tin. Chỉ adapter gửi.
4. Director tiêu thụ `CombatGeneration`, không đẻ epoch mới.

**Vòng chuyển phase:**
```text
           cửa sổ mở             tới nơi              vào map        CombatGeneration đổi
IDLE ────────────► ARM ────────► TRAVEL ────► REGISTER ────► ENGAGED ────► RECOVER
  ▲                 │              │             │             │  ▲           │
  │                 │ huỷ          │ hết hạn     │ từ chối     │  └───────────┘
  │                 ▼              ▼             ▼             │   world thấy mình sống lại
  │              COOLDOWN ◄──── SETTLE ◄─────────────────────── ┘
  │                 │                          hết giờ / xong
  └─────────────────┘  hết PeriodKey
```

**Điểm nối Bot.Tick:**
```go
func (b *Bot) Tick(now time.Time) {
    ...
    b.director.Observe(b.world, b.clock, now)          // MỚI, thuần quan sát
    snapshot := b.snapshots.Capture(b, now, b.generation)  // Capture đọc Director
    b.scheduler.RunOne(snapshot, now)                  // giữ nguyên
    b.syncMovementLease(now)
}
```

---

## 3. Đồng hồ Server và Lịch hoạt động

### 3.1 Tại sao KHÔNG được dùng đồng hồ máy bot

1. Lịch server chạy theo giờ máy **GameCenter**, không theo giờ máy chạy bot.
2. Mọi mốc trong tài liệu này là **giờ địa phương của server**.
3. 300 bot cùng lệch pha là chuyện tệ nhất: một nửa đàn tưởng đã tới giờ, nửa kia chưa, PT vỡ đôi.

### 3.2 Nguồn đồng hồ đúng: `c2s_daytime_req`

| Chiều | Opcode | Kích thước | Struct |
|---|---:|---:|---|
| C2S | **140** | **25** | `tagDayTime` |
| S2C | **176** | **25** | `tagDayTime` |

```c
struct tagDayTime : ProtocolHeader {
    INT tm_year;    // offset 1 — số năm kể từ 1900
    INT tm_month;   // offset 5 — 0–11
    INT tm_mday;    // offset 9
    INT tm_hour;    // offset 13
    INT tm_min;     // offset 17
    INT tm_sec;     // offset 21
};
```

**Chi phí phía server:** Không chạm DB, không chạm Lua, không broadcast. Rẻ đến mức có thể hỏi 1 lần/phút.

```go
func decodeDayTime(payload []byte) (time.Time, error) {
    if len(payload) != 25 || payload[0] != gsprotocol.S2CDaytimeRes {
        return time.Time{}, errDayTimeShape
    }
    year  := int(gsprotocol.I32(payload, 1)) + 1900
    month := int(gsprotocol.I32(payload, 5)) + 1
    day   := int(gsprotocol.I32(payload, 9))
    hour  := int(gsprotocol.I32(payload, 13))
    min   := int(gsprotocol.I32(payload, 17))
    sec   := int(gsprotocol.I32(payload, 21))
    // KIỂM KHOẢNG trước khi dựng time.Date
    return time.Date(year, time.Month(month), day, hour, min, sec, 0, time.Local), nil
}
```

### 3.3 EventClock — Thiết kế

```go
type Clock struct {
    mu          sync.RWMutex
    serverAt    time.Time
    localAt     time.Time
    roundTrip   time.Duration
    synced      bool
    revision    uint64
}

func (c *Clock) Now(local time.Time) (time.Time, bool)
```

**Nhịp hỏi:**
| Trạng thái | Nhịp | Lý do |
|---|---|---|
| Vừa vào game | 1 lần ngay sau `GAME_ENTER_OK` | Không có giờ thì không làm gì được |
| Đã đồng bộ, ngoài cửa sổ | **5 phút** | Trôi đồng hồ máy < 1 s / 5 phút |
| Trong vòng 10 phút trước mốc | **60 giây** | Sai 5 s quanh mốc báo danh là mất trận |
| Đang trong hoạt động | **60 giây** | Cần đếm ngược chính xác |

**Chống nhảy giật:**
- Chênh dưới 2 giây: bỏ qua, giữ nguyên gốc
- Chênh 2 s … 5 phút: chấp nhận, tăng `revision`
- Chênh trên 5 phút: **sự kiện gián đoạn** — đặt `synced = false`, tăng `activityEpoch`, ép Director về `IDLE`
- Chưa đồng bộ quá 15 phút: `Known = false`, mọi task hoạt động rơi về `WAITING_DATA`

### 3.4 Lịch hoạt động Server thật

#### Tống Kim
| Mốc | Báo danh mở | Trận bắt đầu | Kết thúc |
|---|---|---|---|
| 10:50 | 10:50–11:00 | **11:00** | 11:55 |
| 16:50 | 16:50–17:00 | **17:00** | 17:55 |
| 20:50 | 20:50–21:00 | **21:00** | 21:55 |
| 22:50 | 22:50–23:00 | **23:00** | 23:55 |

`TIMER_SIGNUP = 10 phút`, `TIMER_GAME = 55 phút`. **Yêu cầu ban đầu nói "15 phút" — SAI.**

#### Bạch Hổ Đường
| Mốc | Ý nghĩa |
|---|---|
| **08:30, 21:30** | Mở phiên; `APPLYSTATE`; reset quota mỗi cổng |
| Mỗi giờ tròn | `FIGHTSTATE`; chốt sổ người tham gia |
| Mỗi giờ rưỡi | `PKStop` rồi `ApplyStart` — vòng kế |

Mỗi vòng **30 phút**: báo danh `:30 → :00`, PK từ `:00`.

#### Tần Thủy Hoàng
| Mốc | Ý nghĩa |
|---|---|
| **14:15, 16:00, 22:00** | Mở lối vào tầng 5, triệu hồi Tần Thủy Hoàng |
| **15:45, 17:30, 23:30** | Đóng lối vào tầng 5 |
| 15:35, 22:35 | Boss nhỏ tầng 3/4/5 |

Ba cửa sổ tầng 5, mỗi cửa sổ **90 phút**. Hạn mức **2 giờ/ngày**.

#### Săn Boss
| Cấp | Mốc | Template | Số điểm spawn |
|---:|---|---|---:|
| **55** | 02:00, 09:30, 15:30, 19:30, 22:30 | 2401–2406 | 78 |
| **75** | 02:02, 09:32, 15:32, 19:32, 22:32 | 2407–2411 | 35 |
| **95** | 15:35, 19:35, 22:35 | 2421–2425 | 25 |

### 3.5 Bảng ưu tiên tĩnh

| Hoạt động | Ưu tiên | Vì sao |
|---|---:|---|
| Bạch Hổ Đường | **100** | 1 lượt/ngày, chết là mất lượt |
| Tống Kim | 90 | 4 khung/ngày, mất một khung còn khung sau |
| Tần Thủy Hoàng | 80 | Hạn mức 2 giờ/ngày, linh hoạt nhất |
| Săn boss | 70 | 13 lượt/ngày, mất một lượt không sao |

**Quy tắc chọn:** Trong `PhaseIdle`, Director xét mọi cửa sổ sẽ mở trong `ArmLead` (mặc định 12 phút) tới. Chọn cửa sổ ưu tiên cao nhất. Đã vào `ARM` là khoá.

### 3.6 EventWindow — Bảng khai báo

```go
type EventWindow struct {
    ID          ActivityID
    Priority    int
    OpensAt     dayTime
    RegisterEnd dayTime
    ClosesAt    dayTime
    ArmLead     time.Duration
    TeamPurpose TeamPurpose
    PeriodFmt   string
}
```

| ID | Mở | Hết báo danh | Đóng | ArmLead |
|---|---|---|---|---:|
| `TONG_KIM` | 10:50/16:50/20:50/22:50 | +10 min | +65 min | 12 min |
| `BACH_HO_DUONG` | 21:30 | 22:00 | 22:30 | 12 min |
| `TAN_THUY_HOANG` | 14:15/16:00/22:00 | — | +90 min | 8 min |
| `BOSS` | 02:00/09:30/15:30/19:30/22:30 | — | +25 min | 8 min |

### 3.7 PeriodKey — Quy ước

```text
<ACTIVITY>:<YYYYMMDD>:<instance>[:<sub>]

TK:20260806:2100          -- Tống Kim trận 21:00
BHD:20260806:2130         -- Bạch Hổ Đường vòng 21:30
BHD:20260806:2130:F2      -- ... tầng 2
BOSS:20260806:1930:2408   -- boss 75 đợt 19:32
TSH:20260806              -- Tần Lăng: hạn mức theo NGÀY
PP:20260806:03            -- Phi Phong: khe 3 giờ thứ 2
```

Ba quy tắc:
1. `PeriodKey` đổi ⇒ task cổng quay về `READY`
2. Khoá sinh một lần mỗi Tick, ở Director
3. `PeriodKey` rỗng trên task nhóm hoạt động là lỗi lập trình → `FAILED_SAFE`

---

## 4. ActivityDirector — Trung tâm Điều phối

### 4.1 Mô hình Coordinator nhiều cấp

```text
ServerTime/Event Authority
    └── ActivityDirector (server-level)
        ├── GuildDirector: ThiênMinh
        ├── GuildDirector: bang còn lại
        │   └── KinDirector: lane trái/phải/giữa
        │       └── PartyDirector: objective + anchor
        │           ├── MemberFSM A
        │           ├── MemberFSM B
        │           └── MemberFSM ...
```

### 4.2 Epoch và Generation

| Epoch | Owner | Khi tăng | Vô hiệu hóa |
|---|---|---|---|
| `loginGeneration` | bot session | reconnect | intent/ACK gắn session cũ |
| `activityEpoch` | ActivityDirector | bắt đầu/kết thúc activity | route/objective/command cũ |
| `lifeGeneration` | từng bot | death xác nhận | movement/cast/target của bot đó |
| `reviveGeneration` | từng bot | revive xác nhận | aura/rebuff/recovery cũ |
| `mapGeneration` | world tracker | map/subworld đổi | path, spatial cache, target cũ |

**Tuyệt đối không** tăng `Bot.generation` khi chết. `Reconcile` sẽ ép `FAILED_SAFE` cho mọi task.

### 4.3 Dùng lại `CombatGeneration`

```go
// ActivityDirector.Observe
gen := world.CombatGeneration()
if gen != d.lastCombatGeneration {
    d.lastCombatGeneration = gen
    if d.state.Phase == PhaseEngaged {
        d.enterPhase(PhaseRecover, "combat_generation_changed")
    }
    d.invalidateDestination()
}
```

`combatGeneration` tăng ở: đổi map, bot tự chết, bot hồi sinh. Đúng ba sự kiện hoạt động quan tâm.

### 4.4 RequiresActivity — Điều kiện task chạy theo hoạt động

```go
type TaskDefinition struct {
    ...
    RequiresActivity ActivityID
}

// Thêm vào blockedBySchedulerPolicy
if definition.RequiresActivity != ActivityNone {
    current, known := snapshot.ActivityState()
    if !known {
        return TaskStatusWaitingData, "activity_unknown", true
    }
    if current != definition.RequiresActivity {
        return TaskStatusParked, "activity_mismatch:" + string(current), true
    }
}
```

### 4.5 SetPurpose — Vá nhỏ

```go
func (t *Team) SetPurpose(next TeamPurpose) bool {
    if t.purpose != TeamPurposeNone && next != TeamPurposeNone && t.purpose != next {
        return false
    }
    t.purpose = next
    return true
}
```

Adapter gọi `SetPurpose` mà nhận `false` thì trả `taskParked("team_purpose_held:" + ...)`.

### 4.6 RecheckAnchor — Neo mốc tái kiểm

```go
type TaskDefinition struct {
    RecheckInterval time.Duration
    RecheckAnchor   time.Duration   // 10 * time.Minute cho mốc 00:10
}

func nextAnchoredRecheck(serverNow time.Time, interval, anchor time.Duration) time.Time {
    midnight := time.Date(serverNow.Year(), serverNow.Month(), serverNow.Day(), 0, 0, 0, 0, serverNow.Location())
    slot := midnight.Add(anchor)
    for !slot.After(serverNow) {
        slot = slot.Add(interval)
    }
    return slot
}
```

Mốc thành `00:10, 03:10, 06:10, …, 21:10`. Chống dồn cục bằng jitter theo hash tên.

---

## 5. Quản lý Lease và Preemption

### 5.1 Bốn lease hiện có

| Lease | Ví dụ owner |
|---|---|
| `ACTION` | cast, retreat, register, event transition |
| `MOVEMENT` | route, follow, retreat, return |
| `ITEM` | thuốc/mission item từ stock; Vạn Vật/Ngọc Trúc chỉ ở `NORMAL` |
| `DIALOG` | shop, NPC đăng ký, nhận thưởng |

### 5.2 Thứ tự Preemption

1. `SELF_DEAD` / `BHD_LOCKOUT`
2. `CRITICAL_RETREAT`
3. Event atomic dialog/map transition
4. Committed maintenance drain
5. Hard event transition (Tống Kim → BHD)
6. Activity combat/movement
7. Event-safe potion/mission item use
8. Event roster/route validation
9. Follow/formation thuộc activity

### 5.3 ActivityGate — State Machine

| Gate | Thời điểm | State được phép chủ động |
|---|---|---|
| `NORMAL` | không có activity | Phase 1–6 theo guard |
| `PRE_EVENT_DRAIN` | no-start barrier trước `reserveAt` | chỉ safe-complete/rollback |
| `EVENT_RESERVED` | T-15 hoặc director reserve | roster/lane/order, travel, lifecycle |
| `EVENT_ADMISSION` | registration/entry | event dialog, team rebuild, movement |
| `EVENT_ACTIVE` | đang hoạt động | combat, event movement, lifecycle, retreat |
| `EVENT_CLOSING` | leave/transfer | self-defense, lifecycle, event leave |
| `POST_EVENT_SETTLE` | đã ra event | reconcile, chờ `OutOfCombatStable>=3s` |

### 5.4 Handoff Tống Kim → BHD

```text
21:50: không nhận pursuit mới xa anchor
21:52: hủy offensive target, release combat movement
21:55: BHD sở hữu ActivityIntent, bắt đầu registration
```

---

## 6. PK Sinh tồn — Ba ngưỡng, Thuốc, Flee, Chết/Hồi sinh

### 6.1 Ba ngưỡng máu

| Ngưỡng | HP (‰) | Hành vi |
|---|---|---|
| `HEALTHY` | > 600 | Bình thường |
| `HURT` | 400–600 | Uống thuốc cấp thấp |
| `DANGER` | 250–400 | Uống thuốc cấp cao + bắt đầu lùi |
| `CRITICAL` | < 250 | Khinh công bỏ chạy + uống thuốc mạnh nhất |

**Lưu ý BHD:** Nâng ngưỡng `DANGER` lên **500**‰, `CRITICAL` lên **350**‰ vì chết là mất lượt.

### 6.2 Thuốc

- Uống theo ngưỡng, không spam
- Cooldown giữa hai lần uống: kiểm `StateLedger` cho skill effect
- **Tuyệt đối không** dùng thuốc theo combat tick

### 6.3 Flee mechanics

- Khi `CRITICAL`: dừng kỹ năng tấn công, chọn cung thoát
- Khinh công chỉ bật sau khi đóng đủ ABI, ACK, obstacle và anti-spam test
- Skill flee: 10/1161

### 6.4 Chết và hồi sinh

**Luật server (đã xác minh từ `old_src`):**

```cpp
// knpc.cpp:9836 — ClearStateSkillEffect(bOnDeath = TRUE)
if (pNode->m_nLeftTime == -1 && !bClearCastPassivitySkill)
    goto IgnoreNode;  // Trạng thái vĩnh viễn: giữ
if (bOnDeath && pNode->m_bSavedOnDeath == TRUE)
    goto IgnoreNode;  // Sống qua cái chết: giữ
RemoveStateNode(*pNode, bSyncClient);  // Bắn gói 135 level = 0
```

**Mọi buff Phase 7 đều SỐNG qua cái chết:**

| Buff | Kỹ năng | `SaveOnDeath` |
|---|---:|:---:|
| Lắc 10 — Hộ Giáp Phiến | 385 | ✅ |
| Lắc 10 — Ngũ Hành Thạch | 386 | ✅ |
| Lắc 10 — Ma Đao Thạch | 387 | ✅ |
| Ngọc Trúc Mai Hoa (tháng) | 476 | ✅ |
| Chiến Ý (Tống Kim) | 395 | ✅ |
| Tần Lăng Chướng Khí | 1412 | ✅ |
| Dạ Minh Châu (giải độc) | 1413 | ✅ |

**=> Sau khi chết, KHÔNG phải dùng lại lắc 10 hay Ngọc Trúc Mai Hoa.**

**Cái thực sự mất khi chết:**
- Vị trí (bị dời về điểm hồi sinh)
- Bảng thực thể trong tầm nhìn
- Mục tiêu chiến đấu, lệnh chạy đang bay
- Lượt tham gia (chỉ BHD — **không phục hồi được**)

---

## 7. Phi Phong và Consumables

### 7.1 Ma trận Phi Phong

`ParticularType` mã hoá ĐỒNG THỜI ngũ hành và giới tính:

```text
Particular = (Series - 1) * 2 + (Sex == 0 ? 1 : 2)
Level      = bậc Phi Phong 1..10
```

- `Genre=1, DetailType=17`
- `ReqProp1Type = 8` (giới tính: 0 nam / 1 nữ)
- `ReqProp2Type = 7` (ngũ hành)

Mua sai một trường là ra món **không mặc được**.

### 7.2 Chu kỳ 3 giờ

Neo tại `00:10` (lúc cập nhật Tài Phú), sau đó mỗi 3 giờ:
`00:10, 03:10, 06:10, ..., 21:10`

Slot rơi vào event được hoãn tới sau event.

### 7.3 Ngũ Hành Hồn Thạch

Cần tới **15 750 viên**. Kênh cấp đồ hiện tại tối đa **5 viên / 60 giây** → mất 131 giờ.

**Giải pháp:** Dùng kênh `adminqueue` với thao tác `ITEM_TARGET` — tái dùng primitive `tb:AddItemsToTargetResumable` (`bot_operations.lua:959`).

### 7.4 Lắc 10

Dùng **Vạn Vật Quy Nguyên Đơn** thường `18/1/384/1`, tạo ba state `385/386/387` level 10 trong 1 giờ. **Không dùng** bản Đại Hội Võ Lâm `18/1/493/1`.

---

## 8. Săn Boss Thế giới

### 8.1 Nhận ra boss

Dùng `TemplateID` — `gsworld.Entity.TemplateID`:
```go
var bossTemplates = map[uint16]BossTier{
    2401: Boss55, 2402: Boss55, 2403: Boss55, 2404: Boss55, 2405: Boss55, 2406: Boss55,
    2407: Boss75, 2408: Boss75, 2409: Boss75, 2410: Boss75, 2411: Boss75,
    2421: Boss95, 2422: Boss95, 2423: Boss95, 2424: Boss95, 2425: Boss95,
}
```

### 8.2 Chia PT theo bản đồ

```text
mapAssignment(tier, teamNumber) = maps[tier][ teamNumber % len(maps[tier]) ]
```

Tĩnh, xác định, không cần phối hợp lúc chạy. Điểm tập kết: **trọng tâm** các điểm spawn trong bản đồ.

### 8.3 Vòng lặp săn

```text
thấy boss  -> đặt mục tiêu, giao cho Phase 6 combat FSM
không thấy -> đi vòng qua các Point theo thứ tự gần nhất, tối đa 1 chặng/20 giây
```

**Không quét sang bản đồ khác.** Boss ở bản đồ khác là việc của PT khác.

### 8.4 Chết và quay lại

```text
RECOVER:
  1. gửi c2s_playerrevive type 0
  2. chờ 3 giây (StateLedger đồng bộ)
  3. nếu map != map được phân: dùng Càn Khôn Phù
     nếu cùng map: chạy bộ về rally
  4. tới nơi -> ENGAGED
```

**Đội trưởng chết:** Người còn sống ở nguyên. Người chết chạy lại `rally` (toạ độ tĩnh).

### 8.5 PK khi săn boss

- **Không tự nâng chế độ PK** — giữ nguyên cái đang có
- Bị đánh thì áp dụng sinh tồn bình thường
- Không đánh trả người chơi trừ khi Phase 6 combat FSM đã chọn họ làm mục tiêu

---

## 9. Tống Kim — Ba cánh tự tính

### 9.1 Server chỉ mở Gia Dụ Quan, phe ép cứng

- Tống luôn dùng bộ toạ độ `*3.txt`, Kim luôn dùng `*1.txt` — **không đổi giữa các trận**
- Map chiến trường: 1635, 1636, 1637 (cấp 1, ≥50)

### 9.2 Báo danh

- Map báo danh: **181** (Tống), **184** (Kim)
- Vào bằng **Chiêu Thư Tống Kim** (vật phẩm) hoặc NPC Quan Mộ Binh
- Chia phe theo bang: ThiênMinh = Tống (1), còn lại = Kim (2)

### 9.3 Thuật toán 3 cánh

Hệ toạ độ trục:
```text
T = Nguyên Soái Tống  = (1664, 3097)
K = Nguyên Soái Kim   = (1952, 2804)
M = (T + K) / 2 = (1808, 2950)  -- tâm chiến trường

u = hướng Tống → Kim
p = vuông góc với u
along = (P − M) · u
perp = (P − M) · p
```

Ba cánh:
| Cánh | perp | Dải |
|---|---:|---|
| `LANE_P` (dương) | +60 | +30 … +90 |
| `LANE_C` (giữa) | 0 | −30 … +30 |
| `LANE_M` (âm) | −60 | −90 … −30 |

Phân cánh cho 4 tộc:
```go
func laneFor(clanIndex int) LaneID {
    switch clanIndex % 4 {
    case 0:  return LanePositive   // 1 tộc
    case 1:  return LaneNegative   // 1 tộc
    default: return LaneCentre     // 2 tộc
    }
}
```

### 9.4 Vòng lặp tiến quân

```text
1. Quét gsworld: địch = Kind==1 && CurrentCamp != camp && !Dead && dist <= 1200 MPS
2. Có địch -> HOLD: dừng tiến, giao mục tiêu cho Phase 6 combat
3. Không có địch -> tiến tới waypoint kế
4. Đã tới waypoint cuối (along = ±170) -> giữ nguyên, chỉ quét và đánh
```

**engageRadius = 1200 MPS ≈ 37 block** — dừng trước khi vào tầm địch.

### 9.5 Chết và quay lại

```text
RECOVER:
  1. gửi c2s_playerrevive type 0
  2. chờ 3 giây
  3. chạy bộ về waypoint gần nhất của CÁNH MÌNH (cùng map, KHÔNG dùng Càn Khôn Phù)
  4. dist(waypoint) < ArriveRadius -> ENGAGED
```

### 9.6 Chiến Ý

Mỗi lần bị giết: +1 cấp skill 395, tối đa 5 cấp, mỗi cấp 3 phút. Người giết bị trừ 2 cấp. `SaveOnDeath = 1`.

---

## 10. Tần Thủy Hoàng — 5 tầng

### 10.1 Đồ hình

| Map | Tầng | Ghi chú |
|---:|---:|---|
| **1536** | 1 | 3 khu an toàn |
| **1537** | 2 | — |
| **1538** | 3 | 1 khu an toàn — **điểm hồi sinh tầng 4–5** |
| **1539** | 4 | `emKPK_STATE_TONG` |
| **1540** | 5 | `emKPK_STATE_TONG`, Tần Thủy Hoàng ở đây |

### 10.2 Hạn mức 2 giờ/ngày

```lua
tbQinshihuang.MAX_DAILY_TIME = 60 * 60 * 2
```

- **Không đốt thời gian ở tầng 1–3**
- **Không vào khi cửa tầng 5 chưa mở**
- `PeriodKey = "TSH:<YYYYMMDD>"` — hạn mức theo NGÀY

### 10.3 Khí độc và Dạ Minh Châu

- Vào tầng N: áp `AddSkillState(1412, nMapLevel - 1, ...)` — khó di chuyển
- Giải bằng Dạ Minh Châu (`yemingzhu`): `AddSkillState(1413, ...)`
- **Tầng 5 không cần Dạ Minh Châu** (hàng toàn 0)
- Bot danh vọng thấp gần như không cần

### 10.4 Chết và rơi tầng

```lua
-- qinshihuang_gs.lua:OnPlayerDeath
if nMapLevel > 3 then          -- tầng 4, 5
    me.ReviveImmediately(1); me.NewWorld(1538, 1762, 3191);  -- tầng 3
elseif nMapLevel > 1 then      -- tầng 2, 3
    me.ReviveImmediately(1); me.NewWorld(1536, 1567, 3629);  -- tầng 1
else                           -- tầng 1
    me.ReviveImmediately(1); me.NewWorld(GetLeaveMapPos());   -- RA NGOÀI
end
```

**`ReviveImmediately(1)`** — server tự hồi sinh, bot **KHÔNG** gửi `c2s_playerrevive`.

### 10.5 Tần Thủy Hoàng

- Ra ở toạ độ cố định **(1820, 3282)** trên map 1540 — không phải tìm
- TemplateID = **2426**
- Boss nhỏ tpl **2451–2455** ở map 1538/1539/1540

### 10.6 Lưu ý triển khai

- **`LimitTanLang`** — giới hạn máy (cùng `dwHardWareId`). 300 bot trên vài máy sẽ chạm trần. **Phải kiểm server thật trước.**
- `combatGeneration` đổi vì **đổi tầng**, không phải vì chết. Phân biệt bằng `LifeState == DEAD`.

---

## 11. Bạch Hổ Đường — Chết là mất lượt

### 11.1 Topo gộp tầng

```lua
-- baihutang_def.lua:SetTrapList
tbMapKey[226] = 230;  tbMapKey[228] = 230;   -- Đông + Tây  -> tầng 2 ÂM (230)
tbMapKey[227] = 231;  tbMapKey[229] = 231;   -- Nam  + Bắc  -> tầng 2 DƯƠNG (231)
tbMapKey[230] = 232;  tbMapKey[231] = 232;   -- cả hai      -> tầng 3 (232)
```

**Phương án khuyến nghị:** Chia chéo (ThiênMinh: Đông+Nam, Bang kia: Tây+Bắc) để tầng 2 có địch.

### 11.2 Báo danh

- **Cửa sổ thật: 21:30–22:00** (không phải 21:55)
- Quota **50 mỗi cổng** (`MAX_NUMBER = 50`)
- `BaiHuTang.tbNumber` reset ở `ApplyStart`, **không** reset ở `PKStart`
- **Phải đã ở trong map cổng (226–229) lúc 22:00**

Lịch:
```text
21:30  ApplyStart -> trạng thái 1
21:40  ShowGongGao -> trạng thái 2
21:50  ShowGongGao -> trạng thái 3
21:55  ShowGongGao -> trạng thái 4
22:00  PKStart -> FIGHTSTATE, chốt sổ
22:07  CallBoss tầng 1
22:16  CallBoss tầng 2
22:25  CallBoss tầng 3
22:30  NextPvpStart -> vòng mới
```

Khuyến nghị:
```text
ARM      từ 21:18   (12 phút)
TRAVEL   từ 21:30   ngay khi APPLYSTATE mở
REGISTER 21:31 – 21:45
ENGAGED  chờ tại map cổng tới 22:00
```

**Bắt buộc có dự phòng cổng.** Cổng chính đầy → thử cổng phụ cùng bang.

### 11.3 Trong trận

- Boss mọi tầng ra ở **(1578, 3146) block** — hằng số
- Template boss: tầng 1 = **2661**, tầng 2 = **2682**, tầng 3 = **2686**
- Lối lên tầng: TemplateID **2525** ở **(1628, 3104) block**

### 11.4 Chết là hết lượt

```lua
-- baihutang_logic.lua:tbBase:OnDeath
self:KickPlayer(me);
```

**Chết là bị đá về đại điện và bị gỡ khỏi mission.** Báo danh lại không được.

- **Không có `RECOVER`** — Director phải biết điều này
- Ưu tiên **100** — cao nhất

### 11.5 Giới hạn máy

```lua
Bhd.Mission_Battle_CheckNumAccount = 1;
Bhd.Mission_Battle_HardWare_Max    = 6;
```

**Với 300 bot trên vài máy, đây là chặn cứng.** Phải vận hành tắt `= 0` hoặc chấp nhận 6 nhân vật/máy.

---

## 12. Công Thành và Lãnh Thổ — Hoãn Phase 8

Chỉ đặt chỗ state trong `ActivityID`:
```go
ActivityCTC    ActivityID = "CONG_THANH"      // Ưu tiên 110
ActivityLanhTho ActivityID = "LANH_THO"       // Ưu tiên 105
```

---

## 13. Chết và Phục hồi — Luật Server (Phase 6 + Phase 7)

### 13.1 `StateLedger` — Nguồn trạng thái có thẩm quyền

**Cấu trúc:**
```go
type StateStatus uint8
const (
    StateUnknown StateStatus = iota   // chưa từng thấy
    StatePresent                      // gói 135 với level > 0
    StateAbsent                       // gói 135 với level == 0
    StateUnknownAfterDeath            // vừa chết, chưa có gói 135 mới
)

type stateKey struct {
    OwnerNpcID uint32
    SkillID    int32
    LifeEpoch  uint32   // tăng 1 mỗi lần chính bot chết
}
```

**Luật — KHÔNG SỬA:**

| Sự kiện | Ledger làm gì |
|---|---|
| Gói 135, `level > 0` | `StatePresent`, lưu `left/total` và `m_bSaveOnDeath` |
| Gói 135, `level == 0` | `StateAbsent` |
| Bot chết (gói 90, id của mình) | `epoch++`; mọi trạng thái của epoch cũ → `StateUnknownAfterDeath` |
| Hồi sinh (gói 137) | **không** tự đổi `StateUnknownAfterDeath` thành `StateAbsent` |
| Hết `StateSyncWindow` (3 s) | `StateUnknownAfterDeath` còn lại → `StateAbsent` |

**`StateUnknown ≠ StateAbsent`** — luật chống spam quan trọng nhất. Coi "chưa biết" là "đã mất" khiến bot buff lại mọi thứ ở mọi nhịp → 300 bot = trận lụt gói.

### 13.2 Bốn loại trạng thái và chính sách chết

| Loại | Nhận biết | Chết | Rebuff sau revive |
|---|---|---|---|
| **Passive** (`leftTime == -1`) | Engine giữ | `PRESUMED_PERSISTENT` | Tuyệt đối KHÔNG recast |
| **`saveOnDeath = 1`** | Gói 135 bit 31 | `PRESENT → PRESUMED_PERSISTENT` | Chỉ recast nếu PROVEN absent |
| **Ordinary timed buff** | Gói 135 có thời lượng | `PRESENT → UNKNOWN_AFTER_DEATH` | Chỉ recast nếu PROVEN missing sau verification window |
| **Aura-generated** | Engine áp định kỳ | Được engine giữ, re-verify | Re-select aura đúng MỘT lần |

### 13.3 Bảng buff sống qua cái chết (đã xác minh từ `old_src`)

```cpp
// knpc.cpp:9836 — ClearStateSkillEffect(bOnDeath = TRUE)
if (pNode->m_nLeftTime == -1 && !bClearCastPassivitySkill)
    goto IgnoreNode;  // Trạng thái vĩnh viễn: giữ
if (bOnDeath && pNode->m_bSavedOnDeath == TRUE)
    goto IgnoreNode;  // Sống qua cái chết: giữ
RemoveStateNode(*pNode, bSyncClient);  // Bắn gói 135 level = 0
```

**Phase 7 buffs SỐNG qua cái chết:**

| Buff | Kỹ năng | `SaveOnDeath` |
|---|---:|:---:|
| Lắc 10 — Hộ Giáp Phiến | 385 | ✅ |
| Lắc 10 — Ngũ Hành Thạch | 386 | ✅ |
| Lắc 10 — Ma Đao Thạch | 387 | ✅ |
| Ngọc Trúc Mai Hoa (tháng) | 476 | ✅ |
| Chiến Ý (Tống Kim) | 395 | ✅ |
| Tần Lăng Chướng Khí | 1412 | ✅ |
| Dạ Minh Châu (giải độc) | 1413 | ✅ |

**=> Sau khi chết, KHÔNG phải dùng lại lắc 10 hay Ngọc Trúc Mai Hoa.**

**Chỉ 2 kỹ năng môn phái sống qua cái chết (Phase 6):**
- `784` Tụ Nguyên Thuật (`IsNoClearOnDeath=1`)
- `846` Tung Hạc Công (Cái Bang Côn, cấp 120, duration 3600s, `IsNoClearOnDeath=1`)

**Aura:** `m_ActiveAuraID` là trường trên NPC, KHÔNG phải trạng thái → sống sót; server đắp lại hiệu ứng trong 2 giây sau hồi sinh.

### 13.4 Cái thực sự mất khi chết

- Vị trí (bị dời về điểm hồi sinh)
- Bảng thực thể trong tầm nhìn (`applyWorldSync` xoá khi đổi map)
- Mục tiêu chiến đấu, lệnh chạy đang bay (`combatGeneration++`)
- Lượt tham gia (chỉ BHD — **không phục hồi được**)

### 13.5 Trình tự sau khi hồi sinh (Phase 6 DeathFSM)

```text
OnRevived(now):
    1. epoch đã tăng từ lúc chết; mọi state đang StateUnknownAfterDeath
    2. GIỮ NGUYÊN đồng hồ hồi chiêu — server KHÔNG xoá CD khi chết
    3. chuyển Combat sang Recovering, đứng yên
    4. chờ hết StateSyncWindow (3 giây) để gói 135 tới đủ
    5. StateUnknownAfterDeath còn lại → StateAbsent
    6. gửi 107 chọn lại vòng sáng (MỘT LẦN)
    7. đắp lại các buff mà ledger nói StateAbsent, theo thứ tự bản thân → lan đội
    8. Recovering kết thúc khi:
         - đã ở trạng thái chiến đấu (thấy gói 80 của chính mình), VÀ
         - mọi buff bản thân StateAbsent đã có ACK, VÀ
         - (nếu PartyBuffGate mở) mọi buff lan đội đã có ACK
    9. chỉ khi đó mới quay lại chọn mục tiêu và thi triển chiêu đánh
```

**Bước 2 dễ làm sai nhất.** Không có gì trong `KNpc` xoá `dwNextCastTime` khi chết. Xoá đồng hồ phía bot sau hồi sinh nghĩa là bắn ngay một loạt chiêu và ăn một loạt mã `15 CDERR`.

### 13.6 Vòng lặp chết đi chết lại

Chết `DeathBurstLimit` lần (mặc định 3) trong `DeathBurstWindow` (mặc định 3 phút):
1. Tắt giao tranh trong `CombatCooldownAfterDeaths` (5 phút)
2. Trả toàn quyền di chuyển cho Follower (bám theo chủ PT, không đánh)
3. Ghi `COMBAT_SUSPENDED_DEATH_LOOP`

### 13.7 DeathFSM — Bằng chứng và chuyển trạng thái

```text
UNKNOWN
  -> ALIVE_STABLE      (self NPC ID known, full sync, HP > 0, doing sống)
  -> DEATH_OBSERVED     (opcode 90 self, hoặc full sync HP=0 + death doing)
  -> DEAD_HOLD          (không cast, không aura, không movement)
  -> REVIVE_OBSERVED    (opcode 137 self)
  -> AWAIT_SELF_SYNC    (chờ position/HP/doing ổn định)
  -> RECONCILE_STATES   (skill → persistent → aura → buff → cooldown → movement)
  -> REGROUP            (nhả movement token, Follower/Combat nhận lại)
  -> ALIVE_STABLE

Bất kỳ -> DISCONNECTED -> UNKNOWN (sau reconnect)
```

**Bằng chứng chết:**
- Opcode `90` (5 byte): `npcID == SelfID()` — **chắc chắn**
- Opcode `79/80`: `byDoing == do_death (10)` — lưới an toàn
- `CurrentLife=0` trong packet 80 **chưa đủ** → đánh dấu `suspectedDead`, chờ confirmation

**Bằng chứng hồi sinh:**
- Opcode `137` (6 byte): `npcID` + `type`
- Opcode `79/80`: `byDoing` rời `do_death`
- Opcode `73`: hồi sinh ở thành → đổi map

### 13.8 Invariant bắt buộc (Phase 6)

1. `dead || recovering => castGateClosed`
2. Mỗi death generation chỉ chạy side effect hủy MỘT LẦN
3. ACK/reject generation cũ không thể hoàn tất attempt generation mới
4. State passive hoặc save-on-death KHÔNG được rebuff khi chỉ đang `UNKNOWN/PRESUMED_PERSISTENT`
5. State level 0 LUÔN thắng snapshot present cũ
6. Không resume combat trước self HP/map/position/doing authoritative
7. Không giữ route, target lease hoặc spatial generation qua map change
8. Không coi opcode 82 là death
9. Không reset mọi cooldown về ready khi chết
10. Workflow admin/item tiếp tục theo receipt/authoritative state, không theo "đã gửi"

### 13.9 Combat State Machine (Phase 6)

```text
        ┌──────────────────────────────────────────────┐
        │                                              │
   [Disabled] ──bật cấu hình──> [Idle] <──────────── [Recovering]
                                  │  ^                     ^
                    có mục tiêu   │  │ hết mục tiêu        │ hồi sinh + state window
                                  v  │                     │
                              [Engaged] ──── chết ────> [Dead]
                                  │  ^
                     cần STATE_PREP│  │ buff xong
                                  v  │
                              [Buffing]
```

| Trạng thái | Quyền di chuyển | Sinh gói gì |
|---|---|---|
| `Disabled` | Follower | không |
| `Idle` | Follower | không |
| `Buffing` | Combat (đứng yên) | 77 (buff), 107 |
| `Engaged` | Combat | 77 (đánh), lệnh chạy áp sát |
| `Dead` | không ai | không |
| `Recovering` | Combat (đứng yên) | 77 (buff), 107 |

**`Buffing` đứng yên.** Buff không cần vị trí, và đứng yên tránh lệnh chạy và lệnh thi triển tranh nhau `m_eDoing` phía server.

### 13.10 Task bị CHẶN trong Combat (Phase 6)

Khi `CombatGate.CanStartItemWorkflow == false` (engaged):
- equip tự động
- repair
- craft/forge/exchange
- trade
- mua/luyện mật tịch
- mua/đeo trận pháp
- xin/grant tài nguyên có bước item tiếp theo
- skill point allocation (chỉ khi KHÔNG combat)
- book/formation workflows

**Workflow đã commit trong combat:** giữ priority 70/80 (cao hơn combat 60), combat KHÔNG preempt. PartyBrain đánh dấu thành viên `not_combat_ready`. Sau workflow hoàn tất/timeout, combat mới lấy quyền.

### 13.11 Vòng sáng — KHÔNG có cổng đủ người

```text
full_party_gate = false, KHÔNG có ngoại lệ nào cho kind = aura
```

Aura là trường trên NPC, server tự áp lại mỗi 2 giây. Chờ đủ người rồi mới bật **không thêm được gì**.

**Aura activation — theo sự kiện, không theo tick:**
```text
allocation committed      -> chọn một lần
mật tịch cao vừa cấp    -> chọn một lần
bot vừa hồi sinh         -> chọn một lần
cờ cấm vòng sáng bị gỡ   -> chọn một lần
vào game / đổi map       -> thử lại có giới hạn
```

**11 aura bắt buộc theo nhánh:**

| Route | Aura | ID |
|---|---|---:|
| Đao Thiếu `1:1` | A La Hán Thần Công | `25` |
| Tụ Tiễn `3:2` | Tôi Độc Thuật | `61` |
| Đao Độc `4:1` | Vô Hình Cổ | `78` |
| Nga My `5:2` | Thiên Phật Thiên Diệp | `109` |
| Kiếm Thúy `6:1` | Tuyết Ánh Hồng Trần | `116` |
| Côn Cái `7:2` | Minh Sát Thu Hào | `1254` |
| Khí Võ `9:1` | Chân Vũ Thất Tiệt | `164` |
| Đao Côn `10:1` | Vô Nhân Vô Ngã | `855` |
| Kiếm Côn `10:2` | Lôi Đình Quyết | `857` |
| Chùy Minh `11:1` | Kim Qua Thiết Mã | `201` |
| Khí Đoàn `12:2` | Bắc Minh Thần Công | `228` |

### 13.12 Buff đồng đội — Cổng đủ người

`PartyBuffGate` chỉ mở khi:
- roster đúng bằng configured full size (mặc định 6)
- AND tất cả online và còn sống
- AND cùng SubWorldID
- AND vị trí mọi thành viên còn tươi
- AND mọi người nhận nằm trong recipient range
- AND không ai đang chuyển map
- AND bản thân không có cast đang chờ

**Ngoại lệ:** heal khẩn cấp Nga My (`98`, `110`) được phép cứu thành viên sống dù roster chưa đủ.

### 13.13 `861` Thánh Hỏa Lệnh Pháp — Bẫy nghiệp vụ

Thời lượng `3→9s`, hồi chiêu `30s`, `NoClearCDSkill` → vòng lặp buff vô tận nếu nằm trong rotation.

**Luật:**
1. `861` KHÔNG có dòng nào trong `rotations.csv`
2. Chạy trong đường riêng `STATE_PREP`, chỉ khi `StateAbsent` (không phải `StateUnknown`)
3. Không đặt `readyAt = now` sau chết
4. Dùng `OncePerLifeEpoch`, tuyệt đối không thử mỗi nhịp

### 13.14 Cooldown qua tử vong

- Cooldown đã ACK trước chết → **tiếp tục đến deadline**
- Cast gửi trước chết nhưng ACK muộn → có thể ghi cooldown deadline
- Cooldown chưa biết sau reconnect → `UNKNOWN`, không ready ngay
- **KHÔNG có bằng chứng chết reset mọi cooldown**

### 13.15 Leader death và acting leader

- Không đổi `activityEpoch`
- Không đổi lane hoặc objective
- Acting leader chọn theo `(alive, same map, combat-ready, office/party rank, stable playerID)`
- Leader cũ quay lại thì không giành movement ngay; chỉ nhận lại ở safe boundary
- PartyBrain ngừng mở target mới sau grace ngắn
- Thành viên tactical melee lùi về anchor an toàn

### 13.16 Rotation và Buff khi có người chết (Phase 6)

**Full-party buff policy:** Điều kiện buff cả đội thành false ngay khi:
- offline/unknown
- dead/recovery
- khác map/subworld
- ngoài recipient range
- team generation không khớp

**Emergency heal:** Tách khỏi full-party pre-buff:
- Healer đang sống có thể cứu member còn sống HP thấp dù party chưa đủ buff
- Không target người chết (trừ revive skill hợp lệ)
- Người vừa revive phải có HP/self sync authoritative trước khi heal

**Ai chịu trách nhiệm rebuff:** Mỗi state có `BuffResponsibility` duy nhất theo party generation. Chỉ caster được phân công mới lập plan. 6 bot không đồng thời quyết định "buff đang thiếu".

**CastFSM trong combat:**
```text
READY -> VALIDATE_SKILL -> VALIDATE_TARGET -> WAIT_RANGE -> SEND_77
     -> WAIT_RESULT -> ACK_93 / FAIL_89 / TIMEOUT
     -> COMMIT_COOLDOWN / APPLY_REASON / RECONCILE -> READY
```

**Hàng rào cast tại SEND_77:**
- self sống và không revive pending
- opcode 217 không cấm toàn bộ skill
- skill đã học, level > 0 và không bị forbid riêng
- không có cast khác in-flight
- cooldown hiệu lực đã hết
- đủ MP/HP/stamina bảo thủ
- target đúng relation, sống, cùng map, còn trong snapshot TTL
- khoảng cách nằm trong vùng cast có safety margin
- movement owner đã bàn giao vị trí ổn định cho combat

**Failure reasons quan trọng:**
| Reason | Xử lý |
|---:|---|
| 3 NOTARGET | Bỏ target, chọn lại |
| 4 NOMANA | Hạ skill cost, chờ tài nguyên |
| 9 TARGETERR | Bỏ target |
| 13 FORBITSKILL | Đánh dấu forbidden, không spam |
| 15 CDERR | Đẩy readyAt, chờ ACK/state mới |
| 16 RADIUSERR | Movement đưa vào vùng cast an toàn |

**Bảng rebuff sau chết (Phase 6):**

| Route | State prep cần kiểm tra | Hành động sau revive |
|---|---|---|
| Đao Thiếu | `820` | chờ state sync; cast nếu absent; reselect aura `25` |
| Thương Thiên | `46` | cast nếu absent |
| Tụ Tiễn | aura `61` | reselect bounded |
| Đao Độc | aura `78` | reselect bounded |
| Nga My | aura `109` | select ngay sau self sync; emergency heal vẫn policy riêng |
| Kiếm Thúy | `840`, aura `116` | state check + aura reselect |
| Đao Thúy | `115`, `842` | state check; không cast dồn cả hai cùng tick |
| Chưởng Cái | `132` | state check |
| Côn Cái | `132`, `846`, aura `1254` | `846` no-clear-on-death: chỉ cast nếu absent |
| Khí Võ | `161`, aura `164` | state check + aura reselect |
| Đao Côn | `697`, `180`, aura `855` | state check + aura reselect |
| Kiếm Côn | `177`, aura `857` | state check + aura reselect |
| Chùy Minh | aura `201` | reselect bounded |
| Kiếm Minh | `861` | giữ cooldown thận trọng; chỉ cast khi absent |
| Chỉ Đoàn | `219` | state check; giữ CD ledger |
| Khí Đoàn | `230`, aura `228` | state check + aura reselect |

### 13.17 Movement ownership qua tử vong

```text
LIFECYCLE(100) > TELEPORT(90) > ONBOARD(80) > ITEM_WORKFLOW(70) >
COMBAT(60) > FOLLOW(40) > SPREAD(20) > WANDER(10)
```

Khi self chết: Lifecycle preempt mọi lease; Combat hủy cast/target; Follower không chạy tới leader.

Sau revive: khởi đầu ở `GROUP_FOLLOW`; chỉ chuyển `TACTICAL_MELEE` khi Combat tái acquire movement lease với target lock/leash hợp lệ.

---

## 14. Dữ liệu tham chiếu

### 14.1 File CSV (sinh tự động)

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\docs\phase7_Claude\data\gen-phase7-data.ps1
```

| File | Nội dung |
|---|---|
| `activity-schedule.csv` | Lịch đầy đủ từ GS và GC |
| `boss-spawns.csv` | 144 điểm spawn boss 55/75/95 |
| `event-maps.csv` | Map Phase 7 |
| `phi-phong-catalog.csv` | 241 biến thể Phi Phong |
| `potion-catalog.csv` | Thuốc từ `medicine.txt` |
| `sustain-food-catalog.csv` | Thực phẩm có `lifegrow_v` |
| `tongkim-pingyuan-anchors.csv` | 138 mốc Tống Kim |

### 14.2 Định dạng trap

```text
trap/to_<đích>.txt  -- 2 cột TRAPX/TRAPY (toạ độ MPS)
```

---

## 15. Thứ tự Triển khai

1. **Snapshot authoritative:** giờ server, event window, vitals, state effect, inventory, location/team
2. **Server operations:** NHHT, Lắc 10, Ngọc Trúc, thuốc; idempotency, quota, audit
3. **ActivityDirector + state epoch + death invariant**
4. **Sustain/retreat** trước khi bật PK
5. **Phi Phong + consumable login** trong safe-zone, rollout nhỏ
6. **Boss → Tống Kim → Tần Lăng → Bạch Hổ Đường** theo thứ tự tăng dần rủi ro
7. Chỉ mở **300 bot** sau soak test

---

## 16. Kiểm thử và Vận hành

### 16.1 Log bắt buộc

| Sự kiện | Trường |
|---|---|
| `SERVER_CLOCK_OK` | `server_time`, `skew_ms`, `rtt_ms` |
| `SERVER_CLOCK_JUMP` | `old`, `new`, `delta_s`, `activity_epoch` |
| `SERVER_CLOCK_REJECT` | `raw_hex` |
| `SERVER_CLOCK_STALE` | `last_sync_s` |
| `ACTIVITY_WINDOW` | `activity`, `period_key`, `opens_at`, `closes_at`, `priority` |
| `ACTIVITY_PHASE` | `activity`, `from`, `to`, `reason`, `deadline` |
| `TK_REGISTER_OK` | `signup_map_id`, `x`, `y` |
| `TK_REGISTER_REFUSED` | `reason` |
| `TK_ADVANCE` | `lane`, `waypoint_index`, `enemies_near` |
| `BOSS_ASSIGNED` | `tier`, `map_id`, `rally_x/y` |
| `BOSS_SIGHTED` | `template_id`, `npc_id`, `map_id` |
| `BHD_REGISTER_OK` | `gate`, `map_id`, `entry_x/y` |
| `BHD_DEATH_ELIMINATED` | `floor`, `map_id`, `killer` |
| `TSH_FLOOR` | `from_map`, `to_map`, `floor` |
| `TSH_HARDWARE_LIMIT` | `kicked_to_map` |

### 16.2 Công tắc dừng khẩn

| Công tắc | Hiệu ứng |
|---|---|
| `ACTIVITY_ENABLED = false` | Director về `IDLE`, mọi task hoạt động `NOT_APPLICABLE` |
| `CLOCK_SYNC_REQUIRED = true` | Mất clock → `WAITING_DATA` cho mọi task hoạt động |
| `BHD_ENABLED = false` | Bỏ BHD, ưu tiên về Tống Kim |
| `BOSS_ENABLED = false` | Bỏ boss, giữ 3 hoạt động kia |

### 16.3 Kịch bản kiểm thử

| ID | Kịch bản | Kỳ vọng |
|---|---|---|
| K01 | Đồng hồ server mất 20 phút | Mọi task hoạt động `WAITING_DATA`, task bảo trì `WAITING_DATA` |
| K02 | Tống Kim + BHD cùng khung 21:00–21:55 | BHD ưu tiên 100, Tống Kim bị bỏ |
| K03 | Bot chết trong Tống Kim | `RECOVER` → chạy bộ về waypoint, không dùng Càn Khôn Phù |
| K04 | Bot chết trong BHD | `SETTLE` → về đại điện, `DONE_FOR_PERIOD` |
| K05 | Bot chết trong Tần Lăng tầng 5 | Tự hồi sinh tầng 3, leo lại |
| K06 | BHD cổng chính đầy | Thử cổng phụ cùng bang |
| K07 | 300 bot cùng lúc báo danh Tống Kim | Server cân bằng phe, tối đa 150/phe |
| K08 | Boss 55 không thấy trong 5 phút | Kết luận `BOSS_TIER_UNAVAILABLE` |
| K09 | Phi Phong slot 00:10 rơi vào Tống Kim | Hoãn tới sau Tống Kim |
| K10 | Leader chết giữa Tống Kim | Acting leader tự nhận, team tiếp tục |

---

## 17. Cấm và Lưu ý Triển khai

### 17.1 Tuyệt đối KHÔNG

- Tăng `Bot.generation` khi chết
- Dùng đồng hồ máy bot thay `c2s_daytime_req`
- Thêm lease thứ 5
- Thêm epoch thứ ba
- Gỡ chốt panic `FAILED_SAFE`
- Nới `taskDependencySatisfied`
- Tự động sửa Lua/GameServer
- Tạo/sửa file test
- Bắt buff lại sau mỗi lần chết (đốt vật phẩm, spam GS)
- Đổi `EventConflictPolicy` mà không kiểm `Active` nghĩa thật
- Dùng opcode `133` làm cast ACK (chỉ `93` mới là ACK)
- Coi "đã gửi packet" = "thành công" (phải chờ receipt/authoritative state)
- Hardcode cooldown từ `skill.txt` alone (phải dùng Lua `skill_mintimepercast_v`)
- Để 6 thành viên scan độc lập (1 PartyBrain per team)
- Dùng `time.Sleep` cho FSMs
- Reset cooldown khi chết (giữ `nextReadyAt` bảo thủ)
- Recast `846 Tung Hạc Công` sau chết nếu chưa chứng minh absent
- Dùng thao tác generic `AddFightSkillPoint`, `AddItem`, `EXEC_LUA` (phải dùng typed operations)
- Poll protocol cho HP/MP/position/skill/inventory trong combat (tất cả từ broadcast)
- Dùng `nAntiBotKey=111` (stale comment; dùng `107` cho aura, `0` cho key)
- Bao gồm `1662 Ám Hương` trong build/rotation (orphan row)
- Bao gồm `866 Sơ Ảnh` trong Khí Đoàn build (business policy exclusion)
- Dùng float cho HP sort keys (integer only)
- Coi ViewEquip unknown = Phi Phong rank 0 (dùng median neutral)
- ViewEquip trong combat (feature flag OFF mặc định)
- Dùng `Sort.Slice` với time-dependent comparators
- Gửi packet 107 mỗi 2 giây (server tự áp aura, bot chỉ gửi theo sự kiện)
- Cast `STATE_PREP` khi state đang `UNKNOWN` (chỉ cast khi `MISSING`)
- Bỏ qua `StateLedger` rồi tự quyết định buff thiếu hay còn
- Đặt `full_party_gate = true` cho aura (từ chối build)
- Spam buff khi `StateUnknown` (chờ verification window trước)

### 17.2 Phase 6 Implementation Decisions (phải giữ nguyên)

| ID | Quyết định | Lý do |
|---|---|---|
| D01 | `skill.txt.Kind` là sparse category, KHÔNG phải cast style | Canonical data giữ `skill_kind`, đọc `SkillStyle` vào `skill_style` |
| D02 | Team scope là policy rõ ràng, KHÔNG phải style suffix | `SkillStyle=*ally` không chứng minh recipient; phải kiểm `StartSkillId` children |
| D03 | Opcode 97 observation-only | Authoritative skill state từ opcode `217` |
| D04 | Opcode 89 không đảm bảo cho mọi rejection | Timeout là terminal riêng; absence ≠ success |
| D05 | Packet hazards vẫn capture-gated | Opcode 135 có trailing byte; opcode 90 có thể 9 byte nếu `_DEATH_EVENT` |
| D06 | Reuse scheduler metrics hiện có | Không tạo duplicate counters/schedulers/arbiters |
| D07 | Lifecycle generation là combat-local | Death/map changes KHÔNG increment bot generation |

### 17.3 Phải làm trước khi viết code

1. Xác minh `c2s_daytime_req` bằng bắt gói thật
2. Kiểm `LimitTanLang` trên server thật
3. Kiểm `Mission_Battle_CheckNumAccount` trên server thật
4. Xác minh các file trap của map 1536–1540 có trong `mapdata.db`
5. Xác minh template Chiêu Thư Tống Kim trong `scriptitem.txt`

### 17.4 Build manifest

Mọi file Lua/setting GS/GC được thêm hoặc sửa phải được liệt kê đồng thời ở ba vị trí trong `build/build-loginprobe.bat`: preflight `$files`, package-copy `$files`, và `$expectedScripts`.

Sau khi chạy build, đối chiếu path và SHA-256 giữa source `Sever\...` với package `build\bot-platform\Sever\...`. Thiếu file hoặc lệch hash = build failure.

---

> **Tài liệu này là nguồn duy nhất. Không có tài liệu "chuẩn" nào khác. Mọi quyết định triển khai phải dựa trên bằng chứng từ source code (`old_src`, `Sever`) và dữ liệu máy đọc (`data/*.csv`).**
