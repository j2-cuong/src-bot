# Tài liệu bot AI Kiếm Thế (`src-bot`)

| Tài liệu | Nội dung |
|---|---|
| [features.md](features.md) | Bot hiện có chức năng gì + lưu ý từng chức năng |
| [architecture.md](architecture.md) | Kiến trúc, khởi động, build, cấu hình, log |
| [protocol.md](protocol.md) | Giao thức Bishop/GameServer, hệ toạ độ, dữ liệu địa hình, chi phí phía GS |
| [roadmap-team-movement.md](roadmap-team-movement.md) | Kế hoạch: tự nhận PT + di chuyển tự nhiên toàn map |
| [gameserver-scripts.md](gameserver-scripts.md) | **Script Lua trên server** — file nào mới/đã sửa, hàm nào, chép vào đâu |
| [paths.md](paths.md) | **Đường dẫn cố định** — client, server, map, Ghidra, old_src |
| [phase2/](phase2/README.md) | Kế hoạch: gia nhập môn phái, nhận đồ hỗ trợ từ Túi Tân Thủ, mặc lên |
| [phase3/](phase3/README.md) | **Tự lập tộc và bang hội**: PT nghi thức, mời thành viên, chuyển chính thức, bổ nhiệm chức vụ |
| [phase4/](phase4/README.md) | **Chịu tải 300 bot**: điểm đứt gãy logic, phân tích quá tải GC/GS, khắc phục và refactor |
| [phase5/](phase5/README.md) | **Chế tạo, giao dịch, vòng đời trang bị**: craft, trade, cường hoá, sửa đồ |
| [phase6/](phase6/README.md) | **Cộng điểm kỹ năng và thi triển chiêu thức**: tẩy tủy, mật tịch, trận pháp, chọn mục tiêu, quản lý tầm đánh, buff sau khi chết |
| [phase7_Claude/](phase7_Claude/README.md) | **Hoạt động theo lịch và sinh tồn khi PK**: đồng hồ server, Activity Director, Tài Phú/Phi Phong, săn boss, Tống Kim, Tần Thủy Hoàng, Bạch Hổ Đường |
| [phase7_GPT/](phase7_GPT/README.md) | **Handoff production Phase 7 đã cross-audit**: activity gate kế thừa Phase 6, state theo từng actor, consumable/Phi Phong, Boss/Tống Kim/Tần/Bạch Hổ, source catalog và rollout |

**Bot đang là**: tiến trình quản lý tài khoản + đăng nhập tự động, giữ nhân vật online, tự nhận PT, đi lại trong map và bám theo đội trưởng.
**Chưa là**: bot chiến đấu. Không đánh quái, không nhặt đồ, không làm nhiệm vụ, không chat.

```text
src-bot/
|-- bot-platform/
|   |-- bot-runtime/
|   |   |-- accounts, accountvault, machineprotect   # tài khoản + mã hoá
|   |   |-- adminapi, controlqueue, registration     # điều khiển + DB
|   |   |-- bishop                                   # packet đăng nhập
|   |   |-- gsprotocol, gsworld, gsteam, gsmove, gsitem  # giao thức trong game
|   |   |-- gsscript, gskin, gstong, gsdialog        # gọi Lua, tộc, bang, hộp thoại NPC
|   |   |-- gschar, gsskill, gsfaction               # nhân vật, kỹ năng, bảng môn phái
|   |   |-- organization                             # điều phối lập tộc/bang
|   |   |-- botbehavior, botlog                      # hành vi + log
|   |   |-- mapdata                                  # địa hình + đồ thị đường đi
|   |   `-- grantqueue                               # kênh xin vật phẩm
|   |-- data_account/          # data.txt (nhạy cảm)
|   `-- tools/{accountpack,loginprobe,protocolgen,mapdb,mapextract,nativepathcheck}
|-- build/
|   |-- build-loginprobe.bat + loginprobe.env.example
|   `-- bot-platform/          # runtime + cây Sever chứa đúng các Lua cần triển khai
|-- old_src/                   # source game gốc (tham chiếu logic)
`-- docs/
    |-- phase2/                # môn phái + đồ hỗ trợ (kèm data/ sinh tự động)
    |-- phase3/                # tự lập tộc và bang hội
    `-- phase4/                # chịu tải 300 bot: đứt gãy logic, quá tải, refactor
```

**Nguồn tham chiếu khi cần logic game** — đường dẫn cụ thể ở [paths.md](paths.md):

1. `$OLDSRC` — source game **cũ**, chỉ là tham khảo. Dựng packet theo nó và **chạy thử trước**.
2. `$GS\setting`, `$GS\map_publish` — dữ liệu vận hành thật của server đang chạy.
3. Ghidra (`GS.gpr` → `GS1.exe`, `Game.exe`) — **chỉ khi packet dựng từ `old_src` không hoạt động**. Quy trình: [protocol.md §1](protocol.md#1-old_src-là-tham-khảo-không-phải-chân-lý).

**Ràng buộc thiết kế**: GameServer là nút cổ chai của cả hệ thống. Ưu tiên tính sẵn lúc build > tính lúc chạy phía bot > hỏi GS. Chi tiết chi phí: [protocol.md §5.1](protocol.md#51-một-lệnh-di-chuyển-tốn-gì-của-gameserver).

**Có phần chạy trên GameServer**: hai script Lua (`admincard.lua` đã sửa, `bot_item_grant.lua` mới) nằm ngoài repo này. Trước khi dựng lại server, đọc [gameserver-scripts.md](gameserver-scripts.md).

**An toàn**: không đưa credential thật từ `data_account/data.txt` vào tài liệu/log/issue; không sửa tay `embedded_data_generated.go` (chạy `tools/accountpack`); `loginprobe.credentials` và `loginprobe.queue-state.bin` gắn theo máy, không portable.
