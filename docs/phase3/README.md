# Phase 3 — Tự lập tộc và bang hội

Phase này cho bot tự dựng **tổ chức** trong game: tộc (Kin) và bang hội (Tong).

| Tài liệu | Nội dung |
|---|---|
| [01-kiem-chung.md](01-kiem-chung.md) | **Kiểm chứng độc lập**: đối chiếu từng khẳng định với `old_src` và script server đang chạy; chỗ nào tài liệu khảo sát sai |
| [02-payload-protocol.md](02-payload-protocol.md) | Payload chốt: Lua codec, `scriptcall`, `s2c_kin`, `s2c_tong`, tổ đội, hộp thoại NPC, tiền |
| [03-luong-lap-toc.md](03-luong-lap-toc.md) | Luồng lập tộc, mời thành viên, chuyển chính thức, bổ nhiệm tộc phó |
| [04-luong-lap-bang.md](04-luong-lap-bang.md) | Luồng lập bang, mời tộc, bổ nhiệm phó bang chủ, xác minh trưởng lão |
| [05-hien-thuc-trong-bot.md](05-hien-thuc-trong-bot.md) | Kiến trúc code: package mới, file sửa, quyền sở hữu di chuyển, cấu hình, log |
| [06-hang-rao-server.md](06-hang-rao-server.md) | **Hàng rào phía server phải vượt trước khi chạy**: cấp 50, phe, bạc, cap 40 thành viên |
| [07-kiem-thu.md](07-kiem-thu.md) | **Quy trình chạy thử**: chuẩn bị, chuỗi log mong đợi, bảng chẩn đoán, prompt cho session sau |

## Phạm vi

Sáu chức năng được yêu cầu ban đầu, cộng một chức năng bổ sung sau lần chạy thật đầu:

1. Tộc trưởng lập PT với thành viên → tạo tộc (tên tộc lấy từ `data.txt`).
2. Bang chủ lập PT với các tộc trưởng → tạo bang (tên bang lấy từ `data.txt`).
3. Mời thành viên vào tộc khi nó online; phía được mời tự chấp nhận.
4. Mời tộc vào bang khi tộc trưởng của tộc đó online; phía được mời tự chấp nhận.
5. Chuyển thành viên ký danh lên chính thức; bổ nhiệm tộc phó.
6. Bổ nhiệm phó bang chủ; xác minh trưởng lão.
7. **(bổ sung)** Mọi thành viên trong cùng một tộc tự kết bạn (hảo hữu) với nhau — xem [03 §8](03-luong-lap-toc.md#8-hảo-hữu-giữa-thành-viên-cùng-tộc).

**Ngoài phạm vi, cố ý không làm**: rao tuyển kênh thế giới, `RecruitmentPublish`, tự duyệt người chơi lạ. Toàn bộ 300 nhân vật đều là bot trong catalog nên không cần tuyển ngoài; thêm chat vào chỉ tăng bề mặt rủi ro (quota, cấm nói, log lộ tên) mà không giải quyết yêu cầu nào.

## Nguyên tắc

1. **Payload lấy từ `old_src` trước, đối chiếu script server đang chạy sau.** Mọi RPC trong phase này đều đã soi cả hai phía; kết quả ở [01](01-kiem-chung.md).
2. **Trạng thái đồng bộ mới là sự thật.** `Send` không lỗi không có nghĩa là server chấp nhận. Callback `*_C2` chỉ dùng để đánh thức FSM; postcondition luôn là `Kin BASEINFO` / `Tong ALL_KIN_INFO` xin lại đầy đủ.
3. **PT chỉ là công cụ tạm.** Server tự giải tán PT khi `CreateKin`/`CreateTong` thành công. Bot không giữ PT, không biến nó thành cơ chế đi theo.
4. **Không click NPC.** `CreateKin`/`CreateTong` gọi thẳng bằng `scriptcall`; đứng gần NPC chỉ là chính sách của bot, server không kiểm.
5. **Không tự phá.** Bot không bao giờ rời tộc, giải tán bang, hạ chức ai. Lệch cấu hình thì dừng ở trạng thái `BLOCKED_*` và ghi log.

## Trạng thái

Đã code. **Lần chạy thật 1 (2026-08-03): phần tổ chức không chạy** — thiếu
`BOT_ORGANIZATION` trong `build\bot-platform\loginprobe.env`, nên chuỗi lập tộc chưa bắt đầu
được bước nào. Ba việc phải làm trước lần chạy 2, và hai thứ lần chạy đó chưa nói
được gì (trong đó có bảng tag Lua codec), đều ở [07 §0](07-kiem-thu.md).

Ngoài ra phải xử lý các hàng rào ở [06-hang-rao-server.md](06-hang-rao-server.md).
