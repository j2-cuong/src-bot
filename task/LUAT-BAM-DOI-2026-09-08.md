# Luật bám đội trưởng — bản chốt 2026-09-08

Vận hành chốt trong phiên 2026-09-08. **Luật cũ ghi trong comment code đã BỎ**
(comment `task_adapters.go:1050` "Trên chiến trường KHÔNG bám đội trưởng" và
"đội trưởng chết thì thành viên đứng im tại đó" là luật cũ, không còn đúng —
core đã đổi từ khi một phần state chuyển sang DB).

## Nguyên tắc chung (cả ba sự kiện PK)

1. **Thành viên bám đội trưởng 100%. Không được đi lẻ.**
2. **Đội trưởng chết thì thành viên vẫn phải di chuyển về hướng đội trưởng** —
   không đứng im.

## Khác biệt theo từng hoạt động

| Hoạt động | Thành viên | Đội trưởng | Vận chuyển |
|---|---|---|---|
| **Luyện công** | phù lên sau hoặc chạy lên sau, tuỳ | **Đến nơi là đánh ngay, KHÔNG chờ ai** | được dùng phù |
| **Tống Kim** | bám leader, giữ ô đội hình | đi tuyến, **vừa đi vừa dò địch rồi đánh**; **dừng chờ khi thành viên tụt lại** | CẤM phù — chỉ đi bộ |
| **Bạch Hổ Đường** | bám leader, giữ ô đội hình | như Tống Kim; **dừng chờ khi đội tụt** | CẤM phù. Thành viên CHẾT trong BHĐ thì không tham gia tiếp được → cho **xa phu về thôn** chuẩn bị hoạt động khác |
| **Boss thế giới** | bám leader | **Đến nơi mới đánh** (không vừa đi vừa đánh) | **ĐƯỢC dùng Càn Khôn Phù** để phù về với đội trưởng |

## Ràng buộc kỹ thuật đã kiểm chứng

**Client KHÔNG có nguồn toạ độ đồng đội.** `S2C_TEAM_MEMBER_STATE`
(`old_src/gameworld/include/protocol/kprotocol.h:686`) chỉ mang
`nPlayerId, btOnline, btLevel, dwMapId` — không có x/y. Bot cũng vậy
(`gsteam.Member`). Đó chính là lý do Càn Khôn Phù phải hỏi GameCenter
(`Item.tbQianKunFu:SelectMemberPos` / `FindMember` trong log GC) mới biết đồng
đội đứng đâu.

Hệ quả:

- **Boss thế giới** (được phù): bám 100% ở mọi khoảng cách — không vướng gì.
- **Tống Kim / Bạch Hổ Đường** (cấm phù): khi đội trưởng ra ngoài tầm đồng bộ
  thì thành viên MÙ HOÀN TOÀN, chỉ đi tới được chỗ cuối cùng còn thấy đội
  trưởng. Vì vậy vận hành chốt: **đội trưởng phải dừng chờ** để cả PT luôn nằm
  trong tầm đồng bộ. Đây là cách duy nhất giữ được "bám 100%" khi cấm phù.
- World tracker CÓ giữ toạ độ cuối của đội trưởng; `visibleTeamLeader`
  (`follow.go:479`) chặn vì cổng ĐỘ TƯƠI (`tongKimLeaderFallbackAfter = 15s`)
  chứ không phải vì mất dữ liệu — nên đi theo vết cuối là làm được.

## Hiện trạng ba luồng (đo 2026-09-07)

| | Cơ chế bám leader | Trạng thái |
|---|---|---|
| Bạch Hổ Đường | `patrolTarget` tính ô đội hình quanh leader; mất leader thì `bhd_member_hold_for_leader` | **ĐÃ CÓ** |
| Boss thế giới | `partyFormationPoint` + `formationPointAtDistance`; mất leader thì đi thẳng tới boss | **ĐÃ CÓ** |
| Tống Kim | `tongKimLaneForTeam(camp, teamNumber)` — mỗi thành viên tự đi 9 waypoint của cánh quân theo SỐ HIỆU PT | **THIẾU** |

Số đo trận 21:00–21:45 trên map 1638:

```
movement_owner=FUTURE_TK_MOVE   14.841 dòng  (98,1%)
movement_owner=FOLLOW_LEADER       287 dòng  ( 1,9%)
206/272 char CÓ chạy FOLLOW_LEADER  -> task không chết, nó chỉ thua
```

Luật "thành viên chỉ bám leader" **đã được viết sẵn** ở
`tongkim_movement.go:460-473`, nhưng không kích hoạt vì
`tongKimFollowOwnsMovement` trả false: nó đòi `visibleTeamLeader` với hạn tươi
15 giây, mà trên chiến trường 300 người đội trưởng gần như luôn ngoài tầm; hết
`tongKimLeaderLostGrace = 20s` là trả làn về tuyến.

## Việc phải làm

1. `tongKimFollowOwnsMovement`: bỏ đường rơi về tuyến khi mất dấu đội trưởng.
   Chỉ rơi về tuyến khi đội trưởng CHƯA TỪNG được quan sát trên bản đồ này
   (không có vết cuối để đi tới) — giữ đáy chống đứng im.
2. Thêm cổng **đội trưởng chờ đội** cho Tống Kim + Bạch Hổ Đường.
   **KHÔNG áp cho luyện công** — ở đó đội trưởng tới nơi là đánh ngay
   (`FIX_LEADER_FIGHTS_ON_ARRIVAL`, training_controller.go:2451).
3. Bạch Hổ Đường: thành viên chết → xa phu về thôn, bỏ sự kiện.
4. Xoá comment luật cũ ở `task_adapters.go:1050` để phiên sau không đọc nhầm.
5. Rà lại luồng quét địch để đánh (vận hành nhắc riêng).
