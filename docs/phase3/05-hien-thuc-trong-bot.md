# Hiện thực trong bot

## 1. Package mới

| Package | Việc |
|---|---|
| `bot-runtime/gsscript` | Codec giá trị Lua; khung `c2s_scriptcall`/`s2c_scriptcall`; **allowlist** hàm dựng cho từng lệnh KinCmd/TongCmd/**RelationCmd**; kiểu ID riêng (`PlayerID`, `KinID`, `KinMemberID`, `TongID`, `Camp`) |
| `bot-runtime/gskin` | Parse `s2c_kin` (BASEINFO / KINSTATE / CLIENTEXCUTE), dựng gói xin lại `c2s_kin` |
| `bot-runtime/gstong` | Parse `s2c_tong` (BASEINFO / ALL_KIN_INFO), dựng hai gói xin `c2s_tong` |
| `bot-runtime/gsdialog` | Dựng `c2s_dialognpc` (106) |
| `bot-runtime/organization` | Catalog tộc/bang, coordinator dùng chung, hai FSM |
| `botbehavior/traveler.go` | Đi Dương Châu bằng Xa Phu rồi đứng vào chỗ quanh NPC Đặc sứ |
| `botbehavior/organizer.go` | Cầu nối một phiên với coordinator |

## 2. Package đã sửa

| File | Thay đổi |
|---|---|
| `gsteam/team.go` | `BuildCreate`, `BuildInvite`, `BuildInviteByName`, `BuildDismiss` |
| `gschar/state.go` | Đọc **bạc** từ `CURPLAYER_SYNC` offset 40 và `s2c_syncmoney`; đọc **phe** từ `KNPC_SYNC` |
| `gsworld/tracker.go` | `Entity.TemplateID` / `Entity.Kind`; `NearestByTemplate` |
| `accounts` + `accountvault` | Cột `Tộc phó` → `KinAssistantName`, xuyên suốt parser, vault, hash, dữ liệu nhúng |
| `botbehavior/team.go` | `TeamID()`, `MemberNames()`, `SetInviteGate()` |
| `botbehavior/follow.go` | Không bám theo khi **chính mình là đội trưởng** |
| `botbehavior/config.go` | Nhóm cấu hình `Organization*` |
| `grantqueue` | Dòng `v2`, `RequestCash`, id yêu cầu có boot id |
| `tools/loginprobe` | Coordinator singleton, số thế hệ phiên, `initOrganization` |
| `build/bot-platform/Sever/Gameserver/script/botai/bot_item_grant.lua` | Hiểu `v2`, thêm nhánh `CASH` |

## 3. Ai sở hữu cái gì

Vấn đề then chốt của phase này không phải giao thức mà là **quyền điều khiển di chuyển**.

Thứ tự trong `Bot.Tick`:

```text
heartbeat
team (trả lời lời mời)
onboarding                      -- ưu tiên tuyệt đối khi đang chạy
equipper                        -- không tranh di chuyển
organization                    -- giữ di chuyển khi và chỉ khi là NGƯỜI CHỦ TRÌ
follower / spreader / wander
mover (thực thi)
```

`Organizer.Tick` trả về `true` chỉ trong hai trường hợp:

- `Plan.Travel` — người chủ trì đang đi Dương Châu;
- `Plan.Hold` — người chủ trì đã tới nơi và phải đứng yên chờ.

**Người tham gia không bị giữ.** Họ đang ở cùng tổ đội với người chủ trì, nên `Follower` sẵn có tự làm phần còn lại: thấy đội trưởng đổi map thì xin Càn Khôn Phù, dịch chuyển tới, rồi bám theo vào đội hình quanh NPC. Đây là lý do phase này không cần viết logic di chuyển cho ba người còn lại.

### 3.1. Một lỗi phải sửa vì phase này

`Follower.Tick` trước đây không có nhánh "chính mình là đội trưởng". Khi bot tự tạo tổ đội, nó tra chính mình trong `World`, thấy khoảng cách bằng 0 nên tưởng đã tới nơi và gọi `Mover.Stop` mỗi nhịp — tức là tự khoá chân mình vĩnh viễn. Lỗi này không lộ ra ở các phase trước vì bot luôn được người khác mời vào đội, chưa bao giờ tự làm đội trưởng.

### 3.2. Cổng nhận lời mời tổ đội

Trong lúc một nhân vật thuộc đội hình nghi thức đã đóng băng, `TeamState` chỉ nhận lời mời từ đúng người chủ trì (`Coordinator.AllowTeamInvite`). Ngoài lúc đó, hành vi cũ giữ nguyên.

## 4. Coordinator

Một instance cho cả tiến trình, dựng ở `loginprobe/runtime.go`.

```text
Register(role, generation)                  khi phiên vào game
Plan(role, snapshot, now) -> Plan           mỗi nhịp Tick
ObserveKinState / ObserveKinRoster
ObserveTongBase / ObserveTongKins           khi packet về
OnKinInvite / OnTongInvite                  khi callback về
AllowTeamInvite(role, inviter)              cổng lời mời PT
DrainEvents()                               log có cấu trúc
Unregister(role, generation)                khi phiên kết thúc
```

Hai quy tắc:

1. **Coordinator không giữ socket.** Nó trả về gói, phiên tự gửi. Không có goroutine lạ nào chen gói vào giữa luồng của một phiên khác.
2. **Mỗi nhịp tối đa một việc.** `Plan` trả về một `Plan` duy nhất; không dồn cả chuỗi lệnh vào một nhịp.

`generation` tăng mỗi lần một phiên vào game. Ảnh chụp và lời mời của thế hệ cũ bị bỏ, nên một phiên vừa rớt không ghi đè lên phiên vừa nối lại.

## 5. Điểm dễ sai đã xử lý

| Điểm | Xử lý |
|---|---|
| `Member2Regular` không tăng `KinDataVer` | Mỗi lệnh đi kèm luôn một gói xin lại với `dataVer = -1`. Không làm vậy thì roster trong tay bot mãi thấy figure 4 và bot gửi lại vô hạn |
| "Hết việc" ≠ "xong" | `DONE` chỉ chốt khi mọi nhân vật cấu hình đã trong tộc, hoặc tộc chạm cap server. Người còn thiếu phần lớn chỉ đang offline; chốt sớm là tộc trưởng ngừng quan sát vĩnh viễn |
| PT thừa/thiếu người | `teamMatches` so **bằng nhau**, không phải bao hàm. Thừa một người lạ nghĩa là người đó vào tộc cùng nhóm sáng lập và nhận luôn figure chính thức |
| Ép enum chức vụ | `ServerTongFigure` là chỗ duy nhất được chuyển đổi; `assistantID = 2` hard-code trong hàm dựng |
| ID dùng lẫn | Kiểu Go riêng cho từng loại ID; trình biên dịch chặn |
| Bổ nhiệm nhầm bang | Bot tự chứng minh `targetKin` có trong `ALL_KIN_INFO` của chính bang mình, vì server bỏ kiểm tra đó |
| Lời mời lạ | Bốn điều kiện phải khớp; không khớp thì bỏ qua và ghi `ORG_INVITE_REJECTED` với lý do |
| Tạo tộc gửi hai lần | Hết giờ thì xin lại `KINSTATE` rồi mới chọn lại đội hình. Không gửi lại ngay — tiền bị trừ hai lần nếu lần đầu thực ra đã thành công |

## 5.1. Thao tác Team từ Thẻ Admin (bổ sung)

Sau lần chạy thật đầu, thêm một mục quản trị vào menu "Điều khiển Bot AI" của `admincard.lua`: xem và giải tán các PT nghi thức lập tộc/lập bang đang hoạt động.

| Việc | Chỗ | Chiều |
|---|---|---|
| `Coordinator.TeamSummaries()` | `organization/coordinator.go` | Liệt kê mọi kin/tong đang ở trạng thái `buildParty..waitSync` kèm đội hình đã đóng băng |
| `Coordinator.RequestTeamDismiss(kind, name)` | `organization/coordinator.go` | Đặt cờ `pendingLeaveTeam` cho từng thành viên trong đội hình, đưa kin/tong về bước chờ chọn lại |
| `roleState.pendingLeaveTeam` | `organization/registry.go` | Cờ một-lần: `Coordinator.Plan` trả `BuildLeave()` ngay khi thấy cờ này, ưu tiên trên cả `ActionInterval` |
| `tools/loginprobe/teamstatus.go` | mới | Ghi định kỳ (5 giây) `org_teams.tsv` vào `bot-control`, để Lua đọc mà không cần hỏi qua gói tin |
| `ActionTeamDismiss` | `controlqueue/command.go` | Lệnh mới `TEAM_DISMISS`, target dạng `KIN:<tên>` / `TONG:<tên>` |
| `botController.DismissTeam` | `tools/loginprobe/controller.go` | Phân giải target, gọi `RequestTeamDismiss` |
| `admincard.lua` (`$GS`) | đã sửa, đang chạy | Mục "Thao tác với Team": đọc `org_teams.tsv`, xác nhận, gửi `TEAM_DISMISS` |

Giải tán ở đây nghĩa là **mọi thành viên đang có phiên bot sống rời PT** (`BuildLeave`), không phải giải tán tộc/bang thật đã tồn tại trên server — chỉ tác động tới PT nghi thức tạm thời còn đang đóng băng. Xem chi tiết giao thức Go↔Lua ở [../gameserver-scripts.md](../gameserver-scripts.md).

## 6. Cấu hình

`BOT_ORGANIZATION` chỉ dựng observer/planner. Mọi capability có thể phát lệnh đều phải bật riêng; thiếu key nghĩa là tắt.

| Biến | Mặc định | Ý nghĩa |
|---|---|---|
| `BOT_ORGANIZATION` | `false` | Dựng observer/planner tổ chức; không tự bật mutation |
| `BOT_ORG_TEAM` | `false` | Dựng và duy trì PT theo catalog |
| `BOT_ORG_CREATE` | `false` | Cho phép `CreateKin` / `CreateTong` |
| `BOT_ORG_INVITE` | `false` | Mời + tự chấp nhận |
| `BOT_ORG_PROMOTE` | `false` | Chuyển chính thức |
| `BOT_ORG_OFFICE` | `false` | Bổ nhiệm tộc phó / phó bang chủ |
| `BOT_ORG_TRAVEL` | `false` | Tự đi Dương Châu |
| `BOT_ORG_CASH_GRANT` | `false` | Xin cấp bạc |
| `BOT_ORG_FRIENDSHIP` | `false` | Mọi thành viên cùng tộc tự kết bạn (hảo hữu) với nhau — [03 §8](03-luong-lap-toc.md#8-hảo-hữu-giữa-thành-viên-cùng-tộc) |
| `BOT_ORG_REPLACE_OFFICE` | `false` | Cho phép thay người đang giữ chức vụ |
| `BOT_ORG_REQUIRE_YANGZHOU` | `true` | Bắt buộc đứng ở Dương Châu trước khi tạo |
| `BOT_ORG_KIN_PARTY_SIZE` | `1` | Số người tối thiểu trong PT lập tộc (1..6) |
| `BOT_ORG_TONG_PARTY_SIZE` | `3` | Số tộc trưởng PT lập bang (3..6) |
| `BOT_ORG_SERVER_KIN_CAP` | `42` | `MEMBER_LIMITED` của server |
| `BOT_ORG_KIN_MIN_LEVEL` | `50` | Cấp tối thiểu lập tộc |

**Không** cấu hình được: server figure, tên hàm RPC, mốc bạc. Server không kiểm khoảng hợp lệ của chúng nên một giá trị sai lọt từ file cấu hình sẽ gán chức vụ bừa hoặc cấp tiền sai.

Lúc khởi động in một dòng kiểm toán, không chứa tài khoản hay mật khẩu:

```text
ORGANIZATION_OK roles=300 kins=8 tongs=2 assistants=8 largest_kin=42 kin_party=1 tong_party=3 server_kin_cap=42 team=true create=true invite=true promote=true office=true travel=true cash=true friendship=true
```

## 7. Log

Đọc log là cách duy nhất kiểm chứng lần chạy thật, nên mọi bước đều có dấu vết.

| Sự kiện | Khi nào |
|---|---|
| `ORG_STATE_CHANGE` | FSM đổi bước, kèm lý do |
| `ORG_STATE` | Trạng thái coordinator giao cho một nhân vật |
| `ORG_PARTY_SELECTED` / `ORG_PARTY_RELEASED` | Đóng băng / huỷ đội hình |
| `ORG_TRAVEL_*` | Từng bước của chuyến đi: thấy Xa Phu, mở hộp thoại, chọn map, tới nơi |
| `ORG_CASH_REQUESTED` | Xin cấp bạc, kèm số hiện có |
| `ORG_KIN_CREATE_SENT` / `_TIMEOUT` | Gửi và hết giờ tạo tộc |
| `ORG_KIN_SYNC` / `ORG_KIN_ROSTER` | KINSTATE và BASEINFO nhận được |
| `ORG_TONG_SYNC` / `ORG_TONG_KINS` | Bang và danh sách tộc |
| `ORG_INVITE_SENT` / `_ACCEPTED` / `_REJECTED` / `_EXPIRED` | Vòng đời lời mời, kèm lý do từ chối |
| `ORG_MEMBER_OFFICIALIZE` | Mỗi lệnh chuyển chính thức |
| `ORG_KIN_ASSISTANT_SET` | Bổ nhiệm tộc phó |
| `ORG_TONG_OFFICE_RECONCILE` | Bổ nhiệm phó bang chủ, kèm figure mong muốn và thực tế |
| `ORG_BLOCKED` | Dừng vì lệch cấu hình, một lần cho mỗi lý do |
| `ORG_FRIEND_ADD_SENT` | Gửi `AddRelation_C2S` kết bạn giữa hai thành viên cùng tộc |
| `ORG_PARTY_DISMISSED_BY_ADMIN` | Admin giải tán một PT nghi thức qua Thẻ Admin |
| `ORG_KIN_FULL` / `ORG_TONG_FULL` | Chạm cap, một lần |
| `ORG_CALLBACK` | Mọi callback `Kin:*` / `Tong:*`, kèm tham số đã giải mã |
| `ORG_SCRIPTCALL_DECODE_FAIL` | **Quan trọng nhất khi chạy lần đầu**: kèm hex thô để đối chiếu bảng tag Lua |
| `ORG_PACKET_SENT` | Debug: hex của mọi gói coordinator giao |

Bật `BOT_VERBOSE_LOG=1` để có mức Debug.

## 8. Việc chưa làm

- **Chưa chạy thật.** Bảng tag Lua ngoài `'s'` và `'{'` chưa được server xác nhận; xem [01 §5](01-kiem-chung.md#5-lua-codec--mức-độ-chắc-chắn).
- Không có tuyển người ngoài catalog: không `RecruitmentPublish`, không rao kênh thế giới. Ngoài phạm vi sáu yêu cầu.
- Không tự chọn phe và không tự lên cấp; hai thứ này chặn cứng việc lập tộc, xem [06](06-hang-rao-server.md).
- Trưởng lão chuyên trách (server figure 3..15) không được đụng tới: catalog chỉ có "Trưởng lão" chung, và server không có lệnh hạ an toàn về slot 0.
